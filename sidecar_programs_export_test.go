//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The export pair's remote wire against ur daemon's own (the root's program_export_daemon.go, which builds on desktop
// legs alone, as this file does): the method names are the daemon's, every params decodes whole into the daemon's, and
// both halves go confirmed, as the person's acts in the app's UI.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's and served by it, none a Confirm method, and each params decodes into the daemon's
// with no field left over.
func TestProgramsExportWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodProgramExportReview: sidecar.DaemonMethodProgramExportReview,
		sidecarControlMethodProgramExport:       sidecar.DaemonMethodProgramExport,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	served := map[string]bool{}
	for _, method := range sidecar.NewDaemonProgramExportMethods(&sidecar.DaemonProgramExportArgs{
		Export: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramExport, error) {
			return nil, errors.New("no export")
		},
	}) {
		served[method.Name] = true
		if method.Confirm {
			t.Errorf("%s is a Confirm method", method.Name)
		}
	}
	for _, name := range []string{sidecarControlMethodProgramExportReview, sidecarControlMethodProgramExport} {
		if !served[name] {
			t.Errorf("the daemon serves no %s", name)
		}
	}
	strict := func(label string, params any, into any) {
		t.Helper()
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s's params %s do not decode as the daemon's: %v", label, data, err)
		}
	}
	review := &sidecar.DaemonProgramExportReviewParams{}
	strict("review", &sidecarControlProgramExportReviewParams{Network: "n", Program: "p", History: true}, review)
	if review.Network != "n" || review.Program != "p" || !review.History {
		t.Errorf("review's params read %+v", review)
	}
	export := &sidecar.DaemonProgramExportParams{}
	strict("export", &sidecarControlProgramExportParams{Network: "n", Review: "r", Path: "/tmp/x.agentx"}, export)
	if export.Review != "r" || export.Path != "/tmp/x.agentx" {
		t.Errorf("export's params read %+v", export)
	}
}

// The remote backend sends both halves confirmed with the daemon's params and answers the daemon's JSON as it came; a
// malformed request is refused before any call, and a Sidecar with no core answers so.
func TestProgramsExportOverDaemon(t *testing.T) {
	program := sidecar.NewId()
	calls := []string{}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls = append(calls, name)
		if !confirmed {
			return nil, sidecar.ErrProgramPersonAct
		}
		decoder := json.NewDecoder(bytes.NewReader(params))
		decoder.DisallowUnknownFields()
		switch name {
		case sidecar.DaemonMethodProgramExportReview:
			review := &sidecar.DaemonProgramExportReviewParams{}
			if err := decoder.Decode(review); err != nil {
				return nil, err
			}
			if review.History {
				return nil, sidecar.ErrProgramExportHistoryUnavailable
			}
			return &sidecar.ProgramExportReview{ReviewId: "synthetic-review", ProgramId: program, Kind: sidecar.ProgramKindPrompt,
				Agents: []sidecar.ProgramExportSheetAgent{{Name: "drafter", Model: "model-a"}}, Removed: []sidecar.ProgramExportRemoved{}}, nil
		case sidecar.DaemonMethodProgramExport:
			export := &sidecar.DaemonProgramExportParams{}
			if err := decoder.Decode(export); err != nil {
				return nil, err
			}
			if export.Review != "synthetic-review" {
				return nil, sidecar.ErrProgramExportReviewExpired
			}
			return &sidecar.ProgramExportResult{ProgramId: program, Path: export.Path, ByteCount: 99, Sha256: "ab"}, nil
		}
		return nil, errors.New("method not found")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	sheetJson, err := remote.ReviewExport(program.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	sheet := &sidecar.ProgramExportReview{}
	if err := json.Unmarshal([]byte(sheetJson), sheet); err != nil || sheet.ReviewId != "synthetic-review" || len(sheet.Agents) != 1 {
		t.Fatalf("the sheet: %s, %v", sheetJson, err)
	}
	if _, err := remote.ReviewExport(program.String(), `{"history":true}`); err == nil ||
		err.Error() != sidecar.ErrProgramExportHistoryUnavailable.Error() {
		t.Fatalf("a history review kept no code: %v", err)
	}
	resultJson, err := remote.Export(sheet.ReviewId, "/synthetic/weekly.agentx")
	if err != nil {
		t.Fatal(err)
	}
	result := &sidecar.ProgramExportResult{}
	if err := json.Unmarshal([]byte(resultJson), result); err != nil || result.Path != "/synthetic/weekly.agentx" || result.ByteCount != 99 {
		t.Fatalf("the result: %s, %v", resultJson, err)
	}
	if _, err := remote.Export("another review", "/synthetic/weekly.agentx"); err == nil ||
		err.Error() != sidecar.ErrProgramExportReviewExpired.Error() {
		t.Fatalf("an unknown review kept no code: %v", err)
	}
	made := len(calls)
	for _, bad := range []func() error{
		func() error { _, err := remote.ReviewExport("not an id", ""); return err },
		func() error { _, err := remote.ReviewExport(program.String(), `{"goal":"x"}`); return err },
		func() error { _, err := remote.Export("", "/synthetic/weekly.agentx"); return err },
		func() error { _, err := remote.Export("synthetic-review", ""); return err },
	} {
		if err := bad(); !errors.Is(err, errSidecarProgramsRequest) {
			t.Errorf("a malformed request: %v", err)
		}
	}
	if len(calls) != made {
		t.Fatalf("a malformed request reached the daemon: %v", calls)
	}
	bare := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background()})
	if _, err := bare.ReviewExport(program.String(), ""); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatalf("no core: %v", err)
	}
}
