//go:build !ios_extension && (!js || sidecar_page)

// The network's admin@ inbox in the book (§15.7, §15.8's Admin row, §8.8; DESIGN-UI.md section 4 and Q-UI-5; D-KEYS-17;
// MAIL-5): the one address every network owes the Internet, postmaster@ and abuse@ being aliases of it.
//
//	State's admin_inbox   {"address", "state", "reads", "may_create"}: how far it is, absent, unfinished or standing;
//	                      whether this device reads its mail, which on a personal network is the Owner's and in a Team
//	                      every Owner's and Admin's; and whether CreateAdminInbox has something to do here. The app
//	                      shows admin@ as an inbox to those who read it alone (State's address is mine then), and offers
//	                      the act where may_create says so. Left out where the backend cannot tell
//	CreateAdminInbox()    the person's confirmed act in the app's UI that makes the inbox, finishes one cut short, moves a
//	                      personal network's to its Team's, or repairs who reads it (MailClient.CreateAdminInbox, `ur id
//	                      admin-create`). Answers {"ok": true, "address"}, or approval_id while §5.4's gate holds the
//	                      public address (I-8), and the same call finishes it after the decision
//
// The remote backend calls id.admin, a plain read, and id.admin_create, a Confirm method, sent confirmed. Nothing here
// logs an address (I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The control methods the remote backend calls, as cli's daemon_mail_admin_inbox.go names them.
const (
	sidecarControlMethodIdAdmin       = "id.admin"
	sidecarControlMethodIdAdminCreate = "id.admin_create"
)

// A backend that knows the network's admin inbox: both of this sdk's do.
type sidecarMailAdminInboxBackend interface {
	adminInbox(ctx context.Context) (*sidecarMailBookAdminInbox, error)
	createAdminInbox(ctx context.Context) (*SidecarAlias, error)
}

var (
	_ sidecarMailAdminInboxBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailAdminInboxBackend = (*sidecarMailRemoteBackend)(nil)
)

// The network's admin inbox as State shows it, and as id.admin answers it.
type sidecarMailBookAdminInbox struct {
	// admin@<net>.<root>.
	Address string `json:"address"`
	// absent, unfinished or standing.
	State string `json:"state"`
	// This device reads its mail.
	Reads bool `json:"reads"`
	// CreateAdminInbox would run here and has something to do.
	MayCreate bool `json:"may_create"`
}

// Puts the admin inbox into state where backend knows it, marking its address as one of the person's inboxes where this
// device reads it. A daemon that predates it, a network with no mail and a Team scope leave it out.
func readSidecarMailBookAdminInbox(ctx context.Context, backend sidecarMailBackend, state *sidecarMailBookState) error {
	admins, ok := backend.(sidecarMailAdminInboxBackend)
	if !ok {
		return nil
	}
	inbox, err := admins.adminInbox(ctx)
	var notLanded *sidecarMailNotLandedError
	switch {
	case errors.As(err, &notLanded), sidecarMailCodeOf(err) == sidecarMailCodeNoMailbox:
		return nil
	case err != nil:
		return err
	case inbox.Address == "":
		return nil
	}
	state.AdminInbox = inbox
	for _, address := range state.Addresses {
		if address.Kind == "admin" && address.Address == inbox.Address && inbox.Reads {
			address.Mine = true
		}
	}
	return nil
}

// Makes, finishes, moves or repairs the network's admin@ inbox (the file's comment).
func (self *SidecarMailBook) CreateAdminInbox() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.actSigned(1, func(ctx context.Context) *sidecarMailBookAnswer {
			admins, ok := self.mail.backend.(sidecarMailAdminInboxBackend)
			if !ok {
				return sidecarMailBookAnswerOf(errSidecarMailNotLanded("make the admin inbox"))
			}
			alias, err := admins.createAdminInbox(ctx)
			if err != nil {
				return sidecarMailBookAnswerOf(err)
			}
			return &sidecarMailBookAnswer{Ok: true, Address: alias.Address}
		})
	})
}

// See sidecarMailAdminInboxBackend: MailClient.AdminInbox.
func (self *sidecarMailCoreBackend) adminInbox(ctx context.Context) (*sidecarMailBookAdminInbox, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	inbox, err := self.client.AdminInbox(ctx)
	if err != nil {
		return nil, err
	}
	return &sidecarMailBookAdminInbox{Address: inbox.Address, State: string(inbox.State), Reads: inbox.Reads, MayCreate: inbox.MayCreate}, nil
}

// See sidecarMailAdminInboxBackend: MailClient.CreateAdminInbox, confirmed, the call being the person's act in the app's
// UI, its statements filed by the core's own poster as CreateGroup's are.
func (self *sidecarMailCoreBackend) createAdminInbox(ctx context.Context) (*SidecarAlias, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	lookup, err := self.client.CreateAdminInbox(ctx, &sidecar.MailCreateAdminInboxArgs{Confirmed: true}, nil)
	if err != nil {
		return nil, err
	}
	return &SidecarAlias{Address: lookup.Address, Kind: sidecarMailAliasKind(lookup.Kind), Known: lookup.Known}, nil
}

// See sidecarMailAdminInboxBackend: id.admin, a plain read.
func (self *sidecarMailRemoteBackend) adminInbox(ctx context.Context) (*sidecarMailBookAdminInbox, error) {
	inbox := &sidecarMailBookAdminInbox{}
	if err := self.remote.call(ctx, sidecarControlMethodIdAdmin, &sidecarControlIdParams{Network: self.network()}, false, inbox); err != nil {
		return nil, sidecarMailRemoteErr(err, "read the admin inbox through its daemon")
	}
	return inbox, nil
}

// See sidecarMailAdminInboxBackend: id.admin_create, a Confirm method, sent confirmed.
func (self *sidecarMailRemoteBackend) createAdminInbox(ctx context.Context) (*SidecarAlias, error) {
	reply, err := self.idCall(ctx, sidecarControlMethodIdAdminCreate, &sidecarControlIdParams{Network: self.network()}, true, "make the admin inbox through its daemon")
	if err != nil {
		return nil, err
	}
	if reply.Address == nil {
		return nil, errSidecarMailNotLanded("make the admin inbox through its daemon (it answered no address)")
	}
	return &SidecarAlias{Address: reply.Address.Address, Kind: reply.Address.Kind, Known: reply.Address.Known}, nil
}
