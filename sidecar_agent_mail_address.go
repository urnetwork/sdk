//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_mail_address.go -- what the part Email address of an agent's page
// (sidecar_agent_mail_address_view_controller.go) changes of this Sidecar's mail, on
// this device's own mail client or through ur daemon's id.create. Its removal is an
// inbox's (sidecar_mail_inbox_edit_core.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The email address of the member's agent of a name
// (sidecar_agent_mail_address_view_controller.go). Close it with the page.
func (self *Sidecar) OpenAgentMailAddressViewController(api *Api, name string) *SidecarAgentMailAddressViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarAgentMailAddressViewController(self.ctx, source, desk, name, defaultSidecarAgentMailAddressSettings())
}

// What both backends make for an agent.
type sidecarMailAgentBackend interface {
	// the address of the member's agent of this name, into the member's mailbox
	createAgentAddress(ctx context.Context, name string) error
}

func (self *sidecarMailCoreBackend) createAgentAddress(ctx context.Context, name string) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	_, err := self.client.CreateAlias(sidecarMailPersonActs(ctx), &sidecar.MailAliasCreateArgs{LocalPart: name, Agent: true})
	return err
}

// id.create, unconfirmed as createAlias's is: the daemon's gate holds it.
func (self *sidecarMailRemoteBackend) createAgentAddress(ctx context.Context, name string) error {
	reply, err := self.idCall(ctx, sidecarControlMethodIdCreate, &sidecarControlIdNameParams{Network: self.network(), Name: name, Agent: true}, false, "make addresses through its daemon")
	if err != nil {
		return err
	}
	if reply.Address == nil {
		return errSidecarMailNotLanded("make addresses through its daemon (it answered no address)")
	}
	return nil
}

// See sidecarAgentMailAddressSource.
func (self *sidecarMailOwnerSource) createAgentAddress(ctx context.Context, name string) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		backend, ok := mail.backend.(sidecarMailAgentBackend)
		if !ok {
			return false, errSidecarMailUnavailable
		}
		return true, backend.createAgentAddress(ctx, name)
	})
	return err
}
