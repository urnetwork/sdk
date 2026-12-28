//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

// The mail store's setup through both backends over one scripted network: a desktop app on `ur daemon` gets what an app
// with its own core gets, by the same ids (owner decision 1101).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The network as the setup finds it, in this process.
type testMailStoreNetwork struct {
	*testStorageBackend
	owner    bool
	receiver *sidecar.MailStoreCandidate
	err      error
	writes   []sidecar.Id
}

func (self *testMailStoreNetwork) mailStoreOwner(ctx context.Context) (bool, error) {
	return self.owner, nil
}

func (self *testMailStoreNetwork) mailStoreReceiver(ctx context.Context) (*sidecar.MailStoreCandidate, error) {
	return self.receiver, sidecarStorageLocalErr(self.err)
}

func (self *testMailStoreNetwork) designateMailStoreReceiver(ctx context.Context, expected sidecar.Id, signer SidecarPresenceSigner) error {
	if err := self.refusal(expected); err != nil {
		return sidecarStorageLocalErr(err)
	}
	if _, err := sidecarSignWithPresence(signer, testMailStoreStatement(expected)); err != nil {
		return err
	}
	self.writes = append(self.writes, expected)
	return nil
}

// Why the network refuses the designation of expected, nil where it takes it.
func (self *testMailStoreNetwork) refusal(expected sidecar.Id) error {
	if self.err != nil {
		return self.err
	}
	if !self.owner || self.receiver == nil || expected != self.receiver.SidecarId {
		return sidecar.ErrMailRemoteRefused
	}
	return nil
}

func testMailStoreStatement(expected sidecar.Id) []byte {
	return append([]byte("a synthetic designation of "), expected.Bytes()...)
}

// The same network behind a daemon, which answers in the root's own types. The app's key must have signed the bytes
// of the first call.
func (self *testMailStoreNetwork) daemon(t *testing.T, signer *testPresenceSigner) *testCloudDaemon {
	type act struct {
		expected sidecar.Id
		refusal  *sidecar.DaemonStorageRefusal
	}
	idActs := map[string]*act{}
	refused := func(err error) *sidecar.DaemonStorageRefusal {
		if refusal := sidecar.StorageActRefusal(err); refusal != nil {
			return &sidecar.DaemonStorageRefusal{Code: refusal.Code, Message: refusal.Message}
		}
		return nil
	}
	return newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		if confirmed != (method == sidecar.DaemonMethodMailStoreDesignateBegin || method == sidecar.DaemonMethodMailStoreDesignateFinish) {
			t.Errorf("%s went with confirmed %t", method, confirmed)
		}
		switch method {
		case sidecar.DaemonMethodMailStoreAllowed:
			return &sidecar.DaemonMailStoreAllowedReply{Allowed: self.owner}, nil
		case sidecar.DaemonMethodMailStoreReceiver:
			if refusal := refused(self.err); refusal != nil {
				return &sidecar.DaemonMailStoreReceiverReply{Refusal: refusal}, nil
			}
			return &sidecar.DaemonMailStoreReceiverReply{Receiver: self.receiver}, self.err
		case sidecar.DaemonMethodMailStoreDesignateBegin:
			begin := &sidecar.DaemonMailStoreDesignateParams{}
			if err := json.Unmarshal(params, begin); err != nil {
				return nil, err
			}
			actId, err := sidecar.NewId(), self.refusal(begin.SidecarId)
			if refusal := refused(err); refusal != nil {
				// a refusal of the act itself is what the second call answers, with nothing to sign
				idActs[actId.String()] = &act{refusal: refusal}
				return &sidecar.DaemonPresenceBeginReply{ActId: &actId}, nil
			}
			if err != nil {
				return nil, err
			}
			idActs[actId.String()] = &act{expected: begin.SidecarId}
			return &sidecar.DaemonPresenceBeginReply{ActId: &actId, Countersigned: testMailStoreStatement(begin.SidecarId)}, nil
		case sidecar.DaemonMethodMailStoreDesignateFinish:
			finish := &sidecar.DaemonPresenceFinishParams{}
			if err := json.Unmarshal(params, finish); err != nil {
				return nil, err
			}
			begun := idActs[finish.ActId.String()]
			delete(idActs, finish.ActId.String())
			if begun != nil && begun.refusal != nil {
				return &sidecar.DaemonStorageReply{Refusal: begun.refusal}, nil
			}
			if begun == nil || !signer.verifies(finish.Evidence, testMailStoreStatement(begun.expected)) {
				return &sidecar.DaemonStorageReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalRefused}}, nil
			}
			self.writes = append(self.writes, begun.expected)
			return &sidecar.DaemonStorageReply{Storage: &sidecar.DaemonStorageState{}}, nil
		}
		return nil, &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
}

// What one call answered: its result, or the error's text.
func testMailStoreAnswer(t *testing.T, ask func(callback SidecarResultCallback)) (*SidecarResult, error) {
	t.Helper()
	callback := newTestEvsCallback[*SidecarResult]()
	ask(callback)
	return callback.await(t)
}

