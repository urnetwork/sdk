//go:build !ios_extension && !js && !ios && !android

// GetMailPlace and the remote mail codes (D-SDK-41; STORAGE-814.md T63) through each adapter: the core's places on a
// scripted backend, mapped to store, off, paired and elsewhere with the receiver's ids, its name and its state; ur
// daemon's mail.place and mail.status over the remote backend, and a daemon that predates the method answering
// MAIL_UNAVAILABLE; MAIL_ON_RECEIVER and EVS_HOLDER_OFFLINE from the core's errors and the daemon's refusals alike;
// and the book's state, which on an unpaired device says "Mail is on <receiver>" with Pair and a store indexer in
// place of every list, and on a paired one whose receiver is away still reads what the backend answers. The core's
// remote mail itself is sidecar's mail_remote*_test.go's; FS-148's app-host case is sidecartest/fault's.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A scripted backend that also tells the place and mail's status, as the core's and the daemon's do.
type testMailPlaceBackend struct {
	*testMailBackend
	place    *sidecar.MailPlace
	placeErr error
	enabled  bool
	// this device may make another one the network's storage
	store bool
	// the place calls it took
	placeCalls int
}

func (self *testMailPlaceBackend) offersStore(ctx context.Context) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.store
}

func (self *testMailPlaceBackend) mailPlace(ctx context.Context) (*sidecar.MailPlace, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.placeCalls += 1
	return self.place, self.placeErr
}

func (self *testMailPlaceBackend) status(ctx context.Context) (*sidecarMailStatus, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecarMailStatus{Enabled: self.enabled}, nil
}

// GetMailPlace's answer on mail, failing the test unless it answered.
func testMailPlace(t *testing.T, mail *SidecarMail) *SidecarMailPlace {
	t.Helper()
	callback := newTestEvsCallback[*SidecarMailPlace]()
	mail.GetMailPlace(callback)
	place, err := callback.await(t)
	if err != nil || place == nil {
		t.Fatalf("GetMailPlace answered %+v, %v", place, err)
	}
	return place
}

// The core's every place, as GetMailPlace maps it: local with mail on is store and with mail off is off, naming no
// receiver; remote is paired, online or away since a time; on_receiver is elsewhere, naming the listed receiver by
// sidecar_id, client and name, or none with none listed; an unknown place and a failing core answer a refusal.
func TestSidecarMailPlaceModes(t *testing.T) {
	receiverId, clientId := sidecar.NewId(), sidecar.NewId()
	since := time.UnixMilli(1_765_000_000_000)
	receiver := &sidecar.MailPlaceReceiver{SidecarId: receiverId, ClientId: clientId, Name: "sam-laptop"}
	for _, each := range []struct {
		name    string
		place   *sidecar.MailPlace
		enabled bool
		check   func(place *SidecarMailPlace) bool
	}{
		{name: "store", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceLocal, Online: true}, enabled: true, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlaceStore && place.ReceiverId == nil && place.Receiver == ""
		}},
		{name: "off", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceLocal, Online: true}, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlaceOff && place.ReceiverId == nil
		}},
		{name: "paired", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: receiver, Online: true}, enabled: true, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlacePaired && place.ReceiverOnline && place.ReceiverId != nil && place.ReceiverId.id == receiverId &&
				place.ReceiverClientId != nil && place.ReceiverClientId.id == clientId && place.Receiver == "sam-laptop" && place.OfflineSinceMillis == 0
		}},
		{name: "paired away", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: receiver, OfflineSince: since}, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlacePaired && !place.ReceiverOnline && place.OfflineSinceMillis == since.UnixMilli()
		}},
		{name: "elsewhere", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver, Receiver: &sidecar.MailPlaceReceiver{SidecarId: receiverId}}, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlaceElsewhere && place.ReceiverOnline && place.ReceiverId != nil && place.ReceiverId.id == receiverId &&
				place.ReceiverClientId == nil && place.Receiver == ""
		}},
		{name: "elsewhere unlisted", place: &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver}, check: func(place *SidecarMailPlace) bool {
			return place.Mode == SidecarMailPlaceElsewhere && !place.ReceiverOnline && place.ReceiverId == nil
		}},
	} {
		backend := &testMailPlaceBackend{testMailBackend: &testMailBackend{}, place: each.place, enabled: each.enabled}
		place := testMailPlace(t, newTestSidecarMail(t, backend))
		if !place.Ok || place.Code != "" || !each.check(place) {
			t.Errorf("%s answered %+v", each.name, place)
		}
		encoded, err := json.Marshal(place)
		if err != nil || !strings.Contains(string(encoded), `"mode":"`+place.Mode+`"`) {
			t.Errorf("%s's json %s: %v", each.name, encoded, err)
		}
	}
	for name, backend := range map[string]sidecarMailBackend{
		"an unknown place":           &testMailPlaceBackend{testMailBackend: &testMailBackend{}, place: &sidecar.MailPlace{Kind: "somewhere"}},
		"no place":                   &testMailPlaceBackend{testMailBackend: &testMailBackend{}},
		"a failing core":             &testMailPlaceBackend{testMailBackend: &testMailBackend{}, placeErr: sidecar.ErrMailUnbound},
		"no core":                    &sidecarMailCoreBackend{},
		"a backend that cannot tell": &testMailBackend{},
	} {
		place := testMailPlace(t, newTestSidecarMail(t, backend))
		if place.Ok || place.Mode != "" || place.Code == "" {
			t.Errorf("%s answered %+v", name, place)
		}
	}
}

