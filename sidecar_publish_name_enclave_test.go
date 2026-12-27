//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// An enclave of the person's gives its ports names over the link to its own agents, found by the enclave's id. One that
// isn't on their list is asked nothing, and one that gives none says so by its own id.
func TestSidecarPublishNameEnclave(t *testing.T) {
	enclaveId, other := sidecar.Id{5}, sidecar.Id{6}
	made := []string{}
	reply := &sidecar.HarnessNamesReply{Answer: []byte(`{"names":[]}`)}
	call := func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
		switch operation {
		case "list":
			return &sidecar.HarnessRemoteReply{List: &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{
				{RemoteHarnessView: sidecar.RemoteHarnessView{Id: SidecarHarnessEnclave + ":build-box", SidecarId: sidecar.Id{7}.String(), Name: "build-box"}},
			}}}, nil
		case "manage":
			made = append(made, "manage "+view.name)
			return &sidecar.HarnessRemoteReply{View: "a-view"}, nil
		case sidecar.HarnessRemoteNames:
			made = append(made, body.(*sidecar.HarnessNamesCall).Method)
			return &sidecar.HarnessRemoteReply{Names: reply}, nil
		}
		return &sidecar.HarnessRemoteReply{}, nil
	}
	caller := &sidecarHarnessCaller{ctx: t.Context(), clock: sidecar.RealClock{}, call: call, open: call,
		enclaves: func(ctx context.Context) ([]*sidecar.EnclaveSummary, error) {
			return []*sidecar.EnclaveSummary{{EnclaveId: enclaveId, Name: "build-box", State: "running", Role: "agents"}}, nil
		}}
	sourceOf := func(id sidecar.Id) *sidecarPublishNameEnclave {
		made = []string{}
		return newSidecarPublishNameEnclave(id.String(), func() (*sidecarHarnessCaller, error) { return caller, nil })
	}
	ask := func(source *sidecarPublishNameEnclave) error {
		return source.ask(t.Context(), sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, &sidecar.TlsNames{})
	}

	source := sourceOf(enclaveId)
	following := source.follow()
	if err := ask(source); err != nil || !slices.Equal(made, []string{"manage enclave:build-box", sidecar.TlsMethodNames}) {
		t.Fatalf("%v, made %q", err, made)
	}
	// the page follows it, so the next call opens no second link
	if err := ask(source); err != nil || len(made) != 3 {
		t.Fatalf("%v, made %q", err, made)
	}
	if name := source.deviceName(t.Context()); name != "build-box" {
		t.Errorf("the name %q", name)
	}
	following.Close()

	unavailable := func(source *sidecarPublishNameEnclave) string {
		var readError *sidecarReadError
		if err := ask(source); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
			t.Fatalf("%v", err)
		}
		return readError.id
	}
	if id := unavailable(sourceOf(other)); id != SidecarPublishNameUnavailableEnclave || len(made) != 0 {
		t.Errorf("one that isn't theirs: %s, made %q", id, made)
	}
	reply = &sidecar.HarnessNamesReply{Refusal: sidecar.HarnessNamesRefusalNone}
	if id := unavailable(sourceOf(enclaveId)); id != SidecarPublishNameUnavailableEnclave {
		t.Errorf("one that gives none: %s", id)
	}
}
