//go:build !ios_extension && !js

// Storage().Pairings() (§18.5's SidecarPairings; owner decision 816's answer 19; D-SDK-40; §7.9's pairing): a
// Community island's pairings with other islands of its network, for reach alone, never storage. Each call answers
// once, on a goroutine of its own; on Pro, Team or a network store each answers STORAGE_REFUSED and List none.
//
//	Candidates  the network's other devices holding islands that sockets' list shows online now
//	            (storage.pairings' candidates)
//	List        this island's pairings, whichever side offered them, and those ended or retired lately
//	Open        opens pairing on this device for the pairing window, the explicit act `ur pair add` is
//	            (storage.pair with no peer, confirmed)
//	Start       offers a pairing to a candidate, or accepts the one it offered, after opening pairing here;
//	            STORAGE_PAIR_OFFLINE while the peer is not listed (storage.pair, confirmed)
//	Confirm     the person's comparison of the pairing number on this device: matches signs this island's admission
//	            of the peer for reach alone, under the app's presence key where the log covers it; false cancels it on
//	            both, as STORAGE_PAIR_MISMATCH (storage.pair.begin and .finish with confirm, confirmed: two calls,
//	            the app's presence key signing between them)
//	Unpair      this island's SidecarRevoke{unpaired} of the peer, handed to it (storage.unpair.begin and .finish)
//
// Confirm and Unpair are the person's acts in the app's UI (D-CORE-13): no MCP session reaches them. A refusal's message
// is the core's own words, never a peer's or a server's text.

package sdk

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/urnetwork/sidecar"
)

// storage.pair's confirm values.
const (
	sidecarControlStoragePairMatch    = "match"
	sidecarControlStoragePairMismatch = "mismatch"
)

// A pairing the list does not name.
const sidecarStoragePairingUnknown = "this island knows no such pairing"

// A Storage's pairings. Safe for concurrent use.
type SidecarPairings struct {
	storage *SidecarStorage
}

// Reads the pairings, and takes them into the state.
func (self *SidecarPairings) read(ctx context.Context) (*sidecarStoragePairings, error) {
	storage := self.storage
	pairings, err := storage.backend.pairings(ctx)
	if err = storage.errOf(err); err != nil {
		return nil, err
	}
	storage.takePairings(pairings)
	return pairings, nil
}

// pairings as the state's.
func (self *SidecarStorage) takePairings(pairings *sidecarStoragePairings) {
	if pairings == nil {
		return
	}
	self.update(func(state *sidecarStorageState) {
		state.PairingOpen, state.PairingOpenUntilMillis = pairings.open, pairings.openUntilMillis
		state.Pairings, state.Candidates = pairings.pairings, pairings.candidates
	})
}

// The devices Start may name: the network's other islands that sockets' list shows online now.
func (self *SidecarPairings) Candidates(callback SidecarDeviceListCallback) {
	self.storage.run1(sidecarStorageReadFaultOf[SidecarDeviceList](self.storage, callback), func(ctx context.Context) error {
		pairings, err := self.read(ctx)
		var list *SidecarDeviceList
		if err == nil {
			list = NewSidecarDeviceList()
			list.addAll(pairings.candidates...)
		} else if sidecarStoragePairingsRefused(err) {
			// Pro, Team or a network store: none, as List answers
			list, err = NewSidecarDeviceList(), nil
		}
		if callback != nil {
			trace(func() {
				callback.Result(list, err)
			})
		}
		return nil
	})
}

// This island's pairings, and those ended or retired lately; none on Pro, Team or a network store.
func (self *SidecarPairings) List(callback SidecarPairingListCallback) {
	self.storage.run1(sidecarStorageReadFaultOf[SidecarPairingList](self.storage, callback), func(ctx context.Context) error {
		pairings, err := self.read(ctx)
		var list *SidecarPairingList
		if err == nil {
			list = NewSidecarPairingList()
			list.addAll(pairings.pairings...)
		} else if sidecarStoragePairingsRefused(err) {
			list, err = NewSidecarPairingList(), nil
		}
		if callback != nil {
			trace(func() {
				callback.Result(list, err)
			})
		}
		return nil
	})
}