// Over ur daemon: mail.place's answer as the core wrote it, unconfirmed, mapped as the core's is; mail.status telling
// store from off; and a daemon that predates mail.place answering MAIL_UNAVAILABLE.
func TestSidecarMailPlaceOverTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	receiverId, clientId := sidecar.NewId(), sidecar.NewId()
	var answerPlace *sidecar.MailPlace
	var storeAllowed *sidecar.DaemonMailStoreAllowedReply
	enabled := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailPlace:
			if answerPlace == nil {
				return nil, nil, false
			}
			if request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: -32602, Message: "a plain read is sent unconfirmed"}, true
			}
			return answerPlace, nil, true
		case sidecarControlMethodMailStatus:
			return map[string]any{"enabled": enabled}, nil, true
		case sidecar.DaemonMethodMailStoreAllowed:
			if storeAllowed == nil {
				return nil, nil, false
			}
			return storeAllowed, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail()
	offer, ok := mail.backend.(sidecarMailStoreOffer)
	if !ok || offer.offersStore(t.Context()) {
		t.Fatal("a daemon older than the setup offers it")
	}
	for _, allowed := range []bool{true, false} {
		storeAllowed = &sidecar.DaemonMailStoreAllowedReply{Allowed: allowed}
		if offer.offersStore(t.Context()) != allowed {
			t.Errorf("the daemon's answer %t isn't the offer", allowed)
		}
	}

	if place := testMailPlace(t, mail); place.Ok || place.Code != sidecarMailCodeUnavailable {
		t.Fatalf("a daemon with no mail.place answered %+v", place)
	}
	answerPlace = &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: &sidecar.MailPlaceReceiver{SidecarId: receiverId, ClientId: clientId}, Online: true}
	if place := testMailPlace(t, mail); !place.Ok || place.Mode != SidecarMailPlacePaired || place.ReceiverId == nil || place.ReceiverId.id != receiverId ||
		place.ReceiverClientId == nil || place.ReceiverClientId.id != clientId || !place.ReceiverOnline {
		t.Fatalf("the daemon's paired place answered %+v", place)
	}
	answerPlace = &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver, Receiver: &sidecar.MailPlaceReceiver{SidecarId: receiverId}}
	if place := testMailPlace(t, mail); !place.Ok || place.Mode != SidecarMailPlaceElsewhere || place.ReceiverId == nil {
		t.Fatalf("the daemon's elsewhere answered %+v", place)
	}
	answerPlace = &sidecar.MailPlace{Kind: sidecar.MailPlaceLocal, Online: true}
	if place := testMailPlace(t, mail); !place.Ok || place.Mode != SidecarMailPlaceOff {
		t.Fatalf("the daemon's own store with mail off answered %+v", place)
	}
	enabled = true
	if place := testMailPlace(t, mail); !place.Ok || place.Mode != SidecarMailPlaceStore {
		t.Fatalf("the daemon's own store answered %+v", place)
	}
}

