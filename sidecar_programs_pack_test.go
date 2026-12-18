//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// The remote control channel receives the pairing's network on every call.
// No private repository, policy or device is needed by these controls.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestProgramsPackPersonalCalls(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	var digest sidecar.ProgramSha256
	digest[0] = 7
	const name = "sample"
	reviewed := `{"input":"sample","reviewed":"` + digest.String() + `"`
	writes := map[string]bool{
		sidecar.DaemonMethodPackGet: true, sidecar.DaemonMethodPackUpdate: true,
		sidecar.DaemonMethodPackRemove: true, sidecar.DaemonMethodPackKeep: true,
	}
	expected := []string{
		"import.featured", "import.detect", "import.get", "import.list", "import.changes",
		"import.update", "import.removal", "import.remove", "import.warning", "import.keep",
	}
	var calls int
	daemon.handle = func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error) {
		if calls >= len(expected) || method != expected[calls] || confirmed != writes[method] {
			t.Fatalf("call %d %s confirmed=%t", calls, method, confirmed)
		}
		calls++
		switch method {
		case sidecar.DaemonMethodPackDetect, sidecar.DaemonMethodPackGet, sidecar.DaemonMethodPackList:
			var request sidecar.ProgramPackRequest
			if json.Unmarshal(params, &request) != nil || request.Network != daemon.network() {
				t.Fatalf("pack parameters %s", params)
			}
			if confirmed {
				if request.Reference == nil || request.Reference.Name != name || request.Reference.Fields == nil || request.Input != "" {
					t.Fatalf("missing pinned reference %s", params)
				}
			} else if request.Reference != nil || request.Input != name {
				t.Fatalf("wrong input %s", params)
			}
		default:
			var request sidecar.ProgramPackChange
			if json.Unmarshal(params, &request) != nil || request.Network != daemon.network() ||
				method != sidecar.DaemonMethodPackFeatured && request.Input != name ||
				method == sidecar.DaemonMethodPackFeatured && request.Category != "coding" ||
				confirmed && request.Reviewed != digest ||
				(method == sidecar.DaemonMethodPackKeep) != (request.Reason == "sample warning") ||
				(method == sidecar.DaemonMethodPackUpdate) != request.LicenceReviewed {
				t.Fatalf("change parameters %s", params)
			}
			if method == sidecar.DaemonMethodPackUpdate || method == sidecar.DaemonMethodPackChanges {
				if len(request.Keep) != 1 || request.Keep[0] != "notes" {
					t.Fatalf("lost choices %s", params)
				}
			}
		}
		return true, nil
	}
	check := func(value string, err error) {
		t.Helper()
		if err != nil || value != "true" {
			t.Fatalf("call %d %s %v", calls, value, err)
		}
	}
	check(programs.FeaturedSkills("coding"))
	check(programs.DetectPack(`{"input":"sample"}`))
	check(programs.GetPack(`{"name":"sample","task":"build","values":{}}`))
	check(programs.InstalledPacks(name))
	check(programs.ReviewPackUpdate(`{"input":"sample","keep":["notes"]}`))
	check(programs.UpdatePack(reviewed + `,"keep":["notes"],"licence_reviewed":true}`))
	check(programs.ReviewPackRemoval(name))
	if err := programs.RemovePack(reviewed + "}"); err != nil {
		t.Fatal(err)
	}
	check(programs.PackWarning(name))
	if err := programs.KeepPack(reviewed + `,"reason":"sample warning"}`); err != nil {
		t.Fatal(err)
	}
	if calls != len(expected) {
		t.Fatalf("calls %d", calls)
	}
}

func TestProgramsPackPersonalRefusals(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	calls := 0
	daemon.handle = func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		return false, nil
	}
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	reviewed := `{"input":"sample","reviewed":"` + strings.Repeat("a", 64) + `"}`
	declined := func(err error) {
		t.Helper()
		if !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatalf("unexpected outcome %v", err)
		}
	}
	for _, input := range []string{`{}`, `{"input":"sample","network":"other"}`, `{"input":"sample"} {}`, `{"input":"sample","confirmed":true}`} {
		_, err := programs.DetectPack(input)
		declined(err)
	}
	for _, input := range []string{`{}`, `{"name":"sample"}`, `{"name":"sample","values":{},"removed":true}`, `{"name":"sample","values":{},"enclave":"other"}`} {
		_, err := programs.GetPack(input)
		declined(err)
	}
	_, err := programs.ReviewPackUpdate(reviewed)
	declined(err)
	_, err = programs.UpdatePack(`{"input":"sample"}`)
	declined(err)
	_, err = programs.ReviewPackRemoval("")
	declined(err)
	declined(programs.RemovePack(`{"input":"sample"}`))
	declined(programs.KeepPack(reviewed))
	_, err = programs.PackWarning("")
	declined(err)
	if calls != 0 {
		t.Fatal("sent invalid request")
	}
	declined(programs.RemovePack(reviewed))
	if calls != 1 {
		t.Fatal("missing negative acknowledgement")
	}
	offline := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context()})
	if _, err := offline.InstalledPacks(""); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatal(err)
	}
}
