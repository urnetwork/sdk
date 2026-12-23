//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// Confirm only the two personal acts, never an automatic refresh.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The remote backend sees one exact entry and the network bound to this controller.
func TestProgramsTemplateReviews(t *testing.T) {
	program, entry, finding := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	calls := 0
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, raw json.RawMessage, confirmed bool) (any, error) {
		calls++
		var params sidecar.ProgramTemplateReviewParams
		if json.Unmarshal(raw, &params) != nil || params.Network != "the paired network" {
			t.Fatalf("wrong network %s", raw)
		}
		switch name {
		case sidecar.DaemonMethodProgramTemplateChecks, sidecar.DaemonMethodProgramTemplateReport:
			if confirmed || params.Change != nil || params.ProgramId == nil || *params.ProgramId != program {
				t.Fatal("changed read", name)
			}
			return map[string]string{"page": name + " " + params.Rule}, nil
		case sidecar.DaemonMethodProgramTemplateFinding, sidecar.DaemonMethodProgramTemplateResume:
			change := params.Change
			if !confirmed || params.ProgramId != nil || change == nil || change.ProgramId != program || change.EntryId != entry || change.Rule != "Go/lint" ||
				(name == sidecar.DaemonMethodProgramTemplateFinding) != (change.FindingId != nil) || change.FindingId != nil && *change.FindingId != finding {
				t.Fatalf("changed tap %s %s", name, raw)
			}
			return struct{}{}, nil
		}
		t.Fatalf("unexpected request %s", name)
		return nil, nil
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	for method, read := range map[string]func(string) (string, error){
		sidecar.DaemonMethodProgramTemplateChecks: remote.TemplateChecks,
		sidecar.DaemonMethodProgramTemplateReport: remote.TemplateReport,
	} {
		if _, err := read("unknown"); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatal("accepted unknown id")
		}
		if result, err := read(program.String()); err != nil || !strings.Contains(result, method) {
			t.Fatal("read", result, err)
		}
	}
	if result, err := remote.TemplateRuleReport(program.String(), "AGENTS.md#Testing"); err != nil || !strings.Contains(result, sidecar.DaemonMethodProgramTemplateReport+" AGENTS.md#Testing") {
		t.Fatal("read one rule's report", result, err)
	}
	if _, err := remote.TemplateRuleReport(program.String(), ""); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatal("accepted no rule")
	}
	request := sidecar.ProgramTemplateCheckRequest{ProgramId: program, EntryId: entry, Rule: "Go/lint"}
	resume, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	request.FindingId = &finding
	mark, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.ResumeTemplateCheck(string(resume)); err != nil {
		t.Fatal("resume", err)
	}
	if err := remote.TemplateFinding(string(mark)); err != nil {
		t.Fatal("mark", err)
	}
	if err := remote.ResumeTemplateCheck(string(mark)); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatal("accepted mark as resume")
	}
	for _, bad := range []string{"", string(resume), string(mark) + "{}", strings.Replace(string(mark), "{", `{"network":"other",`, 1),
		strings.Replace(string(mark), "{", `{"rule":"Rust/test",`, 1), strings.Replace(string(mark), `"rule"`, `"RULE"`, 1)} {
		if err := remote.TemplateFinding(bad); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatal("accepted invalid tap", bad, err)
		}
	}
	if calls != 5 {
		t.Fatal("unexpected remote calls", calls)
	}
}