// A device just admitted waits for the mail's keys. Its app says the mail is not there yet, never that it refused.
func TestSidecarMailKeyNotHereYetIsUnavailable(t *testing.T) {
	waiting := fmt.Errorf("%w: no generation of the repo is held", sidecar.ErrGkmUnavailable)
	for _, err := range []error{waiting, fmt.Errorf("a category: %w", waiting), &sidecarControlError{Code: sidecarControlCodeFailed, Message: waiting.Error()}} {
		if code := sidecarMailCodeOf(err); code != sidecarMailCodeUnavailable {
			t.Errorf("%v reads %q", err, code)
		}
	}
	backend := &testMailBackend{}
	backend.createErr = waiting
	mail := newTestSidecarMail(t, backend)
	burner := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("shop.example", burner)
	if result, err := burner.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
		t.Errorf("a category made before the keys came answered %+v, %v", result, err)
	}
}

// MAIL_ON_RECEIVER and EVS_HOLDER_OFFLINE from the core's errors, wrapped or not, and from a daemon's refusal, whose
// text the daemon writes from the same errors; a call's result carries them as its code.
func TestSidecarMailPlaceCodes(t *testing.T) {
	onReceiver := &sidecar.MailOnReceiverError{Receiver: &sidecar.MailPlaceReceiver{SidecarId: sidecar.NewId()}}
	offline := &sidecar.EvsHolderOfflineError{HolderId: sidecar.NewId(), Err: errors.New("the dial failed")}
	for _, each := range []struct {
		err  error
		code string
	}{
		{err: onReceiver, code: sidecarMailCodeOnReceiver},
		{err: fmt.Errorf("a burner: %w", onReceiver), code: sidecarMailCodeOnReceiver},
		{err: fmt.Errorf("%w: %w", sidecar.ErrMailOnReceiver, sidecar.ErrMailRemoteRefused), code: sidecarMailCodeOnReceiver},
		{err: offline, code: sidecarMailCodeHolderOffline},
		{err: fmt.Errorf("a vault entry: %w", offline), code: sidecarMailCodeHolderOffline},
		{err: &sidecarControlError{Code: sidecarControlCodeFailed, Message: onReceiver.Error()}, code: sidecarMailCodeOnReceiver},
		{err: &sidecarControlError{Code: sidecarControlCodeFailed, Message: offline.Error()}, code: sidecarMailCodeHolderOffline},
		{err: &sidecarControlError{Code: sidecarControlCodeFailed, Message: sidecar.ErrMailVaultNotConsented.Error()}, code: sidecarMailCodeNotConsented},
	} {
		if code := sidecarMailCodeOf(each.err); code != each.code {
			t.Errorf("%v reads %q, not %q", each.err, code, each.code)
		}
	}
	if sidecarMailCodeOnReceiver != "MAIL_ON_RECEIVER" || sidecarMailCodeHolderOffline != "EVS_HOLDER_OFFLINE" {
		t.Errorf("the codes are %q and %q", sidecarMailCodeOnReceiver, sidecarMailCodeHolderOffline)
	}

	backend := &testMailBackend{}
	backend.createErr = onReceiver
	backend.vaultErr = offline
	mail := newTestSidecarMail(t, backend)
	burner := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("shop.example", burner)
	if result, err := burner.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeOnReceiver {
		t.Errorf("CreateBurner on an unpaired device answered %+v, %v", result, err)
	}
	entries := newTestEvsCallback[*SidecarVaultEntries]()
	mail.GetVaultEntries(entries)
	if result, err := entries.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeHolderOffline {
		t.Errorf("GetVaultEntries with the receiver away answered %+v, %v", result, err)
	}
}

