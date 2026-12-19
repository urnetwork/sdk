//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// End-to-end contract of the programs facade with a recording control backend.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The gallery is offline. The preview is read-only. Install binds the shown digest.
func TestProgramsTemplateGalleryAndInstall(t *testing.T) {
	calls := 0
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		var request sidecar.ProgramTemplateRequest
		if json.Unmarshal(params, &request) != nil || request.Template != "guardrails" || request.Repository != "acme/service" {
			return nil, sidecar.ErrProgramInvalid
		}
		if name == sidecar.DaemonMethodProgramTemplatePreview && !confirmed {
			return &sidecar.ProgramTemplatePreview{Version: "1.0", PreviewSha256: "synthetic-preview"}, nil
		}
		if name == sidecar.DaemonMethodProgramTemplateInstall && confirmed && request.PreviewSha256 == "synthetic-preview" {
			return &sidecar.ProgramTemplateResult{Pending: "pending"}, nil
		}
		return nil, errors.New("unexpected method")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	data, err := remote.Templates()
	var rows []sidecar.ProgramTemplateRow
	if err != nil || json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 6 || calls != 0 {
		t.Fatalf("gallery %s %v", data, err)
	}
	const request = `{"template":"guardrails","repository":"acme/service"}`
	preview, err := remote.Preview(request)
	if err != nil || !strings.Contains(preview, "synthetic-preview") {
		t.Fatalf("preview %s %v", preview, err)
	}
	if _, err := remote.Install(request); !errors.Is(err, errSidecarProgramsRequest) || calls != 1 {
		t.Fatal("install missing digest", err)
	}
	if _, err := remote.Preview(`{"template":"guardrails","network":"elsewhere"}`); !errors.Is(err, errSidecarProgramsRequest) || calls != 1 {
		t.Fatal("cross-network preview", err)
	}
	install, err := remote.Install(`{"template":"guardrails","repository":"acme/service","preview_sha256":"synthetic-preview"}`)
	if err != nil || !strings.Contains(install, "pending") || calls != 2 {
		t.Fatalf("install %s %v calls %d", install, err, calls)
	}
}

// Rebinding cannot move a private draft or reviewer receipt to another member.
type testTemplateMember struct {
	*testingListenersDaemon
	selected string
}

// The selected network is read again after the reply.
func (self *testTemplateMember) network() string {
	return self.selected
}

// The draft choice is neither the worker nor the independent delivery
// reviewer. The latter needs its exact quote, rechecked by the daemon.
func TestProgramsTemplatePersonalReview(t *testing.T) {
	backend := &testTemplateMember{testingListenersDaemon: newTestingListenersDaemon(nil), selected: "first"}
	quote := strings.Repeat("b", 64)
	digest := strings.Repeat("c", 64)
	count := 0
	rebind := false
	backend.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		count++
		var request sidecar.ProgramTemplateRequest
		if json.Unmarshal(params, &request) != nil || request.Network != "first" || request.Template != "evals" || request.Repository != "private/service" ||
			request.DraftModel != "draft-model" || request.ReviewerModel != "review-model" || request.ReviewerQuote != quote {
			t.Fatal("lost recipient or changed network")
		}
		if rebind {
			backend.selected = "second"
		}
		if !confirmed && name == sidecar.DaemonMethodProgramTemplatePreview && request.PreviewSha256 == "" {
			return &sidecar.ProgramTemplatePreview{
				Reviewers:     map[string]sidecar.ProgramStandingReviewer{"worker": {Choice: "named", Model: "review-model", Label: "A1"}},
				Drafts:        &sidecar.ProgramTemplateDraftQuote{Model: "draft-model", Label: "AP", ExtraNanoUsd: 1},
				PreviewSha256: digest,
			}, nil
		}
		if confirmed && name == sidecar.DaemonMethodProgramTemplateInstall && request.PreviewSha256 == digest {
			return &sidecar.ProgramTemplateResult{Pending: "one approval"}, nil
		}
		return nil, errors.New("unexpected confirmation")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: backend})
	request := `{"template":"evals","repository":"private/service","reviewer_model":"review-model","reviewer_quote":"` + quote + `","draft_model":"draft-model"}`
	raw, err := remote.Preview(request)
	var shown sidecar.ProgramTemplatePreview
	if err != nil || json.Unmarshal([]byte(raw), &shown) != nil || shown.PreviewSha256 != digest || shown.Reviewers["worker"].Model != "review-model" ||
		shown.Drafts == nil || shown.Drafts.Model != "draft-model" {
		t.Fatal("missing terms", err)
	}
	install := strings.TrimSuffix(request, "}") + `,"preview_sha256":"` + digest + `"}`
	if _, err := remote.Install(install); err != nil || count != 2 {
		t.Fatal("install", err)
	}
	rebind = true
	if raw, err := remote.Preview(request); err == nil || raw != "" || count != 3 {
		t.Fatal("rebound preview")
	}
	backend.selected = "first"
	if raw, err := remote.Install(install); err == nil || raw != "" || count != 4 {
		t.Fatal("rebound confirmation or duplicate write")
	}
}

