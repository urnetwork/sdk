//go:build !ios_extension && !js && !ios && !android

// AN-9 on a real MailClient with an in-memory member, admission and mailbox.

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// An owner and the first device invited for that member, the invited consent clause.
type testMailBookPasswordView struct {
	member     sidecar.Id
	device     sidecar.Id
	inviter    sidecar.Id
	voidInvite bool
}

func (self *testMailBookPasswordView) Pin() *bridge.AuthPin {
	return &bridge.AuthPin{Version: 1, Chain: make([]byte, 32)}
}

func (self *testMailBookPasswordView) Genesis() *bridge.Genesis {
	return nil
}

func (self *testMailBookPasswordView) SidecarIds() []sidecar.Id {
	return []sidecar.Id{self.device}
}

func (self *testMailBookPasswordView) Sidecar(id sidecar.Id) *sidecar.AclSidecar {
	if id != self.device {
		return nil
	}
	return &sidecar.AclSidecar{
		MemberId: self.member,
		Row: &bridge.SidecarRow{
			SidecarId:        id.Bytes(),
			AdmittedAt:       1,
			AdmissionSigners: [][]byte{self.inviter.Bytes()},
			Capabilities:     uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_INVITED),
		},
	}
}

func (self *testMailBookPasswordView) Member(id sidecar.Id) *bridge.MemberRow {
	if id != self.member {
		return nil
	}
	return &bridge.MemberRow{MemberId: id.Bytes(), Role: bridge.MemberRole_MEMBER_ROLE_OWNER}
}

func (self *testMailBookPasswordView) IsConfigWriter(id sidecar.Id) bool {
	return id == self.device
}

func (self *testMailBookPasswordView) Parked(id sidecar.Id) bool {
	return false
}

func (self *testMailBookPasswordView) Sponsor(id sidecar.Id) (sidecar.Id, bool) {
	return sidecar.Id{}, false
}

func (self *testMailBookPasswordView) CascadeVoids(signer []byte, at uint64) bool {
	return self.voidInvite
}

// The standing owner's first device.
func newTestMailBookPasswordOwner(t *testing.T) *SidecarMail {
	t.Helper()
	return newTestMailBookPasswordLocal(t, true)
}

// GetMail resolves the local component just as it does on the app's Sidecar. No service runs.
func newTestMailBookPasswordLocal(t *testing.T, consented bool) *SidecarMail {
	t.Helper()
	view := &testMailBookPasswordView{
		member: sidecar.NewId(), device: sidecar.NewId(), inviter: sidecar.NewId(), voidInvite: !consented,
	}
	state, err := sidecar.NewAclState(&protocol.AclRows{
		HasDocument: true,
		Repos: []*protocol.AclRepo{{
			RepoId: sidecar.NewId().Bytes(), Kind: protocol.RepoKind_REPO_KIND_MAILBOX, OwnerMemberId: view.member.Bytes(),
		}},
	}, view)
	if err != nil {
		t.Fatal(err)
	}
	if state.ConsentedFor(view.device, view.member) != consented {
		t.Fatal("unexpected fixture consent")
	}
	engine := sidecar.NewAclEngine(view.device, nil, nil, nil)
	if err := engine.Install(state, nil); err != nil {
		t.Fatal(err)
	}
	client, err := sidecar.NewMailClient(&sidecar.MailClientArgs{
		NetworkId: sidecar.NewId(), SidecarId: view.device, Store: testEmptySidecarStore{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	client.Bind(&sidecar.MailBinding{Engine: engine, Evs: &sidecar.EvsClient{}})
	local := &Sidecar{
		ctx:        t.Context(),
		local:      &sidecar.Sidecar{},
		components: map[string]sidecar.SidecarComponent{SidecarComponentMail: client},
	}
	mail := local.GetMail()
	if mail == nil {
		t.Fatal("local Mail component missing")
	}
	t.Cleanup(mail.close)
	return mail
}

// Closing the component alone revokes previews even when the app still has a live Book.
func TestMailBookPasswordRequiresCurrentClient(t *testing.T) {
	mail := newTestMailBookPasswordOwner(t)
	book := mail.Book()
	mail.backend.(*sidecarMailCoreBackend).client.Close()
	answer, err := book.GeneratePassword(testMailBookPasswordRequest)
	testMailBookPasswordRefusal(t, "closed client", answer, err, sidecarMailCodeUnavailable)
}

// A void invitation leaves the device in the ACL without the owner's consent.
func TestMailBookPasswordRequiresOwnerConsent(t *testing.T) {
	mail := newTestMailBookPasswordLocal(t, false)
	answer, err := mail.Book().GeneratePassword(testMailBookPasswordRequest)
	testMailBookPasswordRefusal(t, "missing consent", answer, err, sidecarMailCodeUnavailable)
}
