//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Each of the core's refusals of a repository is one sentence with what it names, the same
// from this device and through its daemon, and none has a gap.
func TestTemplateRepositoryProblemHasItsSentence(t *testing.T) {
	repository := sidecar.NewId().String()
	for code, want := range map[string]SidecarTemplateRepositoryProblem{
		sidecar.ProgramTemplateRefusedConnect:        {WayId: "connections"},
		sidecar.ProgramTemplateRefusedTwoConnections: {WayId: "connections", Name: "work", Other: "home"},
		sidecar.ProgramTemplateRefusedModels:         {WayId: "connections", Name: "work"},
		sidecar.ProgramTemplateRefusedWrite:          {WayId: "connections", Name: "work"},
		sidecar.ProgramTemplateRefusedRead:           {WayId: "connections", Name: "work"},
		sidecar.ProgramTemplateRefusedHost:           {},
		sidecar.ProgramTemplateRefusedRenamed:        {Name: "work"},
		sidecar.ProgramTemplateRefusedEnclave:        {WayId: "access", Name: "work", RepositoryKey: repository},
		sidecar.ProgramTemplateRefusedEmpty:          {},
		sidecar.ProgramTemplateRefusedLarge:          {},
		sidecar.ProgramTemplateRefusedName:           {},
		sidecar.ProgramTemplateRefusedBrowser:        {},
	} {
		want.Id = code
		refused := &sidecar.ProgramTemplateRefusedError{Code: code, Name: "work", Other: "home", Message: "the core's own", Repository: repository}
		// as a daemon answers it
		encoded, err := json.Marshal(&sidecar.DaemonRpcErrorData{Reason: sidecar.DaemonReasonTemplateRepositoryRefused, TemplateRepository: refused})
		if err != nil {
			t.Fatal(err)
		}
		data := &sidecar.DaemonRpcErrorData{}
		if err := json.Unmarshal(encoded, data); err != nil {
			t.Fatal(err)
		}
		for from, err := range map[string]error{
			"here":         fmt.Errorf("no plan: %w", refused),
			"the daemon's": newSidecarControlError(&sidecar.DaemonRpcError{Message: "refused", Data: data}),
		} {
			problem := newSidecarTemplateRepositoryProblem(err)
			if problem == nil || *problem != want {
				t.Errorf("%s from %s is %+v, want %+v", code, from, problem, want)
			}
		}
		nameless := newSidecarTemplateRepositoryProblem(&sidecar.ProgramTemplateRefusedError{Code: code})
		if (nameless == nil) != (want.Name != "") {
			t.Errorf("%s without a name is %+v", code, nameless)
		}
	}
	unnamed := newSidecarTemplateRepositoryProblem(&sidecar.ProgramTemplateRefusedError{Code: sidecar.ProgramTemplateRefusedEnclave, Name: "work", Repository: "../work"})
	if unnamed == nil || unnamed.RepositoryKey != "" {
		t.Errorf("a repository that has no page is %+v", unnamed)
	}
	for name, err := range map[string]error{
		"another failure": errors.New("lost"), "the provider's": sidecar.ErrProgramTemplateUnavailable, "one that is new": &sidecar.ProgramTemplateRefusedError{Code: "new"},
	} {
		if problem := newSidecarTemplateRepositoryProblem(err); problem != nil {
			t.Errorf("%s is %+v", name, problem)
		}
	}
}

// The form says why its repository gets no plan, until the person changes it or asks again.
func TestTemplateSaysWhyARepositoryHasNoPlan(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.previewErr = &sidecar.ProgramTemplateRefusedError{Code: sidecar.ProgramTemplateRefusedWrite, Name: "work"}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Choose("guardrails")
		app.vc.SetRepository("acme/api")
		app.vc.Review()
		snapshot := app.settle()
		problem := snapshot.Form.RepositoryProblem
		if problem == nil || *problem != (SidecarTemplateRepositoryProblem{Id: SidecarTemplateRepositoryWrite, WayId: SidecarTemplateRepositoryWayConnections, Name: "work"}) {
			t.Fatalf("the form says %+v", problem)
		}
		connect.AssertEqual(t, true, snapshot.Review.Problem != "")
		connect.AssertEqual(t, "acme/api", snapshot.Form.Repository)

		app.vc.SetRepository("acme/other")
		connect.AssertEqual(t, true, app.settle().Form.RepositoryProblem == nil)
		app.vc.Review()
		connect.AssertEqual(t, true, app.settle().Form.RepositoryProblem != nil)

		// the connection may write now
		source.set(func(source *testTemplatesSource) { source.previewErr = nil })
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Form.RepositoryProblem == nil)
		connect.AssertEqual(t, true, snapshot.Plan != nil)
	})
}