func TestSidecarMailStoreSetupAlikeOnBothBackends(t *testing.T) {
	receiver := &sidecar.MailStoreCandidate{SidecarId: sidecar.NewId(), Name: "receiver", FreeBytes: 4096}
	for name, network := range map[string]struct {
		owner bool
		err   error
		// the receiver the person was shown
		shown sidecar.Id
	}{
		"an Owner":                {owner: true, shown: receiver.SidecarId},
		"another role":            {shown: receiver.SidecarId},
		"a replaced receiver":     {owner: true, shown: sidecar.NewId()},
		"a receiver that is away": {owner: true, err: sidecar.ErrEvsHolderOffline, shown: receiver.SidecarId},
		"one that refuses":        {owner: true, err: sidecar.ErrMailRemoteRefused, shown: receiver.SidecarId},
		"another plan": {
			owner: true, err: &sidecar.StorageRefusalError{Code: sidecar.StorageRefusalRefused, Message: "synthetic"}, shown: receiver.SidecarId,
		},
	} {
		signer := newTestPresenceSigner(t)
		local := &testMailStoreNetwork{testStorageBackend: newTestStorageBackend(), owner: network.owner, receiver: receiver, err: network.err}
		behind := &testMailStoreNetwork{owner: network.owner, receiver: receiver, err: network.err}
		inProcess := newTestStorage(t, local, nil)
		remote := newTestStorage(t, &sidecarStorageRemoteBackend{remote: behind.daemon(t, signer)}, nil)
		inProcess.signer, remote.signer = signer, signer
		for call, ask := range map[string]func(storage *SidecarStorage, callback SidecarResultCallback){
			"allowed":  func(storage *SidecarStorage, callback SidecarResultCallback) { storage.CanSetUpMailStore(callback) },
			"receiver": func(storage *SidecarStorage, callback SidecarResultCallback) { storage.GetMailStoreReceiver(callback) },
			"choice": func(storage *SidecarStorage, callback SidecarResultCallback) {
				storage.SetMailStoreReceiver(newId([16]byte(network.shown)), callback)
			},
		} {
			want, wantErr := testMailStoreAnswer(t, func(callback SidecarResultCallback) { ask(inProcess, callback) })
			got, gotErr := testMailStoreAnswer(t, func(callback SidecarResultCallback) { ask(remote, callback) })
			if (want == nil) != (got == nil) || want != nil && (got.Ok != want.Ok || got.Code != want.Code || got.Value != want.Value) ||
				sidecarMailCodeOf(gotErr) != sidecarMailCodeOf(wantErr) || errors.Is(gotErr, network.err) != errors.Is(wantErr, network.err) {
				t.Errorf("%s, %s: %+v %v through the daemon, %+v %v in process", name, call, got, gotErr, want, wantErr)
			}
		}
		written := network.owner && network.err == nil && network.shown == receiver.SidecarId
		for side, writes := range map[string][]sidecar.Id{"in process": local.writes, "through the daemon": behind.writes} {
			if (len(writes) == 1 && writes[0] == receiver.SidecarId) != written || !written && len(writes) != 0 {
				t.Errorf("%s, %s: designated %v", name, side, writes)
			}
		}
		for _, message := range signer.asked() {
			if !bytes.Equal(message, testMailStoreStatement(receiver.SidecarId)) {
				t.Errorf("%s: the app's key was asked to sign %q", name, message)
			}
		}
	}
}

// The app's key refuses, or the daemon is older than the setup: nothing is designated, and the screen gets an id.
func TestSidecarMailStoreSetupRefusedThroughTheDaemon(t *testing.T) {
	receiver := &sidecar.MailStoreCandidate{SidecarId: sidecar.NewId(), FreeBytes: 4096}
	signer := newTestPresenceSigner(t)
	signer.setMode(testPresenceRefuse)
	network := &testMailStoreNetwork{owner: true, receiver: receiver}
	storage := newTestStorage(t, &sidecarStorageRemoteBackend{remote: network.daemon(t, signer)}, nil)
	choose := func(callback SidecarResultCallback) {
		storage.SetMailStoreReceiver(newId([16]byte(receiver.SidecarId)), callback)
	}
	for name, held := range map[string]SidecarPresenceSigner{"a refused check": signer, "no key": nil} {
		storage.signer = held
		if answer, err := testMailStoreAnswer(t, choose); err != nil || answer.Ok || answer.Code != sidecarStorageRefused || len(network.writes) != 0 {
			t.Errorf("%s: %+v, %v, designated %v", name, answer, err, network.writes)
		}
	}
	older := newTestCloudDaemon(func(string, json.RawMessage, bool) (any, error) {
		return nil, &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
	storage = newTestStorage(t, &sidecarStorageRemoteBackend{remote: older}, nil)
	for name, ask := range map[string]func(callback SidecarResultCallback){
		"allowed": storage.CanSetUpMailStore, "receiver": storage.GetMailStoreReceiver, "choice": choose,
	} {
		if answer, err := testMailStoreAnswer(t, ask); err != nil || answer.Ok || answer.Code != SidecarErrorUnsupported {
			t.Errorf("an older daemon, %s: %+v, %v", name, answer, err)
		}
	}
}
