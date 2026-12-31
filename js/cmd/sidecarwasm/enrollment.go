//go:build js && wasm && (sidecar_http || sidecar_page)

package main

import (
	"context"
	"syscall/js"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Unlocking a fresh instance wakes the core's asynchronous lifecycle. Wait for that
// transition before accepting an enrollment on the independently scheduled Worker bridge.
func (self *pageNetwork) unlock() {
	if self.local.NetworkId() != nil {
		self.local.Unlock(nil)
		return
	}
	changed := make(chan struct{}, 1)
	unsubscribe := self.local.AddEventCallback(func(sidecar.SidecarEvent) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer unsubscribe()
	if err := self.local.Unlock(nil); err != nil {
		return
	}
	for self.local.Status().State == sidecar.SidecarStateLocked {
		select {
		case <-changed:
		case <-self.ctx.Done():
			return
		}
	}
}

// The callback is private to the Worker and its creating frame. Neither the transient
// network bearer nor a burner's close capability crosses it.
func (self *pageNetwork) enroll(ctx context.Context, code string) error {
	return self.local.EnrollPageClient(ctx, self.networkId, self.ephemeral, func(ctx context.Context) (*sidecar.SidecarAuthClientResult, error) {
		mint := js.Global().Get("urnetworkSidecarMint")
		if mint.Type() != js.TypeFunction {
			return nil, sidecar.ErrSidecarClosed
		}
		reply, err := awaitPromise(mint.Invoke(code))
		if err != nil || reply.Type() != js.TypeObject {
			return nil, sidecar.ErrSidecarApiReply
		}
		token, id := reply.Get("by_client_jwt"), reply.Get("client_id")
		if token.Type() != js.TypeString || id.Type() != js.TypeString {
			return nil, sidecar.ErrSidecarApiReply
		}
		clientId, err := sidecar.ParseId(id.String())
		if err != nil {
			return nil, sidecar.ErrSidecarApiReply
		}
		// The frame asked the same of a client it minted, but another tab's comes sealed through it, and this database is
		// one person's.
		if memberId, ok := sidecar.SidecarTokenMemberId(token.String()); !self.ephemeral && (!ok || memberId != self.memberId) {
			return nil, sidecar.ErrSidecarOtherMember
		}
		marked := func(key string) bool {
			value := reply.Get(key)
			return value.Type() == js.TypeBoolean && value.Bool()
		}
		return &sidecar.SidecarAuthClientResult{
			ClientId: clientId, ByClientJwt: token.String(),
			AdminRefused: marked("admin_refused"), StrictExp: marked("strict_exp"), DeclaresNoEgress: marked("declares_no_egress"),
		}, nil
	})
}

// Tells the core when the browser is online again, which the Worker hears for itself, until the Worker ends.
func (self *pageNetwork) followConnection() {
	worker := js.Global()
	if worker.Get("addEventListener").Type() != js.TypeFunction {
		return
	}
	online := js.FuncOf(func(js.Value, []js.Value) any {
		go self.local.ConnectionReturned()
		return nil
	})
	worker.Call("addEventListener", "online", online)
	go func() {
		<-self.ctx.Done()
		worker.Call("removeEventListener", "online", online)
		online.Release()
	}()
}

// Whether the server told this browser's core that its network was deleted.
func (self *pageNetwork) isDeleted() bool {
	if self.local.Status().Reason == sidecar.SidecarReasonNetworkDeleted {
		self.deleted.Store(true)
	}
	return self.deleted.Load()
}

// The stores a waiting browser may join, where this leg reaches any (store_waiting_js.go); nil on the HTTP leg.
var pageWaitingStores func(network *pageNetwork) []*sidecarworker.AdmissionStore

// Whether a waiting browser can hold no island of its own (store_waiting_js.go); nil on the HTTP leg, which holds none.
var pageKeepsNoIsland func(network *pageNetwork) bool

// Whether a browser that was let in has yet to read its network's log (store_waiting_js.go); nil on the HTTP leg.
var pageReadsLog func(network *pageNetwork) bool

// What a waiting browser shows beside its number: the stores it may join, and that it can hold none itself; and whether
// it waits for its own log alone.
func (self *pageNetwork) waiting(view *sidecarworker.AdmissionView) {
	if pageWaitingStores != nil {
		view.Stores = pageWaitingStores(self)
	}
	if pageKeepsNoIsland != nil {
		view.NoIsland = pageKeepsNoIsland(self)
	}
	if pageReadsLog != nil {
		view.Reading = pageReadsLog(self)
	}
}

// A quick burner's store that another device holds, by its number, with the person's word on it; nil on a leg that reaches
// none.
var pageJoinStore func(network *pageNetwork, number string, decision string) (*sidecarworker.StoreJoinView, error)

// The network's own pageJoinStore, nil where the leg has none.
func (self *pageNetwork) joinStore() func(number string, decision string) (*sidecarworker.StoreJoinView, error) {
	if pageJoinStore == nil {
		return nil
	}
	return func(number string, decision string) (*sidecarworker.StoreJoinView, error) {
		return pageJoinStore(self, number, decision)
	}
}

// Whether this browser is out of the network and still keeps its storage.
func (self *pageNetwork) keepsSignedOutStorage() bool {
	return self.memberDevice && !self.ephemeral && self.local.StorageStatus().Apart == sidecar.StorageApartSignedOut
}

func (self *pageNetwork) admission() *sidecarworker.AdmissionView {
	status := self.local.Status()
	view := &sidecarworker.AdmissionView{State: "unenrolled"}
	if self.memberDevice {
		view.RequestedMode = sidecar.BrowserAdmissionMemberPage
	} else if !self.ephemeral {
		view.RequestedMode = sidecar.BrowserAdmissionPage
	}
	switch {
	case self.memberDevice && self.isDeleted():
		view.State = "deleted"
		return view
	case status.State == sidecar.SidecarStateRevoked, status.State == sidecar.SidecarStateLocked:
		view.State = string(status.State)
		view.SignedOutStorage = self.keepsSignedOutStorage()
		return view
	case self.local.NetworkId() == nil, status.State == sidecar.SidecarStateUnenrolled && status.Reason != "":
		// the browser still holds what it had, where the network ended here while it was away
		view.Expired = self.local.NetworkId() != nil && status.Reason == sidecar.SidecarReasonExpired
		view.SignedOutStorage = self.keepsSignedOutStorage()
		return view
	}
	view.State = "waiting"
	// a browser that only reads for its person starts nothing
	if self.memberDevice && !self.ephemeral {
		view.NetworkStart = string(self.local.NetworkStart())
	}
	if identity := self.local.Identity(); identity != nil {
		view.SidecarId = identity.SidecarId.String()
		if number, err := self.local.SafetyNumber(); err == nil {
			view.SafetyNumber = sidecar.FormatSafetyNumber(number)
		}
		client, _, err := self.standingReplica()
		if err == nil {
			state := client.State()
			if own := self.admittedMember(state); own != nil && !self.ephemeral {
				view.State = "admitted"
				if own.Row.GetCapabilities()&uint32(bridge.SidecarCapability_SIDECAR_CAPABILITY_READ_ONLY) != 0 {
					view.Mode = sidecar.BrowserAdmissionPage
				} else {
					view.Mode = sidecar.BrowserAdmissionMemberPage
				}
				auth := sidecar.NewRecordAuthView(state)
				if vault, found := auth.Vault(own.MemberId); found && auth.Consented(vault, identity.SidecarId) && auth.Reads(vault, identity.SidecarId) {
					view.VaultId = vault.String()
				}
			}
		}
		if view.State == "waiting" {
			self.waiting(view)
		}
	}
	return view
}
