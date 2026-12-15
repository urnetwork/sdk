//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's disclosure wire against ur daemon's own (the root's disclosure_daemon.go, which builds on
// desktop legs alone, as this file does): the method names are the daemon's, the acts, the network's acknowledgment and
// its removal among them, are its Confirm methods and the list is not, every params the sdk sends decodes whole into the
// daemon's, which it reads strictly, and the daemon's act reply decodes into the sdk's.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's, each params decodes into the daemon's with no field left over, and each reply the
// daemon writes reads whole here.
func TestDisclosureControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodDisclosureList:          sidecar.DaemonMethodComputeDisclosureList,
		sidecarControlMethodDisclosureAck:           sidecar.DaemonMethodComputeDisclosureAck,
		sidecarControlMethodDisclosureOpen:          sidecar.DaemonMethodComputeDisclosureOpen,
		sidecarControlMethodDisclosureAckNetwork:    sidecar.DaemonMethodComputeDisclosureAckNetwork,
		sidecarControlMethodDisclosureRemoveNetwork: sidecar.DaemonMethodComputeDisclosureRemoveNetwork,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	confirms := map[string]bool{}
	for _, method := range sidecar.DaemonComputeDisclosureMethods(nil) {
		confirms[method.Name] = method.Confirm
	}
	if confirms[sidecarControlMethodDisclosureList] || !confirms[sidecarControlMethodDisclosureAck] || !confirms[sidecarControlMethodDisclosureOpen] ||
		!confirms[sidecarControlMethodDisclosureAckNetwork] || !confirms[sidecarControlMethodDisclosureRemoveNetwork] {
		t.Errorf("the daemon's Confirm methods are %v", confirms)
	}
	strict := func(data []byte, into any) error {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		return decoder.Decode(into)
	}
	listParams, _ := json.Marshal(&sidecarControlDisclosureListParams{Network: "acme", Locale: "de-AT"})
	if err := strict(listParams, &sidecar.DaemonComputeDisclosureListParams{}); err != nil {
		t.Errorf("the list's params: %v", err)
	}
	actParams, _ := json.Marshal(&sidecarControlDisclosureActParams{Network: "acme", Id: "inference:engy", Version: 2})
	daemonParams := &sidecar.DaemonComputeDisclosureActParams{}
	if err := strict(actParams, daemonParams); err != nil || daemonParams.Id != "inference:engy" || daemonParams.Version != 2 || daemonParams.Network != "acme" {
		t.Errorf("the act's params: %+v, %v", daemonParams, err)
	}
	networkParams, _ := json.Marshal(&sidecarControlDisclosureNetworkActParams{Network: "acme", Id: "inference:engy", Version: 2, Locale: "de", Revision: 3})
	daemonNetworkParams := &sidecar.DaemonComputeDisclosureNetworkActParams{}
	if err := strict(networkParams, daemonNetworkParams); err != nil || daemonNetworkParams.Locale != "de" || daemonNetworkParams.Revision != 3 ||
		daemonNetworkParams.Version != 2 || daemonNetworkParams.Id != "inference:engy" || daemonNetworkParams.Network != "acme" {
		t.Errorf("the network act's params: %+v, %v", daemonNetworkParams, err)
	}
	removeParams, _ := json.Marshal(&sidecarControlDisclosureRemoveParams{Network: "acme", Id: "inference:engy"})
	daemonRemoveParams := &sidecar.DaemonComputeDisclosureRemoveParams{}
	if err := strict(removeParams, daemonRemoveParams); err != nil || daemonRemoveParams.Id != "inference:engy" || daemonRemoveParams.Network != "acme" {
		t.Errorf("the removal's params: %+v, %v", daemonRemoveParams, err)
	}
	for _, reply := range []*sidecar.DaemonComputeDisclosureActReply{
		{Id: "inference:engy", Version: 2},
		{Id: "inference:engy", Refusal: sidecar.ComputeDisclosureCodeChanged},
	} {
		data, _ := json.Marshal(reply)
		own := &sidecarControlDisclosureActReply{}
		if err := strict(data, own); err != nil || own.Id != reply.Id || own.Version != reply.Version || own.Refusal != reply.Refusal {
			t.Errorf("the reply %s: %+v, %v", data, own, err)
		}
	}
}

func TestDisclosureShownControlWireMatchesTheDaemon(t *testing.T) {
	underHarness := false
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.DaemonComputeDisclosureMethods(&sidecar.DaemonComputeDisclosureBackends{
		UnderHarness: func(context.Context, *sidecar.DaemonCall) bool { return underHarness },
	}) {
		methods[method.Name] = method
	}
	params, err := json.Marshal(&sidecarControlDisclosureNetworkActParams{
		Network: "acme", Id: "inference:engy", Version: 2, Locale: "de", Revision: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded sidecar.DaemonComputeDisclosureShownParams
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil || decoded.Network != "acme" || decoded.Id != "inference:engy" ||
		decoded.Version != 2 || decoded.Locale != "de" || decoded.Revision == nil || *decoded.Revision != 0 {
		t.Fatalf("shown act parameters: %+v, %v", decoded, err)
	}
	for own, daemon := range map[string]string{
		sidecarControlMethodDisclosureAckShown:  sidecar.DaemonMethodComputeDisclosureAckShown,
		sidecarControlMethodDisclosureOpenShown: sidecar.DaemonMethodComputeDisclosureOpenShown,
	} {
		method := methods[own]
		if own != daemon || method == nil || !method.Confirm || !method.Network {
			t.Fatalf("shown act %s must be a Confirm method on the network", own)
		}
		call := &sidecar.DaemonCall{Sidecar: &sidecar.Sidecar{}, Params: params}
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrDisclosureAckRefused) {
			t.Errorf("%s accepted an unconfirmed call: %v", own, err)
		}
		call.Confirmed = true
		underHarness = true
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrDisclosureAckRefused) {
			t.Errorf("%s accepted a harness call: %v", own, err)
		}
		underHarness = false
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrComputeComponentUnavailable) {
			t.Errorf("%s did not reach the closed core: %v", own, err)
		}
		for _, missing := range []string{
			`{"id":"inference:unverified-wire-marker","version":2,"locale":"fr-XZ"}`,
			`{"id":"inference:unverified-wire-marker","version":2,"locale":"fr-XZ","revision":null}`,
		} {
			call.Params = json.RawMessage(missing)
			answer, err := method.Handler(t.Context(), call)
			if err != nil {
				t.Errorf("%s accepted a missing revision: %+v, %v", own, answer, err)
				continue
			}
			data, err := json.Marshal(answer)
			var reply sidecarControlDisclosureActReply
			if err != nil || string(data) != `{"refusal":"disclosure_changed"}` {
				t.Fatalf("%s returned unsafe refusal %s, %v", own, data, err)
			}
			if err := json.Unmarshal(data, &reply); err != nil || !errors.Is(sidecarDisclosureRefusal(&reply), sidecar.ErrDisclosureChanged) {
				t.Errorf("%s returned an unreadable refusal: %+v, %v", own, reply, err)
			}
		}
	}
}
