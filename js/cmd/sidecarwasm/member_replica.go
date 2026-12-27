//go:build js && wasm && (sidecar_http || sidecar_page)

package main

import (
	"bytes"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Start the follower once this network has bound its identity. Its published client and
// EVS are withheld until their anchor and full config replay stand.
func (self *pageNetwork) standingReplica() (*sidecar.ConfigClient, *sidecar.EvsClient, error) {
	self.releaseRetiredReplica()
	self.replicaLock.Lock()
	defer self.replicaLock.Unlock()
	if self.closed {
		return nil, nil, sidecar.ErrSidecarClosed
	}
	if network := self.local.NetworkId(); network == nil || *network != self.networkId {
		return nil, nil, sidecar.ErrSidecarNoIdentity
	}
	if self.replica == nil {
		if self.local.Identity() == nil {
			return nil, nil, sidecar.ErrEvsNoConfig
		}
		open := self.local.OpenPageMemberReplica
		if self.memberDevice {
			open = self.local.OpenFullPageMemberReplica
		}
		replica, err := open(self.ctx)
		if err != nil {
			return nil, nil, err
		}
		self.replica = replica
	}
	config, evs := self.replica.Config(), self.replica.Evs()
	if config == nil || evs == nil || config.State() == nil {
		return nil, nil, sidecar.ErrEvsNoConfig
	}
	return config, evs, nil
}

// Lets go of a replica the core retired, and of the approvals read over it. A browser that joins the store another device
// of its network holds gets a new replica over that store (§11.13.1), which the next read takes.
func (self *pageNetwork) releaseRetiredReplica() {
	approvals := func() *sidecar.PageApprovalChannel {
		self.replicaLock.Lock()
		defer self.replicaLock.Unlock()
		if self.replica == nil {
			return nil
		}
		return self.takeRetiredWithLock(self.replica.Done())
	}()
	if approvals != nil {
		approvals.Close()
	}
}

// Drops the replica whose end is retired once that is closed, and answers the approvals to close with it.
func (self *pageNetwork) takeRetiredWithLock(retired <-chan struct{}) *sidecar.PageApprovalChannel {
	select {
	case <-retired:
	default:
		return nil
	}
	approvals := self.approvals
	self.replica, self.approvals = nil, nil
	return approvals
}

func (self *pageNetwork) closeReplica() {
	self.replicaLock.Lock()
	self.closed = true
	replica := self.replica
	self.replica = nil
	approvals := self.approvals
	self.approvals = nil
	self.replicaLock.Unlock()
	if approvals != nil {
		approvals.Close()
	}
	if replica != nil {
		replica.Close()
	}
	self.supportLog.Close()
}

// Reads require this identity's active browser admission. The HTTP leg and a
// page opened without member operations keep their read-only enrollment path.
func (self *pageNetwork) admittedMember(state *sidecar.ConfigState) *sidecar.AclSidecar {
	identity := self.local.Identity()
	status := self.local.Status()
	if state == nil || identity == nil || identity.NetworkId != self.networkId || state.NetworkId() != self.networkId || !self.local.Admitted() ||
		(status.State != sidecar.SidecarStateOnline && status.State != sidecar.SidecarStateOffline) {
		return nil
	}
	own := sidecar.PageDeviceAdmission(state, identity, self.ephemeral)
	if own != nil && !self.ephemeral && !pageOnlyReads(own) && !(self.memberDevice && pageActsAsMember(own)) {
		return nil
	}
	return own
}

// Whether this browser was admitted to read only.
func pageOnlyReads(own *sidecar.AclSidecar) bool {
	return own.Row.GetCapabilities()&uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_READ_ONLY) != 0
}

// Whether this browser was admitted as its member's full device: with no capability bit, or a browser's own mark alone,
// which gives it nothing.
func pageActsAsMember(own *sidecar.AclSidecar) bool {
	return own != nil && own.Row != nil && sidecar.PageMemberCapabilities(own.Row.GetCapabilities())
}

func (self *pageNetwork) pageApprovals() (*sidecar.PageApprovalChannel, error) {
	if !self.memberDevice || self.ephemeral {
		return nil, sidecar.ErrSidecarApprovalNotEligible
	}
	if _, _, err := self.standingReplica(); err != nil {
		return nil, err
	}
	self.replicaLock.Lock()
	defer self.replicaLock.Unlock()
	if self.closed || self.replica == nil {
		return nil, sidecar.ErrSidecarClosed
	}
	if approvals := self.approvals; approvals != nil {
		return approvals, nil
	}
	// Capture this enrollment before verifying the channel. Latching it under replicaLock keeps explicit close from
	// overtaking the capture. The support writer does all store I/O on its own goroutine.
	attachSupportLog := self.supportLog.PrepareAttach(self.local.LocalStore())
	approvals, err := self.replica.OpenPageApprovals(self.ctx, nil)
	if err != nil {
		return nil, err
	}
	// the browser's presence keeps its credential ids in this network's sealed store, so the page's own requests can
	// be decided on the page (CO-48); a store or settings it cannot use refuses the channel
	if err := approvals.EnablePresence(self.local.LocalStore()); err != nil {
		approvals.Close()
		return nil, err
	}
	if attachSupportLog != nil {
		attachSupportLog()
	}
	self.approvals = approvals
	return approvals, nil
}