// Opens pairing on this device for the pairing window: the person's explicit act, as ur pair add is. Value: when it
// closes, in unix milliseconds.
func (self *SidecarPairings) Open(callback SidecarResultCallback) {
	storage := self.storage
	storage.run1(storage.faultOf(callback), func(ctx context.Context) error {
		pairings, err := storage.backend.openPairing(ctx)
		value := ""
		if err == nil {
			storage.takePairings(pairings)
			value = sidecarStorageMillisText(pairings.openUntilMillis)
		}
		storage.answer(callback, value, err)
		return nil
	})
}

// Offers a pairing to peerId, a candidate, or accepts the one it offered, after opening pairing here: the person's
// act. The answer is the pairing, confirming with its number once both sides are in; a refusal is the error, its text
// the refusal's code and words ("STORAGE_PAIR_OFFLINE: ..."), since a pairing's callback carries no code.
func (self *SidecarPairings) Start(peerId *Id, callback SidecarPairingCallback) {
	storage := self.storage
	if peerId == nil {
		self.answerPairing(callback, nil, &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a peer is named"})
		return
	}
	fault := func(err error) {
		self.answerPairing(callback, nil, err)
		storage.Refresh()
	}
	storage.run1(fault, func(ctx context.Context) error {
		pairing, err := storage.backend.startPairing(ctx, peerId)
		self.answerPairing(callback, pairing, err)
		storage.Refresh()
		return nil
	})
}

// Answers a pairing call: the pairing, or the refusal as the error, its code first ("STORAGE_PAIR_OFFLINE: ..."), since
// a pairing callback carries no result's code.
func (self *SidecarPairings) answerPairing(callback SidecarPairingCallback, pairing *SidecarPairing, err error) {
	if callback == nil {
		return
	}
	if err = self.storage.errOf(err); err != nil {
		pairing = nil
	} else if pairing == nil {
		err = errSidecarStorageReply
	}
	trace(func() {
		callback.Result(pairing, err)
	})
}

// The peer of pairingId, as the pairings read now name it.
func (self *SidecarPairings) peerOf(ctx context.Context, pairingId *Id) (*Id, error) {
	pairings, err := self.read(ctx)
	if err != nil {
		return nil, err
	}
	for _, pairing := range pairings.pairings {
		if pairing != nil && pairing.PairingId != nil && pairing.PairingId.id == pairingId.id && pairing.PeerId != nil {
			return pairing.PeerId, nil
		}
	}
	return nil, &sidecarStorageRefusal{code: sidecarStorageRefused, message: sidecarStoragePairingUnknown}
}

// The person's comparison of pairingId's number on this device: matches signs this island's admission of the peer for
// reach alone, the pairing paired once both islands have; false cancels it on both. Value: the pairing's state after.
func (self *SidecarPairings) Confirm(pairingId *Id, matches bool, callback SidecarResultCallback) {
	storage := self.storage
	if pairingId == nil {
		storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a pairing is named"})
		return
	}
	storage.runSigned(storage.faultOf(callback), func(ctx context.Context) error {
		peerId, err := self.peerOf(ctx, pairingId)
		value := ""
		if err == nil {
			var pairing *SidecarPairing
			pairing, err = storage.backend.confirmPairing(ctx, peerId, matches, storage.signer)
			if pairing != nil {
				value = pairing.State
			}
		}
		storage.answer(callback, value, err)
		storage.Refresh()
		return nil
	})
}

// Revokes peerId's pairing in this island's config, handed to the peer so its island revokes this device in turn: the
// person's act.
func (self *SidecarPairings) Unpair(peerId *Id, callback SidecarResultCallback) {
	storage := self.storage
	if peerId == nil {
		storage.answer(callback, "", &sidecarStorageRefusal{code: SidecarCodeInvalidArgument, message: "a peer is named"})
		return
	}
	storage.runSigned(storage.faultOf(callback), func(ctx context.Context) error {
		storage.answer(callback, "", storage.backend.unpair(ctx, peerId, storage.signer))
		storage.Refresh()
		return nil
	})
}

// Whether err is STORAGE_REFUSED: no pairing on Pro, Team or a network store, which List answers as none.
func sidecarStoragePairingsRefused(err error) bool {
	var refusal *sidecarStorageRefusal
	return errors.As(err, &refusal) && refusal.code == sidecarStorageRefused
}

// Unix milliseconds as a result's Value, "" for none.
func sidecarStorageMillisText(millis int64) string {
	if millis <= 0 {
		return ""
	}
	return strconv.FormatInt(millis, 10)
}

// The core's pairing as the bindings carry it.
func sidecarStoragePairingOfCore(pairing *sidecar.IslandPairing) *SidecarPairing {
	if pairing == nil {
		return nil
	}
	return &SidecarPairing{
		PairingId: sidecarIdOfValue(pairing.PairingId), PeerId: sidecarIdOfValue(pairing.PeerId), Peer: pairing.DeviceName,
		State: pairing.State, Number: sidecarStoragePairingNumber(pairing.Number), Confirmed: pairing.Confirmed,
		PeerConfirmed: pairing.PeerConfirmed, FilingPending: pairing.FilingPending, NotFiled: pairing.NotFiled, NotFiledByPeer: pairing.NotFiledByPeer, Receiver: pairing.Receiver, UnpairedByPeer: pairing.UnpairedByPeer,
		HandOffPending: pairing.HandOffPending, UnpairNeedsConfirmation: pairing.UnpairNeedsConfirmation,
		SinceMillis: pairing.SinceMs,
	}
}

// The pairing number in 12 groups of 5, as both devices show it; "" for none.
func sidecarStoragePairingNumber(number string) string {
	if number == "" {
		return ""
	}
	return sidecar.FormatSafetyNumber(number)
}

// The core's pairings as the backend reads them.
func sidecarStoragePairingsOfCore(pairings *sidecar.IslandPairings) *sidecarStoragePairings {
	read := &sidecarStoragePairings{pairings: []*SidecarPairing{}, candidates: []*SidecarDevice{}}
	if pairings == nil {
		return read
	}
	read.open, read.openUntilMillis = pairings.Open, pairings.OpenUntilMs
	for _, pairing := range pairings.Pairings {
		if bound := sidecarStoragePairingOfCore(pairing); bound != nil {
			read.pairings = append(read.pairings, bound)
		}
	}
	for _, candidate := range pairings.Candidates {
		if candidate != nil {
			read.candidates = append(read.candidates, &SidecarDevice{
				SidecarId: sidecarIdOfValue(candidate.SidecarId), Name: candidate.DeviceName, State: sidecarStorageDeviceLive,
			})
		}
	}
	return read
}

// A pairing act's error as the sdk's refusal, the error unchanged where it is no refusal.
func sidecarStoragePairingErr(err error) error {
	if err == nil {
		return nil
	}
	if refusal := sidecar.StoragePairingRefusal(err); refusal != nil {
		return &sidecarStorageRefusal{code: refusal.Code, message: refusal.Message}
	}
	return sidecarStorageLocalErr(err)
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) pairings(ctx context.Context) (*sidecarStoragePairings, error) {
	pairings, err := self.local.IslandPairings(ctx)
	if err != nil {
		return nil, sidecarStoragePairingErr(err)
	}
	return sidecarStoragePairingsOfCore(pairings), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) openPairing(ctx context.Context) (*sidecarStoragePairings, error) {
	err := self.work(func() error {
		_, err := self.local.OpenIslandPairing(sidecar.SidecarActConfirmed)
		return err
	})
	if err != nil {
		return nil, sidecarStoragePairingErr(err)
	}
	return self.pairings(ctx)
}

// See sidecarStorageBackend: opens pairing here first, as storage.pair does.
func (self *sidecarStorageLocalBackend) startPairing(ctx context.Context, peerId *Id) (*SidecarPairing, error) {
	var pairing *sidecar.IslandPairing
	err := self.work(func() error {
		if _, err := self.local.OpenIslandPairing(sidecar.SidecarActConfirmed); err != nil {
			return err
		}
		var err error
		pairing, err = self.local.StartIslandPairing(ctx, sidecar.Id(peerId.id), sidecar.SidecarActConfirmed)
		return err
	})
	if err != nil {
		return nil, sidecarStoragePairingErr(err)
	}
	return sidecarStoragePairingOfCore(pairing), nil
}

// Whether this computer's person unlocks it for a match: never on a phone, whose key asks.
func (self *sidecarStorageLocalBackend) asksUnlock() bool {
	return self.unlocker != nil && self.unlocker() != nil
}

// See sidecarStorageBackend. A match signed and held while the peer is away answers as it stands, the peer told later,
// as storage.pair does. On a computer a match lets the peer in, so its person unlocks it, or answers with their key.
func (self *sidecarStorageLocalBackend) confirmPairing(ctx context.Context, peerId *Id, matches bool, signer SidecarPresenceSigner) (*SidecarPairing, error) {
	if self.asksUnlock() {
		ctx = self.unlocker().lettingIn(ctx)
	}
	var pairing *sidecar.IslandPairing
	err := self.work(func() error {
		var err error
		pairing, err = self.local.ConfirmIslandPairing(ctx, sidecar.Id(peerId.id), matches, sidecar.SidecarActConfirmed,
			sidecarActCheckOf(signer, SidecarPresenceActPairDevice, ""))
		if pairing != nil && errors.Is(err, sidecar.ErrIslandPairingOffline) {
			err = nil
		}
		return err
	})
	if err != nil {
		return nil, sidecarStoragePairingErr(err)
	}
	return sidecarStoragePairingOfCore(pairing), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageLocalBackend) unpair(ctx context.Context, peerId *Id, signer SidecarPresenceSigner) error {
	err := self.work(func() error {
		return self.local.UnpairIsland(ctx, sidecar.Id(peerId.id), sidecar.SidecarActConfirmed, sidecarActCheckOf(signer, SidecarPresenceActUnpairDevice, ""))
	})
	return sidecarStoragePairingErr(err)
}

// One pairing as the daemon names it (the root's IslandPairing).
type sidecarControlStoragePairing struct {
	PairingId               *Id    `json:"pairing_id"`
	PeerId                  *Id    `json:"sidecar_id"`
	DeviceName              string `json:"device_name,omitempty"`
	State                   string `json:"state"`
	Number                  string `json:"number,omitempty"`
	Confirmed               bool   `json:"confirmed,omitempty"`
	PeerConfirmed           bool   `json:"peer_confirmed,omitempty"`
	FilingPending           bool   `json:"filing_pending,omitempty"`
	NotFiled                bool   `json:"not_filed,omitempty"`
	NotFiledByPeer          bool   `json:"not_filed_by_peer,omitempty"`
	Receiver                bool   `json:"receiver,omitempty"`
	UnpairedByPeer          bool   `json:"unpaired_by_peer,omitempty"`
	HandOffPending          bool   `json:"hand_off_pending,omitempty"`
	UnpairNeedsConfirmation bool   `json:"unpair_needs_confirmation,omitempty"`
	SinceMs                 int64  `json:"since_ms,omitempty"`
}

// The pairing as the bindings carry it.
func (self *sidecarControlStoragePairing) bound() *SidecarPairing {
	if self == nil {
		return nil
	}
	return &SidecarPairing{
		PairingId: self.PairingId, PeerId: self.PeerId, Peer: self.DeviceName, State: self.State,
		Number: sidecarStoragePairingNumber(self.Number), Confirmed: self.Confirmed, PeerConfirmed: self.PeerConfirmed,
		FilingPending: self.FilingPending, NotFiled: self.NotFiled, NotFiledByPeer: self.NotFiledByPeer, Receiver: self.Receiver, UnpairedByPeer: self.UnpairedByPeer, HandOffPending: self.HandOffPending,
		UnpairNeedsConfirmation: self.UnpairNeedsConfirmation, SinceMillis: self.SinceMs,
	}
}

// One candidate as the daemon names it.
type sidecarControlStorageCandidate struct {
	SidecarId  *Id    `json:"sidecar_id"`
	DeviceName string `json:"device_name,omitempty"`
}

// storage.pairings' list.
type sidecarControlStoragePairings struct {
	Open        bool                              `json:"open"`
	OpenUntilMs int64                             `json:"open_until_ms,omitempty"`
	Pairings    []*sidecarControlStoragePairing   `json:"pairings"`
	Candidates  []*sidecarControlStorageCandidate `json:"candidates"`
}

// The list as the backend reads it.
func (self *sidecarControlStoragePairings) bound() *sidecarStoragePairings {
	read := &sidecarStoragePairings{pairings: []*SidecarPairing{}, candidates: []*SidecarDevice{}}
	if self == nil {
		return read
	}
	read.open, read.openUntilMillis = self.Open, self.OpenUntilMs
	for _, pairing := range self.Pairings {
		if bound := pairing.bound(); bound != nil {
			read.pairings = append(read.pairings, bound)
		}
	}
	for _, candidate := range self.Candidates {
		if candidate != nil {
			read.candidates = append(read.candidates, &SidecarDevice{SidecarId: candidate.SidecarId, Name: candidate.DeviceName, State: sidecarStorageDeviceLive})
		}
	}
	return read
}

// Each pairing method's reply.
type sidecarControlStoragePairReply struct {
	Pairing  *sidecarControlStoragePairing  `json:"pairing,omitempty"`
	Pairings *sidecarControlStoragePairings `json:"pairings,omitempty"`
	Refusal  *sidecarControlStorageRefusal  `json:"refusal,omitempty"`
}

// storage.pair's params.
type sidecarControlStoragePairParams struct {
	Network string `json:"network,omitempty"`
	Peer    *Id    `json:"peer,omitempty"`
	Confirm string `json:"confirm,omitempty"`
}

// storage.unpair's params.
type sidecarControlStorageUnpairParams struct {
	Network string `json:"network,omitempty"`
	Peer    *Id    `json:"peer"`
}

// A pairing method's call, confirmed or not.
func (self *sidecarStorageRemoteBackend) callPair(ctx context.Context, method string, params any, confirmed bool) (*sidecarControlStoragePairReply, error) {
	reply := &sidecarControlStoragePairReply{}
	if err := self.remote.call(ctx, method, params, confirmed, reply); err != nil {
		return nil, err
	}
	if err := reply.Refusal.refusal(); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) pairings(ctx context.Context) (*sidecarStoragePairings, error) {
	reply, err := self.callPair(ctx, sidecarControlMethodStoragePairings, &sidecarControlStorageParams{Network: self.network()}, false)
	if err != nil {
		return nil, err
	}
	return reply.Pairings.bound(), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) openPairing(ctx context.Context) (*sidecarStoragePairings, error) {
	reply, err := self.callPair(ctx, sidecarControlMethodStoragePair, &sidecarControlStoragePairParams{Network: self.network()}, true)
	if err != nil {
		return nil, err
	}
	return reply.Pairings.bound(), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) startPairing(ctx context.Context, peerId *Id) (*SidecarPairing, error) {
	reply, err := self.callPair(ctx, sidecarControlMethodStoragePair, &sidecarControlStoragePairParams{Network: self.network(), Peer: peerId}, true)
	if err != nil {
		return nil, err
	}
	if reply.Pairing == nil {
		return nil, errSidecarStorageReply
	}
	return reply.Pairing.bound(), nil
}

// A two-call act's finish: its reply's refusal, or the pairing it names. It has a session of its own, since the daemon
// may ask the person to unlock the computer before the first call answers, and the app's other calls go on meanwhile.
func (self *sidecarStorageRemoteBackend) presenceAct(ctx context.Context, beginMethod string, params any, finishMethod string, signer SidecarPresenceSigner) (*sidecarControlStoragePairReply, error) {
	reply := &sidecarControlStoragePairReply{}
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	refusal, err := sidecarRemotePresenceAct(ctx, session, self.network(), beginMethod, params, finishMethod, signer, reply)
	if err != nil {
		if errors.Is(err, errSidecarPresenceRefused) || errors.Is(err, errSidecarPresenceNoSigner) || errors.Is(err, errSidecarPresenceEvidence) {
			// nothing was signed: the act lapses on the daemon
			return nil, &sidecarStorageRefusal{code: sidecarStorageRefused, message: err.Error()}
		}
		return nil, err
	}
	if refusal != nil {
		reply.Refusal = &sidecarControlStorageRefusal{Code: refusal.Code, Message: "the daemon refused the act before anything was signed"}
	}
	if reply.Refusal != nil {
		if reason, ok := strings.CutPrefix(reply.Refusal.Code, sidecar.HarnessLinkUnlockPrefix); ok {
			// said as the core's own refusal is in an app that holds the core
			return nil, sidecarStoragePairingErr(&sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockReason(reason)})
		}
		return nil, reply.Refusal.refusal()
	}
	return reply, nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) confirmPairing(ctx context.Context, peerId *Id, matches bool, signer SidecarPresenceSigner) (*SidecarPairing, error) {
	confirm := sidecarControlStoragePairMismatch
	if matches {
		confirm = sidecarControlStoragePairMatch
	}
	params := &sidecarControlStoragePairParams{Network: self.network(), Peer: peerId, Confirm: confirm}
	reply, err := self.presenceAct(ctx, sidecarControlMethodStoragePairBegin, params, sidecarControlMethodStoragePairFinish, signer)
	if err != nil {
		return nil, err
	}
	return reply.Pairing.bound(), nil
}

