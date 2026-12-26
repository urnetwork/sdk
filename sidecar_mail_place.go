//go:build !ios_extension && (!js || sidecar_page)

// GetMailPlace (§18.5's Mail on Community; D-SDK-41; owner decision 816's answers 23 and 25; STORAGE-814.md T63): where
// this network's mail lives for this device, so an app shows Burner's mail, the receiver's live mail, or "Mail is on
// <receiver>" with Pair and Set up a store indexer (DESIGN-UI.md's B1, B2 and B8; D-UI-14).
//
//	mode      store: this device reads mail from its current store, hosted, the network store, or its own island as
//	          the receiver (the core's place local, mail on). paired: from the receiver's island, live through it
//	          (remote). elsewhere: on the receiver's island, which this device is not paired with (on_receiver). off:
//	          mail is not enabled (local, mail off)
//	receiver  ReceiverId is the receiver's sidecar_id, the device sockets' list shows on smtp/25/mx or the paired
//	          receiver; nil when store or off, or elsewhere with no receiver listed, "another of your devices, offline".
//	          ReceiverClientId is the client that listing names, which the app resolves to the device's name through
//	          its own api session (STORAGE-814.md section 7's reading); Receiver is the name where the core read one,
//	          else ""
//	online    paired: the receiver answered this device's last call, or nothing has failed yet, and OfflineSinceMillis
//	          dates the first failure since its last answer while it is away; elsewhere: the receiver is listed now
//	backends  local: the core's MailClient.Place, and its Status for whether mail is on where the place is local;
//	          remote: ur daemon's mail.place (cli's cmd_mail_place.go), then mail.status alike. Both plain reads
//	codes     every SidecarMail call answers MAIL_ON_RECEIVER where the mail is on a receiver this device is not paired
//	          with, and EVS_HOLDER_OFFLINE where its paired receiver is away and the call is an act or a read this
//	          device did not keep, never queued (sidecarMailCodeOf; the core's remote mail decides each)
//
// Pair is Storage().Pairings()' and the store indexer Storage().SetStoreIndexer's (storage-sdk); the book offers both
// (sidecar_mail_book.go). Nothing here logs a receiver (I-13).

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// GetMailPlace's modes. A format value: apps read them.
const (
	SidecarMailPlaceStore     = "store"
	SidecarMailPlacePaired    = "paired"
	SidecarMailPlaceElsewhere = "elsewhere"
	SidecarMailPlaceOff       = "off"
)

// The codes of a call on a Community device whose store holds no mail repos (the file's comment), as the core names
// them. Format values: apps read them.
const (
	sidecarMailCodeOnReceiver    = sidecar.MailOnReceiverCode
	sidecarMailCodeHolderOffline = sidecar.EvsHolderOfflineCode
)

// The control method the remote backend reads the place through, as cli's cmd_mail_place.go names it.
const sidecarControlMethodMailPlace = "mail.place"

// Where this network's mail lives for this device (the file's comment). json in the C ABI.
type SidecarMailPlace struct {
	// The place was read.
	Ok bool `json:"ok"`
	// One of the SidecarMailPlace modes.
	Mode string `json:"mode,omitempty"`
	// The receiver's sidecar_id.
	ReceiverId *Id `json:"receiver_id,omitempty"`
	// The client its smtp/25/mx listing names, nil where none did yet.
	ReceiverClientId *Id `json:"receiver_client_id,omitempty"`
	// Its device name where the core read one, else "".
	Receiver string `json:"receiver,omitempty"`
	// paired: answering; elsewhere: listed now.
	ReceiverOnline bool `json:"receiver_online"`
	// paired and away: since when, in ms since the epoch; 0 otherwise.
	OfflineSinceMillis int64 `json:"offline_since_millis,omitempty"`
	// A MAIL_ code, for a refusal.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Answers a GetMailPlace once.
type SidecarMailPlaceCallback connect.ApiCallback[*SidecarMailPlace]

// What a backend that can tell the place answers: the core's place.
type sidecarMailPlaceBackend interface {
	mailPlace(ctx context.Context) (*sidecar.MailPlace, error)
}

// Where this network's mail lives for this device (the file's comment): Ok with the place, or a refusal's code.
func (self *SidecarMail) GetMailPlace(callback SidecarMailPlaceCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarMailPlace {
			if err := self.callErr(); err != nil {
				result := sidecarMailResultOf("", err)
				return &SidecarMailPlace{Code: result.Code, Message: result.Message}
			}
			place, err := self.mailPlace(ctx)
			if err != nil {
				result := sidecarMailResultOf("", err)
				return &SidecarMailPlace{Code: result.Code, Message: result.Message}
			}
			return place
		}, connect.ApiCallback[*SidecarMailPlace](callback))
	})
}

// What tells whether mail is on where the place is local: the read backends' status.
type sidecarMailStatusBackend interface {
	status(ctx context.Context) (*sidecarMailStatus, error)
}

