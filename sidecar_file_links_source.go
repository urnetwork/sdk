//go:build !ios_extension && !js

package sdk

// The file links of a phone's own core, or of the daemon that has them (sidecar_file_links.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The file links of this device, for the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenFileLinksViewController(api *Api) *SidecarFileLinksViewController {
	return newSidecarFileLinksViewController(self.ctx, newSidecarViewMember(self, api), &sidecarOwnFileLinksSource{owner: self}, defaultSidecarFileLinksSettings())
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
		return sidecarFileLinkMadeOf(share), nil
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
	return sidecarFileLinkEnded(err)
}

func (self *sidecarOwnFileLinksSource) get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) (string, error) {
	own, _, err := self.backends()
	if err != nil {
		return "", err
	}
	if own != nil {
		return path, own.Get(ctx, link, path, progress)
	}
	err = sidecarDaemonGetFileLink(ctx, self.owner.settings, link, path, progress)
	if errors.Is(err, sidecar.ErrDaemonSocketNoNetwork) {
		err = sidecar.ErrShareOtherNetwork
	}
	return path, err
}

func (self *sidecarOwnFileLinksSource) drop(path string) {
	sidecar.DropSharePart(path)
}

func (self *sidecarOwnFileLinksSource) close() {}