func (self *pageNetwork) sharedMailbox() (sidecar.Id, bool) {
	config, _, err := self.standingReplica()
	if err != nil || !self.ephemeral {
		return sidecar.Id{}, false
	}
	state := config.State()
	own := self.admittedMember(state)
	if own == nil {
		return sidecar.Id{}, false
	}
	acl, err := state.Acl()
	if err != nil {
		return sidecar.Id{}, false
	}
	identity := self.local.Identity()
	if identity == nil {
		return sidecar.Id{}, false
	}
	for _, id := range acl.RepoIds() {
		repo := acl.Repo(id)
		if repo.GetKind() != protocol.RepoKind_REPO_KIND_MAILBOX || !bytes.Equal(repo.GetOwnerMemberId(), own.MemberId.Bytes()) {
			continue
		}
		read := acl.EvsAccess(sidecar.AclSidecarSubject(identity.SidecarId), id, sidecar.AclTokenAudienceEvs, time.Now())
		if read.Rights.Has(sidecar.AclEvsRead) && read.Reason == sidecar.AclReasonEvsShare {
			return id, true
		}
	}
	return sidecar.Id{}, false
}

func (self *pageNetwork) evsClient() (*sidecar.EvsClient, error) {
	config, evs, err := self.standingReplica()
	if err != nil {
		return nil, err
	}
	if self.admittedMember(config.State()) == nil {
		return nil, sidecar.ErrEvsUnauthorized
	}
	return evs, nil
}

func (self *pageNetwork) records() (sidecarworker.WorkerRecords, error) {
	config, _, err := self.standingReplica()
	if err != nil {
		return nil, err
	}
	if self.ephemeral || self.admittedMember(config.State()) == nil {
		return nil, sidecar.ErrEvsUnauthorized
	}
	record, err := self.local.Record()
	if err != nil {
		return nil, err
	}
	return record.Reader(), nil
}

func (self *pageNetwork) recordReadable(id sidecar.Id) bool {
	config, _, err := self.standingReplica()
	identity := self.local.Identity()
	if err != nil || identity == nil || self.ephemeral {
		return false
	}
	state := config.State()
	own := self.admittedMember(state)
	if own == nil {
		return false
	}
	auth := sidecar.NewRecordAuthView(state)
	if vault, ok := auth.Vault(own.MemberId); ok && vault == id && !auth.Consented(id, identity.SidecarId) {
		return false
	}
	return auth.Reads(id, identity.SidecarId)
}

func (self *pageNetwork) directory() (sidecarworker.WorkerDirectory, error) {
	config, evs, err := self.standingReplica()
	if err != nil {
		return nil, err
	}
	if self.ephemeral || self.admittedMember(config.State()) == nil {
		return nil, sidecar.ErrEvsUnauthorized
	}
	self.replicaLock.Lock()
	defer self.replicaLock.Unlock()
	directory, err := self.local.DirectoryClient()
	if err != nil {
		return nil, err
	}
	if self.cardsConfig != config || self.cardsEvs != evs {
		cards, err := sidecar.NewDirectoryEvsCards(&sidecar.DirectoryEvsCardsArgs{Client: evs})
		if err != nil {
			return nil, err
		}
		directory.Bind(cards, func() sidecar.DirectoryAuthView {
			state := config.State()
			if self.admittedMember(state) == nil {
				return sidecar.NewDirectoryAuthView(nil)
			}
			return sidecar.NewDirectoryAuthView(state)
		})
		self.cardsConfig, self.cardsEvs = config, evs
	}
	return directory, nil
}

func (self *pageNetwork) config() (*sidecarworker.WorkerConfigState, error) {
	client, _, err := self.standingReplica()
	if err != nil {
		return nil, err
	}
	if self.ephemeral || self.admittedMember(client.State()) == nil {
		return nil, sidecar.ErrEvsUnauthorized
	}
	state, head, local, err := client.ReadMemberView(self.ctx)
	if err != nil {
		return nil, err
	}
	if self.admittedMember(state) == nil || self.admittedMember(client.State()) == nil {
		return nil, sidecar.ErrEvsUnauthorized
	}
	return &sidecarworker.WorkerConfigState{State: state, Head: head, Local: local}, nil
}