// The place through this mail's backend (the file's comment).
func (self *SidecarMail) mailPlace(ctx context.Context) (*SidecarMailPlace, error) {
	return sidecarMailPlaceOf(ctx, self.backend)
}

// The place through backend, which the book pins for one State (the file's comment).
func sidecarMailPlaceOf(ctx context.Context, backend sidecarMailBackend) (*SidecarMailPlace, error) {
	placer, ok := backend.(sidecarMailPlaceBackend)
	if !ok {
		return nil, errSidecarMailNotLanded("tell where its mail is")
	}
	place, err := placer.mailPlace(ctx)
	if err != nil {
		return nil, err
	}
	if place == nil {
		return nil, errSidecarMailPlaceEmpty
	}
	answer := &SidecarMailPlace{Ok: true}
	switch place.Kind {
	case sidecar.MailPlaceLocal:
		reader, ok := backend.(sidecarMailStatusBackend)
		if !ok {
			return nil, errSidecarMailNotLanded("tell whether its mail is on")
		}
		status, err := reader.status(ctx)
		if err != nil {
			return nil, err
		}
		answer.Mode = SidecarMailPlaceOff
		if status != nil && status.Enabled {
			answer.Mode = SidecarMailPlaceStore
		}
		return answer, nil
	case sidecar.MailPlaceRemote:
		answer.Mode = SidecarMailPlacePaired
		answer.ReceiverOnline = place.Online
		if !place.Online && !place.OfflineSince.IsZero() {
			answer.OfflineSinceMillis = place.OfflineSince.UnixMilli()
		}
	case sidecar.MailPlaceOnReceiver:
		answer.Mode = SidecarMailPlaceElsewhere
		// listed now, as the core read the smtp/25/mx list for this answer
		answer.ReceiverOnline = place.Receiver != nil
	default:
		return nil, errSidecarMailPlaceUnknown
	}
	if receiver := place.Receiver; receiver != nil && receiver.SidecarId != (sidecar.Id{}) {
		answer.ReceiverId = newId([16]byte(receiver.SidecarId))
		if receiver.ClientId != (sidecar.Id{}) {
			answer.ReceiverClientId = newId([16]byte(receiver.ClientId))
		}
		answer.Receiver = receiver.Name
	}
	return answer, nil
}

var (
	// The core or the daemon answered no place, and no error either.
	errSidecarMailPlaceEmpty = errors.New("the sidecar answered no place for its mail")
	// The core or the daemon answered a place this sdk does not know: shown as nothing, never guessed.
	errSidecarMailPlaceUnknown = errors.New("the sidecar answered a place for its mail this app does not know")
)

// See sidecarMailPlaceBackend: the core's MailClient.Place.
func (self *sidecarMailCoreBackend) mailPlace(ctx context.Context) (*sidecar.MailPlace, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.Place(ctx)
}

// What tells whether this device may make the mail's receiver the network's storage (the core's CanSetUpMailStore), asked
// only where the mail is on a device that this one isn't paired with. One that can't tell offers nothing.
type sidecarMailStoreOffer interface {
	offersStore(ctx context.Context) bool
}

// See sidecarMailStoreOffer: the core's own answer, which asks no other device.
func (self *sidecarMailCoreBackend) offersStore(ctx context.Context) bool {
	return self.canSetUpStore != nil && self.canSetUpStore()
}

// See sidecarMailStoreOffer: the daemon's mail.store.allowed. One older than the setup offers none.
func (self *sidecarMailRemoteBackend) offersStore(ctx context.Context) bool {
	reply := &sidecarControlMailStoreAllowedReply{}
	err := self.remote.call(ctx, sidecarControlMethodMailStoreAllowed, &sidecarControlMailPlaceParams{Network: self.network()}, false, reply)
	return err == nil && reply.Allowed
}

// The daemon's method and its answer, as cli's daemon registers them (daemon_mail_store.go).
const sidecarControlMethodMailStoreAllowed = "mail.store.allowed"

type sidecarControlMailStoreAllowedReply struct {
	Allowed bool `json:"allowed"`
}

// mail.place's params, as cli's urNetworkParams names them.
type sidecarControlMailPlaceParams struct {
	Network string `json:"network,omitempty"`
}

// See sidecarMailPlaceBackend: the daemon's mail.place, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) mailPlace(ctx context.Context) (*sidecar.MailPlace, error) {
	var reply *sidecar.MailPlace
	if err := self.remote.call(ctx, sidecarControlMethodMailPlace, &sidecarControlMailPlaceParams{Network: self.network()}, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "tell where its daemon's mail is")
	}
	return reply, nil
}

var (
	_ sidecarMailPlaceBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailPlaceBackend = (*sidecarMailRemoteBackend)(nil)
	_ sidecarMailStoreOffer   = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailStoreOffer   = (*sidecarMailRemoteBackend)(nil)
)
