//go:build !ios_extension && !js

package sdk

// sidecar_file_links.go -- file links (`ur share`; the core's socket_share.go and socket_share_app.go): on a phone the
// core of this process serves them while the app is open, on a computer the daemon does. A link reaches the devices and
// people of its own network, and nobody else.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long a link is served besides its own end (SidecarFileLinksSnapshot.WhileId), said as it is made.
const (
	// a phone: while the app is open, and again once it opens
	SidecarFileLinkWhileAppOpen = "app_open"
	// a computer: while it is on and its daemon runs. Where the app runs the daemon itself (SidecarDaemonSnapshot.InApp),
	// while the app runs
	SidecarFileLinkWhileComputerOn = "computer_on"
)

// What an app offers for a new link: how often it can be opened, 1 unless the person changes it, and for how long, in
// milliseconds, a day unless changed. The core refuses more than 30 days.
const (
	SidecarFileLinkUsesOnce  = 1
	SidecarFileLinkUsesTen   = 10
	SidecarFileLinkUsesAny   = 0
	SidecarFileLinkHour      = 3600000
	SidecarFileLinkDay       = 86400000
	SidecarFileLinkWeek      = 604800000
	SidecarFileLinkThirtyDay = 2592000000
)

// Why a link was not made, ended or opened. Any other id reads as SidecarFileLinkErrorFailed.
const (
	SidecarFileLinkErrorFailed = "failed"
	// there is no connection yet
	SidecarFileLinkErrorOffline = "offline"
	// the file changed while its link was made
	SidecarFileLinkErrorFileChanged = "file_changed"
	// it is a folder, or gone, or may not be read
	SidecarFileLinkErrorNoFile = "no_file"
	// the disk is full
	SidecarFileLinkErrorNoSpace = "no_space"
	// what was pasted is no file link
	SidecarFileLinkErrorNoLink = "no_link"
	// it is of another network than this device's
	SidecarFileLinkErrorOtherNetwork = "other_network"
	// the network's rules don't let this device open it
	SidecarFileLinkErrorNotAllowed = "not_allowed"
	// the device that shares it isn't there now, or the link has ended
	SidecarFileLinkErrorNotServed = "not_served"
	// it has ended, or part of it is missing
	SidecarFileLinkErrorEnded = "ended"
	// it was opened as often as it can be
	SidecarFileLinkErrorSpent = "spent"
	// the file was changed after it was shared
	SidecarFileLinkErrorChanged = "changed"
	// the connection ended on the way: Retry goes on from there
	SidecarFileLinkErrorCutOff = "cut_off"
	// a file of that name is there already
	SidecarFileLinkErrorExists = "exists"
)

// The most uses that a link can be counted to.
const sidecarFileLinkUsesMaxCount = 1000000

// The longest text that is looked at for a link.
const sidecarFileLinkTextMaxByteCount = 1024

// Whether text, as a person pastes it, is a file link. The app keeps no text that is.
func SidecarIsFileLink(text string) bool {
	link, err := sidecarFileLinkOf(text)
	if err != nil {
		return false
	}
	clear(link.Secret)
	return true
}

func sidecarFileLinkOf(text string) (*sidecar.ShareLink, error) {
	text = strings.TrimSpace(text)
	if sidecarFileLinkTextMaxByteCount < len(text) {
		return nil, sidecar.ErrShareLink
	}
	return sidecar.ParseShareLink(text)
}

// One link that is served.
type sidecarFileLinkRead struct {
	token string
	name  string
	// 0 for any number, and -1 left
	uses     int64
	usesLeft int64
	endsAt   int64
	serving  bool
	// its record doesn't read, so nothing serves it
	unread bool
}

type sidecarFileLinkMade struct {
	token string
	// the secret
	link   string
	uses   int64
	endsAt int64
}

type sidecarFileLinkArgs struct {
	path    string
	name    string
	uses    uint32
	expires time.Duration
}

