//go:build !ios_extension && !js

package sdk

// sidecar_storage_pairing_view_source.go -- Paired devices over one Sidecar's
// Storage().Pairings().

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long a pairing that ended is shown.
const sidecarPairingEndedShown = 7 * 24 * time.Hour

type sidecarStoragePairingSource struct {
	sidecarStorageCoreSource
}

// Opens Paired devices for the member signed in to api. It shows nothing once
// they are not.
func (self *Sidecar) OpenStoragePairingViewController(api *Api) *SidecarStoragePairingViewController {
	return newSidecarStoragePairingViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarStoragePairingSource{sidecarStorageCoreSource{owner: self}},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// See sidecarStoragePairingViewSource.
func (self *sidecarStoragePairingSource) reading() (*sidecarPairingReading, error) {
	view, err := self.now()
	if view == nil {
		return nil, err
	}
	if err == nil {
		err = view.readError(sidecarStoragePartPairings)
	}
	return sidecarPairingReadingOf(view), err
}

// The page's rows and what each may do, by the storage's own controls: none
// while a part they rest on was not read.
func sidecarPairingReadingOf(view *sidecarStorageView) *sidecarPairingReading {
	reading := &sidecarPairingReading{keyNumbers: map[string]string{}}
	controls := view.PairingControls
	switch {
	case controls != nil:
		reading.canPair = true
	case view.Status.Mode == SidecarStorageStoreNetwork:
		reading.reasonId = SidecarPairingReasonIndexer
		return reading
	case view.Status.Mode == SidecarStorageStoreHosted:
		reading.reasonId = SidecarPairingReasonHosted
		return reading
	default:
		reading.reasonId = SidecarPairingReasonUnread
		controls = &sidecarStoragePairingControls{}
	}
	if controls.Open {
		reading.openUntilMillis = view.PairingOpenUntilMillis
	}
	// a device with a pairing that stands, or one whose end is not done, is not
	// picked again
	heldPeerIds := map[string]bool{}
	if view.Status.HolderId != nil {
		heldPeerIds[view.Status.HolderId.String()] = true
	}
	for _, pairing := range view.Pairings {
		if pairing == nil || pairing.PairingId == nil || pairing.PeerId == nil {
			continue
		}
		unended := pairing.HandOffPending || pairing.UnpairedByPeer || pairing.UnpairNeedsConfirmation
		over := pairing.State == sidecar.IslandPairingEnded || pairing.State == sidecar.IslandPairingRetired
		if over && !unended && (pairing.SinceMillis <= 0 || pairing.SinceMillis < view.nowMillis-sidecarPairingEndedShown.Milliseconds()) {
			continue
		}
		row := &SidecarStoragePairingRow{
			Key:           pairing.PairingId.String(),
			GroupId:       SidecarPairingGroupWaiting,
			DeviceName:    sidecarShownName(pairing.Peer),
			StateId:       pairing.State,
			SinceMillis:   pairing.SinceMillis,
			Confirmed:     pairing.Confirmed,
			PeerConfirmed: pairing.PeerConfirmed,
			ReceivesMail:  pairing.Receiver,
			EndingWaits:   pairing.HandOffPending,
			peerId:        pairing.PeerId.String(),
		}
		switch {
		case over:
			row.GroupId = SidecarPairingGroupEnded
		case pairing.State == sidecar.IslandPairingPaired:
			row.GroupId = SidecarPairingGroupPaired
		}
		heldPeerIds[row.peerId] = heldPeerIds[row.peerId] || !over || unended
		switch controls.Actions[row.Key] {
		case "start":
			row.ActionId = SidecarPairingActionOffer
		case "compare":
			if number := sidecarPairingNumberText(pairing.Number); number != "" {
				row.ActionId = SidecarPairingActionCompare
				reading.keyNumbers[row.Key] = number
			}
		case "unpair":
			row.ActionId = SidecarPairingActionUnpair
			row.UnpairAgain = over
		}
		reading.rows = append(reading.rows, row)
	}
	names := map[string]string{}
	for _, device := range view.Candidates {
		if device != nil && device.SidecarId != nil {
			names[device.SidecarId.String()] = sidecarShownName(device.Name)
		}
	}
	for _, sidecarId := range controls.Candidates {
		if peerId := sidecarId.String(); !heldPeerIds[peerId] {
			heldPeerIds[peerId] = true
			reading.rows = append(reading.rows, &SidecarStoragePairingRow{
				Key: "device/" + peerId, GroupId: SidecarPairingGroupCandidate, DeviceName: names[peerId],
				ActionId: SidecarPairingActionOffer, peerId: peerId,
			})
		}
	}
	groupIds := []string{SidecarPairingGroupWaiting, SidecarPairingGroupPaired, SidecarPairingGroupCandidate, SidecarPairingGroupEnded}
	slices.SortStableFunc(reading.rows, func(a *SidecarStoragePairingRow, b *SidecarStoragePairingRow) int {
		order := cmp.Compare(slices.Index(groupIds, a.GroupId), slices.Index(groupIds, b.GroupId))
		if order == 0 && a.GroupId == SidecarPairingGroupEnded {
			order = cmp.Compare(b.SinceMillis, a.SinceMillis)
		}
		return cmp.Or(order, cmp.Compare(a.DeviceName, b.DeviceName), cmp.Compare(a.Key, b.Key))
	})
	for i, row := range reading.rows {
		row.place = i
	}
	return reading
}

// See sidecarStoragePairingViewSource.
func (self *sidecarStoragePairingSource) open(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Pairings().Open(callback)
	})
}

// A pairing's answer as a result's: a refusal comes as its error.
type sidecarPairingAnswers struct {
	storage  *SidecarStorage
	callback SidecarResultCallback
}

func (self sidecarPairingAnswers) Result(pairing *SidecarPairing, err error) {
	self.storage.answer(self.callback, "", err)
}

// See sidecarStoragePairingViewSource.
func (self *sidecarStoragePairingSource) offer(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	peerId, err := ParseId(row.peerId)
	if err != nil {
		return nil, err
	}
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Pairings().Start(peerId, sidecarPairingAnswers{storage: storage, callback: callback})
	})
}

// See sidecarStoragePairingViewSource.
func (self *sidecarStoragePairingSource) confirm(ctx context.Context, row *SidecarStoragePairingRow, matches bool) (*SidecarResult, error) {
	pairingId, err := ParseId(row.Key)
	if err != nil {
		return nil, err
	}
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Pairings().Confirm(pairingId, matches, callback)
	})
}

// See sidecarStoragePairingViewSource.
func (self *sidecarStoragePairingSource) unpair(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	peerId, err := ParseId(row.peerId)
	if err != nil {
		return nil, err
	}
	return self.act(ctx, func(storage *SidecarStorage, callback SidecarResultCallback) {
		storage.Pairings().Unpair(peerId, callback)
	})
}
