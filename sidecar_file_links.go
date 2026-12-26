//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_file_links.go -- file links (`ur share`; the core's socket_share.go and socket_share_app.go): on a phone the
// core of this process serves them while the app is open, on a computer the daemon does, and in ur.io's page its core
// while the page is open (sidecar_file_links_page.go). A link reaches the devices and people of its own network, and
// nobody else.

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
	// ur.io in a browser: while its page is open, and never again after it
	SidecarFileLinkWhilePageOpen = "page_open"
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
	// a page holds a file in memory, and has no room for this one
	SidecarFileLinkErrorTooLarge = "too_large"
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
	// saves the link's file at path, going on from what an earlier try of the same link left there, and answers where it
	// is: path, or a page's name for it
	get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) (string, error)
	// deletes what a get that failed left for another try at path
	drop(path string)
	// the controller closed
	close()
}

func sidecarFileLinkReadOf(status *sidecar.DaemonShareStatus) *sidecarFileLinkRead {
	return &sidecarFileLinkRead{
		token: status.Token, name: filepath.Base(status.Path), uses: int64(status.Uses), usesLeft: int64(status.RemainingCount),
		endsAt: status.ExpireMillis, serving: status.Serving,
	}
}

func sidecarFileLinkMadeOf(share *sidecar.SidecarFileShare) *sidecarFileLinkMade {
	return &sidecarFileLinkMade{token: share.Token, link: share.Link, uses: int64(share.Uses), endsAt: share.ExpireMillis}
}

// The error of an end. A link that ended by itself meanwhile is as the person wants it.
func sidecarFileLinkEnded(err error) error {
	if errors.Is(err, sidecar.ErrShareNone) {
		return nil
	}
	return err
}

// Why err is, as a SidecarFileLinkError* value. began says that some of a file had come.
func sidecarFileLinkErrorId(err error, began bool) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, sidecar.ErrShareLink):
		return SidecarFileLinkErrorNoLink
	case errors.Is(err, sidecar.ErrShareOtherNetwork):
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
	case errors.Is(err, sidecar.ErrShareNotFile), errors.Is(err, errSidecarPageFile), errors.Is(err, os.ErrNotExist), errors.Is(err, os.ErrPermission):
		return SidecarFileLinkErrorNoFile
	case errors.Is(err, sidecar.ErrShareTooLarge), errors.Is(err, errSidecarPageFilesFull):
		return SidecarFileLinkErrorTooLarge
	case errors.Is(err, syscall.ENOSPC):
		return SidecarFileLinkErrorNoSpace
	case errors.Is(err, sidecar.ErrSocketUnavailable), errors.Is(err, sidecar.ErrSocketBusy), sidecarIsOffline(err):
		return SidecarFileLinkErrorOffline
	}
	return SidecarFileLinkErrorFailed
}