// The links of the member's network on this device. Safe for concurrent use. No error holds a link.
type sidecarFileLinksSource interface {
	whileId() string
	list(ctx context.Context) ([]*sidecarFileLinkRead, error)
	// on the person's own yes
	make(ctx context.Context, args *sidecarFileLinkArgs) (*sidecarFileLinkMade, error)
	end(ctx context.Context, token string) error
	// saves the link's file at path, going on from what an earlier try of the same link left there
	get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) error
}

// Serves this device's file links on local, once its sockets stand.
func (self *Sidecar) serveFileLinks(local *sidecar.Sidecar) {
	if self.settings.StateDir == "" {
		return
	}
	fileShares, err := sidecar.NewSidecarFileShares(self.ctx, local, self.settings.StateDir)
	if err != nil {
		return
	}
	kept := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.fileShares != nil {
			return false
		}
		self.fileShares = fileShares
		return true
	}()
	if !kept {
		fileShares.Close()
	}
}

type sidecarOwnFileLinksSource struct {
	owner *Sidecar
}

func (self *sidecarOwnFileLinksSource) whileId() string {
	if _, remote := self.owner.viewBackends(); remote != nil {
		return SidecarFileLinkWhileComputerOn
	}
	return SidecarFileLinkWhileAppOpen
}

// This process's own links, or the daemon that has them.
func (self *sidecarOwnFileLinksSource) backends() (*sidecar.SidecarFileShares, sidecarBackend, error) {
	if _, remote := self.owner.viewBackends(); remote != nil {
		return nil, remote, nil
	}
	self.owner.stateLock.Lock()
	defer self.owner.stateLock.Unlock()
	if self.owner.closed || self.owner.fileShares == nil {
		// not enrolled yet
		return nil, nil, &sidecarReadError{offline: true}
	}
	return self.owner.fileShares, nil, nil
}

func sidecarFileLinkReadOf(status *sidecar.DaemonShareStatus) *sidecarFileLinkRead {
	return &sidecarFileLinkRead{
		token: status.Token, name: filepath.Base(status.Path), uses: int64(status.Uses), usesLeft: int64(status.RemainingCount),
		endsAt: status.ExpireMillis, serving: status.Serving,
	}
}

func (self *sidecarOwnFileLinksSource) list(ctx context.Context) ([]*sidecarFileLinkRead, error) {
	own, remote, err := self.backends()
	if err != nil {
		return nil, err
	}
	reads := []*sidecarFileLinkRead{}
	if own != nil {
		statuses, unread, err := own.List()
		if err != nil {
			return nil, err
		}
		for _, status := range statuses {
			reads = append(reads, sidecarFileLinkReadOf(status))
		}
		for _, token := range unread {
			reads = append(reads, &sidecarFileLinkRead{token: token, unread: true})
		}
		return reads, nil
	}
	network := ""
	reply, err := sidecarDaemonCall[sidecar.DaemonShareListReply](ctx, remote, sidecar.DaemonMethodShareList, false, func(paired string) any {
		network = paired
		return nil
	})
	if err != nil {
		return nil, sidecarRemoteError(err)
	}
	for _, status := range reply.Shares {
		// a daemon may have other networks, whose links aren't this member's page's
		if status != nil && (network == "" || status.NetworkId.String() == network) {
			reads = append(reads, sidecarFileLinkReadOf(status))
		}
	}
	return reads, nil
}

