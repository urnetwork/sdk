//go:build !ios_extension && !js && !ios && !android && !sidecar_http

package sdk

// The approval key's page over ur's daemon (sidecar_presence_key_remote.go): where the key stands by what the daemon
// lists, that only the person's press changes one, and what each end of a change reads as.

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Where the key stands, by the list alone.
func TestSidecarPresenceKeyRemoteStanding(t *testing.T) {
	ownId, otherId := NewId(), NewId()
	key := func(id string, sidecarId *Id, held bool) *sidecarControlPresenceKey {
		return &sidecarControlPresenceKey{KeyId: id, RegisteringSidecarId: sidecarId, NotAfterMillis: 7, Held: held}
	}
	own, lost, others := key("aa", ownId, true), key("bb", ownId, false), key("cc", otherId, false)
	for name, each := range map[string]struct {
		reply  *sidecarControlPresenceKeysReply
		want   string
		key    string
		others int
	}{
		"none yet":                {reply: &sidecarControlPresenceKeysReply{Authenticator: true}, want: SidecarPresenceKeyNone},
		"no authenticator":        {reply: &sidecarControlPresenceKeysReply{}, want: SidecarPresenceKeyUnsupported},
		"no PIN set":              {reply: &sidecarControlPresenceKeysReply{Reason: SidecarPresenceKeyNoPasscode}, want: SidecarPresenceKeyNoPasscode},
		"one that signs":          {reply: &sidecarControlPresenceKeysReply{Keys: []*sidecarControlPresenceKey{own}}, want: SidecarPresenceKeyOk, key: "aa"},
		"one that is gone":        {reply: &sidecarControlPresenceKeysReply{Authenticator: true, Keys: []*sidecarControlPresenceKey{lost}}, want: SidecarPresenceKeyLost},
		"a lost one and a new":    {reply: &sidecarControlPresenceKeysReply{Keys: []*sidecarControlPresenceKey{lost, own}}, want: SidecarPresenceKeyOk, key: "aa"},
		"a new one and a lost":    {reply: &sidecarControlPresenceKeysReply{Keys: []*sidecarControlPresenceKey{own, lost}}, want: SidecarPresenceKeyOk, key: "aa"},
		"one being added":         {reply: &sidecarControlPresenceKeysReply{Authenticator: true, Adding: []string{"aa"}}, want: SidecarPresenceKeyAdding},
		"one being removed":       {reply: &sidecarControlPresenceKeysReply{Keys: []*sidecarControlPresenceKey{own}, Removing: []string{"aa"}}, want: SidecarPresenceKeyRemoving},
		"another device's":        {reply: &sidecarControlPresenceKeysReply{Authenticator: true, Keys: []*sidecarControlPresenceKey{others}}, want: SidecarPresenceKeyNone, others: 1},
		"another's being removed": {reply: &sidecarControlPresenceKeysReply{Authenticator: true, Keys: []*sidecarControlPresenceKey{others}, Removing: []string{"cc"}}, want: SidecarPresenceKeyNone},
		"rows that name nothing":  {reply: &sidecarControlPresenceKeysReply{Authenticator: true, Keys: []*sidecarControlPresenceKey{nil, key("", ownId, true), key("dd", nil, true)}}, want: SidecarPresenceKeyNone},
	} {
		standing := each.reply.standing(ownId, map[sidecar.Id]string{sidecar.Id(otherId.id): "the phone"})
		if standing.stateId != each.want || standing.key != each.key || len(standing.others) != each.others {
			t.Errorf("%s: %+v", name, standing)
		}
		if (standing.expiresAtMillis != 0) != (each.key != "") {
			t.Errorf("%s: it signs until %d", name, standing.expiresAtMillis)
		}
		for _, row := range standing.others {
			if row.Key != "cc" || row.DeviceId != otherId.String() || row.DeviceName != "the phone" || row.ExpiresAtMillis != 7 {
				t.Errorf("%s: the other device's row: %+v", name, row)
			}
		}
	}
	// a daemon that doesn't say which device it is owns no key of the list
	if standing := (&sidecarControlPresenceKeysReply{Keys: []*sidecarControlPresenceKey{own}}).standing(nil, nil); standing.stateId == SidecarPresenceKeyOk || len(standing.others) != 1 {
		t.Errorf("no id of its own: %+v", standing)
	}
}

