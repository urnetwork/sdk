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
		"import.featured", "import.detect", "import.get", "import.list", "import.changes", "import.changes",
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
				if request.Reference == nil || request.Reference.Name != name || request.Reference.Fields == nil || request.Input != "" || request.Offer == nil || request.Offer.Provider != "hippius" || request.Offer.PricePerHour != 120_000_000 {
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
			if calls == 6 && (request.Path != "LICENSE" || request.Reviewed != digest || confirmed) {
				t.Fatal("unbound file read")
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
	check(programs.Featured("coding"))
	check(programs.Detect(`{"input":"sample"}`))
	check(programs.Get(`{"reference":{"name":"sample","task":"build","values":{}},"offer":{"provider":"hippius","label":"AP","price_per_hour":120000000}}`))
	check(programs.InstalledPacks(name))
	check(programs.ReviewPackUpdate(`{"input":"sample","keep":["notes"]}`))
	check(programs.ReviewPackUpdate(reviewed + `,"keep":["notes"],"path":"LICENSE"}`))
	check(programs.Update(reviewed + `,"keep":["notes"],"licence_reviewed":true}`))
	check(programs.ReviewPackRemoval(name))
	if err := programs.Remove(reviewed + "}"); err != nil {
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

// A paired app that opens sessions beside its shared one.
type testPackRemote struct {
	*testingListenersDaemon
	own    *testingListenersDaemon
	opened int
	closed int
}

type testPackSession struct {
	*testingListenersDaemon
	remote *testPackRemote
}

func (self *testPackRemote) dialOwn(context.Context) (sidecarControlChannel, error) {
	self.opened++
	return &testPackSession{testingListenersDaemon: self.own, remote: self}, nil
}

func (self *testPackSession) close() { self.remote.closed++ }

// "map it" waits for its person's approval, so it takes a session of its own too (DESIGN-COMPUTE 26.4; ENC-1).
func TestSidecarListenersMapWaitsApart(t *testing.T) {
	remote := &testPackRemote{testingListenersDaemon: newTestingListenersDaemon(nil), own: newTestingListenersDaemon(nil)}
	remote.own.handle = func(_ context.Context, method string, _ json.RawMessage, confirmed bool) (any, error) {
		if method != sidecarControlMethodListenersMap || !confirmed {
			t.Errorf("%s went confirmed %t", method, confirmed)
		}
		return true, nil
	}
	listeners := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
	if err := listeners.Map(sidecar.NewId().String(), 8000, "tcp"); err != nil {
		t.Fatal(err)
	}
	if remote.opened != 1 || remote.closed != 1 || len(remote.taken()) != 0 {
		t.Fatalf("%d sessions opened, %d closed, %d calls on the shared one", remote.opened, remote.closed, len(remote.taken()))
	}
}

// An import reads its whole export and an export of what is left writes all of it, however large, so each takes a
// session of its own with no bound, and the app's shared one goes on answering (HOME-6; DESIGN 5.8's RequestTimeout).
func TestStorageImportAndLeftExportGoApart(t *testing.T) {
	remote := &testPackRemote{testingListenersDaemon: newTestingListenersDaemon(nil), own: newTestingListenersDaemon(nil)}
	storage := &sidecarStorageRemoteBackend{remote: remote}
	var apart []string
	remote.own.handle = func(ctx context.Context, method string, _ json.RawMessage, confirmed bool) (any, error) {
		apart = append(apart, method)
		if _, bounded := ctx.Deadline(); bounded || !confirmed {
			t.Errorf("%s went confirmed %t, bounded %t", method, confirmed, bounded)
		}
		// the shared session answers while this one runs
		if err := remote.call(ctx, sidecarControlMethodStatus, nil, false, nil); err != nil {
			t.Errorf("another call during %s: %v", method, err)
		}
		if method == sidecarControlMethodStorageImport {
			return &sidecar.DaemonStorageImportReply{Import: &sidecar.DaemonStorageImportCheck{}, Restored: sidecar.StorageRestoredWords}, nil
		}
		return &sidecar.DaemonStorageLeftReply{Dir: "/x/kept", Unwritten: 2}, nil
	}
	remote.handle = func(_ context.Context, method string, _ json.RawMessage, _ bool) (any, error) {
		if method != sidecarControlMethodStatus {
			t.Errorf("%s went over the shared session", method)
		}
		return true, nil
	}
	restored, importErr := storage.importExport(t.Context(), "/x", nil)
	left, leftErr := storage.exportLeft(t.Context(), "/x")
	if err := errors.Join(importErr, leftErr); err != nil || restored != sidecar.StorageRestoredWords || left != (sidecarStorageLeft{dir: "/x/kept", unwritten: 2}) {
		t.Fatalf("restored %q, wrote %+v: %v", restored, left, err)
	}
	if strings.Join(apart, " ") != "storage.import storage.left.export" || remote.opened != 2 || remote.closed != 2 || len(remote.taken()) != 2 {
		t.Fatalf("apart %v, %d sessions opened, %d closed, %d calls on the shared one", apart, remote.opened, remote.closed, len(remote.taken()))
	}
}

// A pack call that waits for the person's decision takes a session of its own, so the app's other calls go on.
func TestProgramsPackWaitsApart(t *testing.T) {
	remote := &testPackRemote{testingListenersDaemon: newTestingListenersDaemon(nil), own: newTestingListenersDaemon(nil)}
	var shared, apart []string
	keep := func(calls *[]string) func(context.Context, string, json.RawMessage, bool) (any, error) {
		return func(_ context.Context, method string, _ json.RawMessage, _ bool) (any, error) {
			*calls = append(*calls, method)
			return true, nil
		}
	}
	remote.handle, remote.own.handle = keep(&shared), keep(&apart)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
	reviewed := `{"input":"sample","reviewed":"` + strings.Repeat("a", 64) + `"}`
	_, getErr := programs.Get(`{"reference":{"name":"sample","task":"build","values":{}},"offer":{"provider":"hippius","label":"AP","price_per_hour":120000000}}`)
	_, updateErr := programs.Update(reviewed)
	_, reviewErr := programs.ReviewPackRemoval("sample")
	if err := errors.Join(getErr, updateErr, reviewErr, programs.Remove(reviewed)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(apart, " "); got != "import.get import.update import.remove" || strings.Join(shared, " ") != "import.removal" {
		t.Fatalf("apart %s, shared %v", got, shared)
	}
	if remote.opened != 3 || remote.closed != 3 {
		t.Fatalf("%d sessions opened, %d closed", remote.opened, remote.closed)
	}
}

// An install answers after its first run, so it too has a session of its own, and a preview does not.
func TestProgramsTemplateInstallsApart(t *testing.T) {
	remote := &testPackRemote{testingListenersDaemon: newTestingListenersDaemon(nil), own: newTestingListenersDaemon(nil)}
	var shared, apart []string
	remote.handle = func(_ context.Context, method string, _ json.RawMessage, _ bool) (any, error) {
		shared = append(shared, method)
		return map[string]any{}, nil
	}
	remote.own.handle = func(_ context.Context, method string, _ json.RawMessage, confirmed bool) (any, error) {
		apart = append(apart, method)
		if !confirmed {
			return nil, errors.New("not confirmed")
		}
		return map[string]any{}, nil
	}
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
	_, previewErr := programs.Preview(`{"template":"guardrails","repository":"acme/service"}`)
	_, installErr := programs.Install(`{"template":"guardrails","repository":"acme/service","preview_sha256":"synthetic-preview"}`)
	if err := errors.Join(previewErr, installErr); err != nil {
		t.Fatal(err)
	}
	if strings.Join(shared, " ") != "program.template.preview" || strings.Join(apart, " ") != "program.template.install" || remote.opened != 1 || remote.closed != 1 {
		t.Fatalf("shared %v, apart %v, %d sessions opened, %d closed", shared, apart, remote.opened, remote.closed)
	}
}

// A Retry starts a machine and a pull request waits for its approval, so each takes a session of its own as a Get does,
// and a Stop goes over the shared one (IMP-5).
func TestProgramsPackControlWaitsApart(t *testing.T) {
	digest := sidecar.ProgramSha256{7}
	for action, want := range map[string]struct {
		before string
		after  string
		over   string
	}{
		"wake":  {before: "stopped", after: "waking", over: "apart"},
		"retry": {before: "failed", after: "waking", over: "apart"},
		"pull":  {before: "ready", after: "ready", over: "apart"},
		"stop":  {before: "ready", after: "stopped", over: "shared"},
	} {
		remote := &testPackRemote{testingListenersDaemon: newTestingListenersDaemon(nil), own: newTestingListenersDaemon(nil)}
		card := testPackCard()
		card.Phase = want.before
		offered := sidecar.ProgramImportAction{Action: action, Review: digest}
		if action == "pull" {
			// the proposal's type is the core's own, so the test reads one as the app does
			if err := json.Unmarshal([]byte(`{"action":"pull","branch":"change","pull":{"branch":"change"},"review":"`+digest.String()+`"}`), &offered); err != nil {
				t.Fatal(err)
			}
		}
		card.Live.Actions = []sidecar.ProgramImportAction{offered}
		var over []string
		answer := func(session string) func(context.Context, string, json.RawMessage, bool) (any, error) {
			return func(_ context.Context, method string, _ json.RawMessage, _ bool) (any, error) {
				if method != sidecar.DaemonMethodPackControl {
					return []*sidecar.ProgramImportProgress{card}, nil
				}
				over = append(over, session)
				card.Phase, card.Live.Actions = want.after, nil
				return card, nil
			}
		}
		remote.handle, remote.own.handle = answer("shared"), answer("apart")
		programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
		if _, err := programs.ControlPack(`{"input":"sample","action":"` + action + `","review":"` + digest.String() + `"}`); err != nil {
			t.Errorf("%s: %v", action, err)
		}
		opened := 0
		if want.over == "apart" {
			opened = 1
		}
		if strings.Join(over, " ") != want.over || remote.opened != opened || remote.closed != opened {
			t.Errorf("%s went over %v, want %s, with %d sessions opened and %d closed", action, over, want.over, remote.opened, remote.closed)
		}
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
		_, err := programs.Detect(input)
		declined(err)
	}
	for _, input := range []string{`{}`, `{"name":"sample"}`, `{"reference":{"name":"sample","values":{}}}`, `{"reference":{"name":"sample","values":{},"removed":true},"offer":{"provider":"hippius","price_per_hour":1}}`, `{"reference":{"name":"sample","values":{},"enclave":"other"},"offer":{"provider":"hippius","price_per_hour":1}}`} {
		_, err := programs.Get(input)
		declined(err)
	}
	_, err := programs.ReviewPackUpdate(reviewed)
	declined(err)
	_, err = programs.ReviewPackUpdate(`{"input":"sample","path":"LICENSE"}`)
	declined(err)
	_, err = programs.Update(`{"input":"sample","path":"LICENSE","reviewed":"` + strings.Repeat("a", 64) + `"}`)
	declined(err)
	_, err = programs.Update(`{"input":"sample"}`)
	declined(err)
	_, err = programs.ReviewPackRemoval("")
	declined(err)
	declined(programs.Remove(`{"input":"sample"}`))
	declined(programs.KeepPack(reviewed))
	_, err = programs.PackWarning("")
	declined(err)
	if calls != 0 {
		t.Fatal("sent invalid request")
	}
	declined(programs.Remove(reviewed))
	if calls != 1 {
		t.Fatal("missing negative acknowledgement")
	}
	offline := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context()})
	if _, err := offline.InstalledPacks(""); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatal(err)
	}
}

// A confirmed control uses the pairing and accepts no network from the caller.
func TestProgramsPackControl(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	digest := sidecar.ProgramSha256{7}
	card := testPackCard()
	card.Live.Actions = []sidecar.ProgramImportAction{{Action: "stop", Review: digest}}
	reads := 0
	calls := 0
	daemon.handle = func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error) {
		if method == sidecar.DaemonMethodPackList {
			var request sidecar.ProgramPackRequest
			if confirmed || json.Unmarshal(params, &request) != nil || request.Network != daemon.network() || request.Input != "sample" {
				t.Fatal("wrong personal read")
			}
			reads++
			return []*sidecar.ProgramImportProgress{card}, nil
		}
		var request sidecar.ProgramPackControl
		if method != sidecar.DaemonMethodPackControl || !confirmed || json.Unmarshal(params, &request) != nil ||
			request.Network != daemon.network() || request.Input != "sample" || request.Review != digest || request.Action != "stop" {
			t.Fatal("wrong confirmed import action")
		}
		calls++
		card.Phase = "stopped"
		card.Live.Actions = nil
		return card, nil
	}
	request := `{"input":"sample","action":"stop","review":"` + digest.String() + `"}`
	for _, bad := range []string{strings.Replace(request, "stop", "start", 1), strings.Replace(request, "stop", "talk", 1),
		strings.Replace(request, "sample", "sample\",\"network\":\"other", 1), strings.Replace(request, digest.String(), "wrong", 1),
		strings.Replace(request, "stop", "stop\",\"action\":\"stop", 1),
		strings.Replace(request, "sample", "sample\",\"network\":\"", 1),
		strings.Replace(request, "sample", "sample\",\"amount_nano_usd\":0,\"input\":\"sample", 1),
		strings.Replace(request, "\"input\"", "\"Input\"", 1)} {
		if _, err := programs.ControlPack(bad); err == nil || calls != 0 || reads != 0 {
			t.Fatal("unreviewed action", err)
		}
	}
	if _, err := programs.ControlPack(request); err != nil || calls != 1 || reads != 1 {
		t.Fatal(err, calls)
	}
}