func (self *sidecarOwnFileLinksSource) make(ctx context.Context, args *sidecarFileLinkArgs) (*sidecarFileLinkMade, error) {
	own, remote, err := self.backends()
	if err != nil {
		return nil, err
	}
	if own != nil {
		// the core takes the file, which is the app's own copy of the person's
		share, err := own.Add(ctx, &sidecar.SidecarFileShareArgs{Path: args.path, Name: args.name, Uses: args.uses, Expires: args.expires})
		if err != nil {
			return nil, err
		}
		return &sidecarFileLinkMade{token: share.Token, link: share.Link, uses: int64(share.Uses), endsAt: share.ExpireMillis}, nil
	}
	// as `ur share add`: the secret is drawn and the file is read here, so no answer of the daemon's holds a link
	settings := sidecar.DefaultSidecarSettings().Sockets.Share
	size, mtimeNanos, sum, err := sidecar.HashShareFile(ctx, args.path, settings.ChunkByteCount)
	if err != nil {
		return nil, err
	}
	token, secret := sidecar.NewShareCredentials()
	defer clear(secret)
	reply, err := sidecarDaemonCall[sidecar.DaemonShareAddReply](ctx, remote, sidecar.DaemonMethodShareAdd, true, func(network string) any {
		return &sidecar.DaemonShareAddParams{
			Network: network, Path: args.path, Size: size, MtimeNanos: mtimeNanos, Sha256: sum, Uses: args.uses,
			ExpiresMillis: args.expires.Milliseconds(), Token: token, Secret: secret,
		}
	})
	if err != nil {
		return nil, sidecarRemoteKnown(sidecarRemoteError(err), sidecar.ErrShareFileChanged, sidecar.ErrSocketUnavailable)
	}
	return &sidecarFileLinkMade{
		token: reply.Token, link: sidecar.FormatShareLink(reply.NetworkLabel, reply.Token, reply.SidecarId, secret), uses: int64(reply.Uses), endsAt: reply.ExpireMillis,
	}, nil
}

func (self *sidecarOwnFileLinksSource) end(ctx context.Context, token string) error {
	own, remote, err := self.backends()
	if err != nil {
		return err
	}
	if own != nil {
		err = own.Remove(token)
	} else {
		_, err = sidecarDaemonCall[sidecar.DaemonShareRemoveReply](ctx, remote, sidecar.DaemonMethodShareRemove, false, func(network string) any {
			return &sidecar.DaemonShareRemoveParams{Network: network, Token: token}
		})
		err = sidecarRemoteKnown(sidecarRemoteError(err), sidecar.ErrShareNone)
	}
	if errors.Is(err, sidecar.ErrShareNone) {
		// it ended by itself meanwhile
		return nil
	}
	return err
}

func (self *sidecarOwnFileLinksSource) get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) error {
	own, _, err := self.backends()
	if err != nil {
		return err
	}
	if own != nil {
		return own.Get(ctx, link, path, progress)
	}
	return sidecarDaemonGetFileLink(ctx, self.owner.settings, link, path, progress)
}

// Why err is, as a SidecarFileLinkError* value. began says that some of a file had come.
func sidecarFileLinkErrorId(err error, began bool) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, sidecar.ErrShareLink):
		return SidecarFileLinkErrorNoLink
	case errors.Is(err, sidecar.ErrShareOtherNetwork), errors.Is(err, sidecar.ErrDaemonSocketNoNetwork):
		return SidecarFileLinkErrorOtherNetwork
	case errors.Is(err, sidecar.ErrShareSpent):
		return SidecarFileLinkErrorSpent
	case errors.Is(err, sidecar.ErrShareChanged):
		return SidecarFileLinkErrorChanged
	case errors.Is(err, sidecar.ErrShareMismatch), errors.Is(err, sidecar.ErrShareRefused) && began:
		return SidecarFileLinkErrorCutOff
	case errors.Is(err, sidecar.ErrShareRefused):
		return SidecarFileLinkErrorEnded
	case errors.Is(err, sidecar.ErrSocketNoListener), errors.Is(err, sidecar.ErrSocketReset):
		return SidecarFileLinkErrorNotServed
	case errors.Is(err, sidecar.ErrSocketDenied):
		return SidecarFileLinkErrorNotAllowed
	case errors.Is(err, sidecar.ErrShareFileChanged):
		return SidecarFileLinkErrorFileChanged
	case errors.Is(err, sidecar.ErrSharePart), errors.Is(err, os.ErrExist):
		return SidecarFileLinkErrorExists
	case errors.Is(err, sidecar.ErrShareNotFile), errors.Is(err, os.ErrNotExist), errors.Is(err, os.ErrPermission):
		return SidecarFileLinkErrorNoFile
	case errors.Is(err, syscall.ENOSPC):
		return SidecarFileLinkErrorNoSpace
	case errors.Is(err, sidecar.ErrSocketUnavailable), errors.Is(err, sidecar.ErrSocketBusy), sidecarIsOffline(err):
		return SidecarFileLinkErrorOffline
	}
	return SidecarFileLinkErrorFailed
}