// See sidecarStorageBackend.
func (self *sidecarStorageRemoteBackend) unpair(ctx context.Context, peerId *Id, signer SidecarPresenceSigner) error {
	params := &sidecarControlStorageUnpairParams{Network: self.network(), Peer: peerId}
	_, err := self.presenceAct(ctx, sidecarControlMethodStorageUnpairBegin, params, sidecarControlMethodStorageUnpairFinish, signer)
	return err
}

// ST18's controls for the app, omitted on an unread island. Each candidate
// is a sidecar id and each other action names one exact pairing id. These
// are display choices only. The person's click still calls Pairings().
type sidecarStoragePairingControls struct {
	Open       bool              `json:"open"`
	Candidates []*Id             `json:"candidates"`
	Actions    map[string]string `json:"actions"`
}

// A failed read can retain old rows for display. Never act on one. A
// revoked peer may still need a local unpair, and an expired filing a retry.
func (self *sidecarStorageState) pairingControls(nowMillis int64) *sidecarStoragePairingControls {
	if self.Status == nil || self.Status.Mode != SidecarStorageStoreIsland || !self.Status.HolderThis {
		return nil
	}
	for _, part := range self.Unavailable {
		if part != nil && (part.Part == sidecarStoragePartStatus || part.Part == sidecarStoragePartPairings) {
			return nil
		}
	}
	controls := &sidecarStoragePairingControls{
		Open:       self.PairingOpen && nowMillis < self.PairingOpenUntilMillis,
		Candidates: []*Id{},
		Actions:    map[string]string{},
	}
	if controls.Open {
		for _, device := range self.Candidates {
			if device != nil && device.SidecarId != nil && device.State == sidecarStorageDeviceLive {
				controls.Candidates = append(controls.Candidates, device.SidecarId)
			}
		}
	}
	for _, pair := range self.Pairings {
		if pair == nil || pair.PeerId == nil || pair.PairingId == nil {
			continue
		}
		id := pair.PairingId.String()
		switch pair.State {
		case sidecar.IslandPairingPaired:
			controls.Actions[id] = "unpair"
		case sidecar.IslandPairingEnded:
			if pair.NotFiled {
				// takes the notice away
				controls.Actions[id] = "unpair"
			}
			if !pair.HandOffPending && (pair.UnpairNeedsConfirmation || pair.UnpairedByPeer) {
				controls.Actions[id] = "unpair"
			}
		case sidecar.IslandPairingIncoming:
			if controls.Open {
				controls.Actions[id] = "start"
			}
		case sidecar.IslandPairingConfirming:
			if controls.Open && !pair.Confirmed {
				digits := strings.Join(strings.Fields(pair.Number), "")
				// The core leaves a wrong-length input unchanged.
				if digits != pair.Number && strings.Trim(digits, "0123456789") == "" && sidecar.FormatSafetyNumber(digits) == pair.Number {
					controls.Actions[id] = "compare"
				}
			}
		}
	}
	return controls
}
