//go:build !ios_extension && !js

// The reviewed destination is never an ordinary input or a default.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Old flat maps stay local even when their own keys coincide with the
// two option names. The operator's implicit empty map stays valid too.
func TestProgramsRunTargetInputs(t *testing.T) {
	for _, raw := range []string{"", "{}"} {
		inputs, target, err := sidecarProgramRunInputs(raw)
		if err != nil || target != "" || len(inputs) != 0 {
			t.Fatal("empty request", err)
		}
	}
	inputs, target, err := sidecarProgramRunInputs(`{"enclave":"my-input","inputs":"a value"}`)
	if err != nil || target != "" || len(inputs) != 2 || inputs["enclave"] != "my-input" || inputs["inputs"] != "a value" {
		t.Fatal("ordinary input changed")
	}
	raw := `{"inputs":{"enclave":"local text","file":"one\ntwo"},"enclave":"build-box"}`
	inputs, target, err = sidecarProgramRunInputs(raw)
	if err != nil || target != "build-box" || len(inputs) != 2 || inputs["enclave"] != "local text" || inputs["file"] != "one\ntwo" {
		t.Fatal("wrong target or inputs", err)
	}
	var prior map[string]string
	if sidecarComputeDecode(raw, &prior) == nil {
		t.Fatal("older reader treated the envelope as local")
	}
}

// A refused or incomplete reply ends one confirmed dispatch. The
// wrapper cannot start again, change backends, or answer another run.
func TestProgramsRunInEnclave(t *testing.T) {
	id := sidecar.NewId()
	schedule := sidecar.NewId()
	request := `{"enclave":"build-box","inputs":{"goal":"review"}}`
	for _, reply := range []*sidecar.ProgramRunResult{
		{Program: id, Agent: sidecar.NewId(), Run: sidecar.NewId(), Model: "example", Name: "entry"},
		// an installed template's run names its schedule: its checks come before any agent
		{Program: id, Run: sidecar.NewId(), Schedule: &schedule, Enclave: "build-box"},
		{Program: id, Run: sidecar.NewId()},
		{Program: sidecar.NewId(), Agent: sidecar.NewId(), Run: sidecar.NewId()},
		{Program: id}, nil,
	} {
		replies := map[string]any{}
		if reply != nil {
			replies[sidecarControlMethodProgramRun] = reply
		}
		daemon := newTestComputeDaemon(replies)
		programs := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
		result, err := programs.Run(id.String(), request)
		calls := daemon.taken()
		if len(calls) != 1 || calls[0].method != sidecarControlMethodProgramRun || !calls[0].confirmed {
			t.Fatal("not one confirmed run")
		}
		var params sidecarControlProgramRunParams
		if json.Unmarshal(calls[0].params, &params) != nil || params.Program != id.String() || params.Network != "the paired network" ||
			params.Enclave != "build-box" || len(params.Inputs) != 1 || params.Inputs["goal"] != "review" {
			t.Fatal("changed request")
		}
		if reply == nil || reply.Program != id || reply.Run == (sidecar.Id{}) || reply.Agent == (sidecar.Id{}) && reply.Schedule == nil {
			if err == nil || result != "" {
				t.Fatal("accepted missing or substituted answer")
			}
		} else {
			var got sidecar.ProgramRunResult
			if err != nil || json.Unmarshal([]byte(result), &got) != nil || !reflect.DeepEqual(&got, reply) {
				t.Fatal("confirmed answer", err)
			}
		}
	}
}

// Do not turn a malformed destination or mixed request into a local
// start. No backend ever receives these requests.
func TestProgramsRunTargetRefusesAmbiguous(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	id := sidecar.NewId().String()
	for _, body := range []string{
		"null", "[]", "{", "{} {}", `{"inputs":{}}`, `{"enclave":"x","inputs":null}`,
		`{"enclave":null,"inputs":{}}`, `{"enclave":"","inputs":{}}`, `{"enclave":"../x","inputs":{}}`,
		`{"enclave":"bad\nname","inputs":{}}`, `{"enclave":" x","inputs":{}}`,
		`{"enclave":"x","inputs":{},"goal":"mixed"}`, `{"enclave":"x","inputs":{"goal":false}}`,
		`{"enclave":"x","inputs":{"goal":null}}`, `{"enclave":"x","inputs":{"goal":{}}}`,
		`{"enclave":"x","inputs":{"goal":"a","g\u006fal":"b"}}`,
		`{"enclave":"x","enclave":"y","inputs":{}}`, `{"enclave":"x","Inputs":{}}`,
		`{"enclave":"x","inputs":{},"deadline":"override"}`, `{"enclave":"x","inputs":{}}[]`,
		`{"enclave":"x","inputs":{},"confirmed":true}`, `{"goal":null}`,
	} {
		if result, err := programs.Run(id, body); !errors.Is(err, errSidecarProgramsRequest) || result != "" {
			t.Fatalf("invalid request accepted %q", body)
		}
	}
	if len(daemon.taken()) != 0 {
		t.Fatal("sent invalid request")
	}
}