// The book on an unpaired device: the place, "Mail is on <receiver>" and the offers, a store indexer's only where the core
// says that this device may, in place of every list, none of which it reads; with the receiver unlisted, "another of your devices, offline". On a paired device the place says
// where the mail is read from, and every list is read as before, a part the receiver's absence leaves unread naming
// EVS_HOLDER_OFFLINE.
func TestSidecarMailPlaceBookSaysMailIsOnTheReceiver(t *testing.T) {
	receiverId := sidecar.NewId()
	scripted := newTestMailBookBackend()
	backend := &testMailPlaceBackend{
		testMailBackend: scripted,
		place:           &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver, Receiver: &sidecar.MailPlaceReceiver{SidecarId: receiverId, Name: "sam-laptop"}},
	}
	book := newTestSidecarMail(t, backend).Book()
	state, encoded := testMailBookState(t, book)
	if state.Place == nil || strings.Join(state.Place.Offers, ",") != sidecarMailBookOfferPair {
		t.Fatalf("a device that may make no other one the storage offers %s", encoded)
	}
	backend.set(func() { backend.store = true })
	state, encoded = testMailBookState(t, book)
	if state.Place == nil || state.Place.Mode != SidecarMailPlaceElsewhere || state.Place.Copy != "Mail is on sam-laptop" ||
		strings.Join(state.Place.Offers, ",") != sidecarMailBookOfferPair+","+sidecarMailBookOfferStoreIndexer ||
		state.Place.ReceiverId == nil || state.Place.ReceiverId.id != receiverId {
		t.Fatalf("the unpaired book's place %s", encoded)
	}
	if len(state.Addresses) != 0 || len(state.Groups) != 0 || len(state.Categories) != 0 || len(state.Entries) != 0 ||
		len(state.People) != 0 || len(state.Unavailable) != 0 {
		t.Fatalf("the unpaired book read its lists: %s", encoded)
	}

	backend.set(func() { backend.place = &sidecar.MailPlace{Kind: sidecar.MailPlaceOnReceiver} })
	if state, encoded := testMailBookState(t, book); state.Place == nil || state.Place.Copy != "Mail is on another of your devices, offline" ||
		state.Place.ReceiverId != nil || len(state.Place.Offers) != 2 {
		t.Fatalf("the book with no receiver listed %s", encoded)
	}

	backend.set(func() {
		backend.place = &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: &sidecar.MailPlaceReceiver{SidecarId: receiverId}, Online: false,
			OfflineSince: time.UnixMilli(1_765_000_000_000)}
		backend.vaultErr = &sidecar.EvsHolderOfflineError{HolderId: receiverId}
	})
	state, encoded = testMailBookState(t, book)
	if state.Place == nil || state.Place.Mode != SidecarMailPlacePaired || state.Place.Copy != "another of your devices is offline" ||
		len(state.Place.Offers) != 0 || state.Place.OfflineSinceMillis != 1_765_000_000_000 {
		t.Fatalf("the paired book's place %s", encoded)
	}
	if len(state.Categories) == 0 || len(state.People) == 0 {
		t.Fatalf("the paired book did not read its lists: %s", encoded)
	}
	vaultUnavailable := false
	for _, part := range state.Unavailable {
		if part.Part == "vault" && part.Code == sidecarMailCodeHolderOffline {
			vaultUnavailable = true
		}
	}
	if !vaultUnavailable {
		t.Fatalf("the paired book's unread vault %s", encoded)
	}

	backend.set(func() {
		backend.place = &sidecar.MailPlace{Kind: sidecar.MailPlaceLocal, Online: true}
		backend.enabled = true
		backend.vaultErr = nil
	})
	if state, encoded := testMailBookState(t, book); state.Place == nil || state.Place.Mode != SidecarMailPlaceStore || state.Place.Copy != "" {
		t.Fatalf("the book on its own store %s", encoded)
	}

	if state, encoded := testMailBookState(t, newTestSidecarMail(t, newTestMailBookBackend()).Book()); state.Place != nil {
		t.Fatalf("a backend that cannot tell the place named one: %s", encoded)
	}
}