// T14 keeps its original program, entry and pending decision, on the
// same resolved network. Any response promising a branch is refused.
func TestProgramsTemplateDraftSettings(t *testing.T) {
	backend := &testTemplateMember{testingListenersDaemon: newTestingListenersDaemon(nil), selected: "member"}
	program, entry, schedule, head, approval := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	shown := &sidecar.ProgramTemplatePreview{
		DraftChange: true, Template: "evals", ProgramId: &program, PreviousEntryId: &entry, ScheduleId: &schedule, ScheduleEntryId: &head,
		PriorAction: strings.Repeat("b", 64), PreviewSha256: strings.Repeat("a", 64), CanInstall: true,
		Reviewers: map[string]sidecar.ProgramStandingReviewer{"worker": {Choice: "none"}},
	}
	receipt := &sidecar.ProgramTemplateResult{DraftChange: true, Program: program, Schedule: schedule, Pending: approval.String()}
	calls := 0
	backend.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		var request sidecar.ProgramTemplateRequest
		if json.Unmarshal(params, &request) != nil || !request.DraftChange || request.Update || request.Network != "member" ||
			request.ProgramId == nil || *request.ProgramId != program || request.EntryId == nil || *request.EntryId != entry || request.DraftModel != "" {
			t.Fatal("settings lost their original entry")
		}
		if !confirmed && name == sidecar.DaemonMethodProgramTemplatePreview && request.PreviewSha256 == "" {
			return shown, nil
		}
		if confirmed && name == sidecar.DaemonMethodProgramTemplateInstall && request.PreviewSha256 == shown.PreviewSha256 {
			return receipt, nil
		}
		return nil, errors.New("unexpected method")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: backend})
	request := sidecar.ProgramTemplateRequest{Template: "evals", ProgramId: &program, EntryId: &entry, DraftChange: true}
	data := func() string {
		raw, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if _, err := remote.Preview(data()); err != nil {
		t.Fatal("read", err)
	}
	request.Update = true
	if _, err := remote.Preview(data()); err == nil || calls != 1 {
		t.Fatal("upgrade reached host")
	}
	request.Update = false
	shown.DraftChange = false
	if _, err := remote.Preview(data()); err == nil {
		t.Fatal("legacy echo")
	}
	shown.DraftChange = true
	shown.Drafts = &sidecar.ProgramTemplateDraftQuote{Model: "other-model"}
	if _, err := remote.Preview(data()); err == nil {
		t.Fatal("unexpected recipient")
	}
	shown.Drafts = nil
	shown.ScheduleId = nil
	if _, err := remote.Preview(data()); err == nil {
		t.Fatal("missing schedule")
	}
	shown.ScheduleId = &schedule
	request.PreviewSha256 = shown.PreviewSha256
	if _, err := remote.Install(data()); err != nil {
		t.Fatal("hold", err)
	}
	request.Pending = &approval
	receipt.Pending = sidecar.NewId().String()
	if _, err := remote.Install(data()); err == nil {
		t.Fatal("changed pending decision")
	}
	receipt.Pending = ""
	receipt.Branch = "ur/evals/install"
	if _, err := remote.Install(data()); err == nil {
		t.Fatal("unexpected launch")
	}
	receipt.Branch = ""
	if _, err := remote.Install(data()); err != nil {
		t.Fatal("confirmed settings", err)
	}
}