// Reading asks for nothing; a change goes out confirmed, once, for the key that was pressed, and each end of it reaches
// the page as its own reason.
func TestSidecarPresenceKeyRemoteChanges(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	var reply any = map[string]any{}
	var refusal *sidecar.DaemonRpcError
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodKeysList:
			return map[string]any{"authenticator": true, "keys": []map[string]any{
				{"key_id": "aa", "registering_sidecar_id": daemon.sidecarId, "not_after_millis": 7, "held": true},
			}}, nil, true
		case sidecarControlMethodKeysAddPresence, sidecarControlMethodKeysRemove:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			if refusal != nil {
				return nil, refusal, true
			}
			return reply, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	source := &sidecarPresenceKeyRemoteSource{owner: remote, member: testPresenceKeyMember{}}
	changes := func() (count int) {
		for _, request := range daemon.seen() {
			if request.Method == sidecarControlMethodKeysAddPresence || request.Method == sidecarControlMethodKeysRemove {
				count += 1
			}
		}
		return
	}

	// which device this is comes with the daemon's status
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if standing, err := source.standing(t.Context()); err != nil || standing.stateId != SidecarPresenceKeyOk || standing.key != "aa" {
		t.Fatalf("the key stands at %+v, %v", standing, err)
	}
	for _, request := range daemon.seen() {
		if request.Method == sidecarControlMethodKeysList && request.UrConfirmed {
			t.Error("a read went out as the person's yes")
		}
	}
	if count := changes(); count != 0 {
		t.Fatalf("%d changes that nobody asked for", count)
	}

	if err := source.remove(t.Context(), "aa"); err != nil {
		t.Fatalf("the removal: %v", err)
	}
	seen := daemon.seen()
	params := &sidecarControlPresenceKeyRemoveParams{}
	if last := seen[len(seen)-1]; last.Method != sidecarControlMethodKeysRemove || !last.UrConfirmed || json.Unmarshal(last.Params, params) != nil || params.KeyId != "aa" {
		t.Errorf("the removal went out as %s, %s", last.Method, last.Params)
	}

	message := func(text string) *sidecar.DaemonRpcError {
		return &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: text}
	}
	for name, each := range map[string]struct {
		reply   any
		refusal *sidecar.DaemonRpcError
		pending bool
		// the reason the page shows, "" where it isn't the person's check that ended it
		presenceId string
		isErr      bool
	}{
		"done":                              {reply: map[string]any{}},
		"waiting for the network":           {reply: map[string]any{"pending": true}, pending: true, isErr: true},
		"cancelled":                         {reply: map[string]any{"refused": SidecarPresenceKeyRefused}, presenceId: SidecarPresenceKeyRefused, isErr: true},
		"no PIN set":                        {reply: map[string]any{"refused": SidecarPresenceKeyNoPasscode}, presenceId: SidecarPresenceKeyNoPasscode, isErr: true},
		"an older daemon, waiting":          {refusal: message("keys: " + sidecar.ErrSidecarActPending.Error()), pending: true, isErr: true},
		"an older daemon, no chip":          {refusal: message("keys: " + sidecar.ErrPresenceUnavailable.Error()), presenceId: SidecarPresenceKeyUnsupported, isErr: true},
		"an older daemon, no key to sign":   {refusal: message("keys: " + sidecar.ErrPresenceNoKey.Error()), presenceId: SidecarPresenceKeyLost, isErr: true},
		"an error that is nobody's refusal": {refusal: message("the network refused it"), isErr: true},
	} {
		daemon.stateLock.Lock()
		reply, refusal = each.reply, each.refusal
		daemon.stateLock.Unlock()
		before := changes()
		err := source.add(t.Context())
		if (err != nil) != each.isErr || errors.Is(err, sidecar.ErrSidecarActPending) != each.pending {
			t.Errorf("%s: %v", name, err)
		}
		presenceId := ""
		var failure interface{ presenceId() string }
		if errors.As(err, &failure) {
			presenceId = failure.presenceId()
		}
		if presenceId != each.presenceId || errors.Is(err, errSidecarPresenceRefused) != (each.presenceId != "") {
			t.Errorf("%s: the page would say %q of %v", name, presenceId, err)
		}
		if count := changes() - before; count != 1 {
			t.Errorf("%s: it was asked %d times", name, count)
		}
	}
}

// Nobody's keys are read or changed for a person who signed out.
func TestSidecarPresenceKeyRemoteNeedsThePerson(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	source := &sidecarPresenceKeyRemoteSource{owner: remote, member: testPresenceKeyGone{}}
	if _, err := source.standing(t.Context()); err == nil {
		t.Error("the keys of a person who is gone were read")
	}
	if source.add(t.Context()) == nil || source.remove(t.Context(), "aa") == nil {
		t.Error("a key was changed for a person who is gone")
	}
	for _, method := range daemon.seenMethods() {
		switch method {
		case sidecarControlMethodKeysList, sidecarControlMethodKeysAddPresence, sidecarControlMethodKeysRemove:
			t.Errorf("%s went out", method)
		}
	}
}

// A person who signed out while the page was open.
type testPresenceKeyGone struct{}

func (testPresenceKeyGone) current() bool { return false }