// The method the remote backend reads the place by is ur mail place's, and the reply it reads is the core's
// MailPlace, whose json names cli writes alike.
func TestSidecarMailPlaceControlWireMatchesUr(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_mail_place.go"))
	if !strings.Contains(declarations["urMethodMailPlace"], `"`+sidecarControlMethodMailPlace+`"`) {
		t.Errorf("ur mail place's method is not %q: %s", sidecarControlMethodMailPlace, declarations["urMethodMailPlace"])
	}
	encoded, err := json.Marshal(&sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: &sidecar.MailPlaceReceiver{SidecarId: sidecar.NewId()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"kind":"remote"`, `"receiver":{"sidecar_id":`, `"online":false`} {
		if !strings.Contains(string(encoded), field) {
			t.Errorf("the core's place json %s lacks %s", encoded, field)
		}
	}
}

// Over ur daemon: who sends mail outside the network and what waits, read unconfirmed, and mail turned off on the
// computer though the network has it. An older ur, which has neither read, is one that does not know: no error, and no
// word that nothing sends.
func TestSidecarMailWaitingOverTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	sendId := sidecar.NewId()
	older := atomic.Bool{}
	older.Store(true)
	here := atomic.Bool{}
	turnedOff := atomic.Bool{}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecarControlMethodMailStatus {
			if turnedOff.Load() {
				return map[string]any{"enabled": false, "network_known": true, "turned_off_time_ms": 5}, nil, true
			}
			return map[string]any{"enabled": true, "off_here": true, "not_receiver": true, "problem": "mail is off", "receive_end_time_ms": 7}, nil, true
		}
		if older.Load() {
			return nil, nil, false
		}
		if request.UrConfirmed {
			return nil, &sidecar.DaemonRpcError{Code: -32602, Message: "a plain read is sent unconfirmed"}, true
		}
		switch request.Method {
		case sidecarControlMethodMailOutsideSender:
			sender := sidecar.MailOutsideSenderNone
			if here.Load() {
				sender = sidecar.MailOutsideSenderHere
			}
			return &sidecar.DaemonMailOutsideSenderReply{Sender: string(sender)}, nil, true
		case sidecarControlMethodMailWaitingSends:
			return &sidecar.DaemonMailWaitingSendsReply{Sends: []*sidecar.DaemonMailWaitingSend{{
				SendId: sendId, From: "me@net.example", Recipients: []string{"a@plain.example"}, Subject: "s", CreateTimeMillis: 1234,
			}}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	backend, ok := remote.GetMail().backend.(*sidecarMailRemoteBackend)
	if !ok {
		t.Fatalf("the backend is %T", remote.GetMail().backend)
	}

	if sender, err := backend.outsideSender(t.Context()); sender != sidecar.MailOutsideSenderUnknown || err != nil {
		t.Errorf("an older ur says %q sends: %v", sender, err)
	}
	if sends, err := backend.waitingSends(t.Context()); len(sends) != 0 || err != nil {
		t.Errorf("an older ur has %d waiting: %v", len(sends), err)
	}
	older.Store(false)
	if sender, err := backend.outsideSender(t.Context()); sender != sidecar.MailOutsideSenderNone || err != nil {
		t.Errorf("ur says %q sends: %v", sender, err)
	}
	// ur sends here with the app closed too, so the app asks nobody to keep it open
	here.Store(true)
	if sender, err := backend.outsideSender(t.Context()); sender != sidecar.MailOutsideSenderComputer || err != nil {
		t.Errorf("an ur that sends itself is %q: %v", sender, err)
	}
	// what an app draws: while mail is off for the whole network no device sends, whichever could
	for _, off := range []bool{false, true} {
		turnedOff.Store(off)
		want := sidecarMailSenderComputer
		if off {
			want = sidecarMailSenderUnknown
		}
		if sender, err := sidecarMailSenderOf(t.Context(), remote.GetMail().backend, backend); sender != want || err != nil {
			t.Errorf("with mail turned off %t an app says %q sends: %v", off, sender, err)
		}
	}
	turnedOff.Store(false)
	sends, err := backend.waitingSends(t.Context())
	if err != nil || len(sends) != 1 || sends[0].SendId != sendId || sends[0].From != "me@net.example" || sends[0].Subject != "s" ||
		len(sends[0].Recipients) != 1 || sends[0].Recipients[0] != "a@plain.example" || sends[0].CreateTime.UnixMilli() != 1234 {
		t.Errorf("what waits is %+v: %v", sends, err)
	}

	status, err := backend.status(t.Context())
	if err != nil || !status.Enabled || !status.OffHere || !status.NotReceiver || status.ReceiveEndTimeMillis != 7 {
		t.Errorf("off on the computer reads %+v: %v", status, err)
	}
}
