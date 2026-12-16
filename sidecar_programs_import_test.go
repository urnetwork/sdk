//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The import pair's and Trust's remote wire against ur daemon's own (the root's program_import_daemon.go, which builds
// on desktop legs alone, as this file does): the method names are the daemon's, every params decodes whole into the
// daemon's, and each call goes confirmed, as the person's acts in the app's UI.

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
func TestProgramsImportWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodProgramImportReview: sidecar.DaemonMethodProgramImportReview,
		sidecarControlMethodProgramImport:       sidecar.DaemonMethodProgramImport,
		sidecarControlMethodProgramTrust:        sidecar.DaemonMethodProgramTrust,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	served := map[string]bool{}
	for _, method := range sidecar.NewDaemonProgramImportMethods(&sidecar.DaemonProgramImportArgs{
		Import: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramImport, error) {
			return nil, errors.New("no import")
		},
		List: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramList, error) {
			return nil, errors.New("no list")
		},
	}) {
		served[method.Name] = true
		if method.Confirm {
			t.Errorf("%s is a Confirm method", method.Name)
		}
	}
	for _, name := range []string{sidecarControlMethodProgramImportReview, sidecarControlMethodProgramImport, sidecarControlMethodProgramTrust} {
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
	review := &sidecar.DaemonProgramImportReviewParams{}
	strict("review", &sidecarControlProgramImportReviewParams{Network: "n", Path: "/tmp/x.agentx"}, review)
	if review.Network != "n" || review.Path != "/tmp/x.agentx" {
		t.Errorf("review's params read %+v", review)
	}
	imported := &sidecar.DaemonProgramImportParams{}
	strict("import", &sidecarControlProgramImportParams{Network: "n", Review: "r", Models: map[string]string{"checker": "m"}}, imported)
	if imported.Review != "r" || imported.Models["checker"] != "m" {
		t.Errorf("import's params read %+v", imported)
	}
	trust := &sidecar.DaemonProgramTrustParams{}
	strict("trust", &sidecarControlProgramTrustParams{Network: "n", Program: "p"}, trust)
	if trust.Program != "p" || trust.Version != "" {
		t.Errorf("trust's params read %+v", trust)
	}
}

// The remote backend sends each call confirmed with the daemon's params and answers the daemon's JSON as it came; a
// malformed request is refused before any call, and a Sidecar with no core answers so.
func TestProgramsImportOverDaemon(t *testing.T) {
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
		case sidecar.DaemonMethodProgramImportReview:
			review := &sidecar.DaemonProgramImportReviewParams{}
			if err := decoder.Decode(review); err != nil {
				return nil, err
			}
			return &sidecar.ProgramImportReview{ReviewId: "synthetic-review", Sha256: "ab12", Name: "Weekly report",
				Agents: []sidecar.ProgramImportSheetAgent{{Name: "checker", Model: "model-refused", ModelRefused: true}},
				Models: []string{"model-a"}}, nil
		case sidecar.DaemonMethodProgramImport:
			imported := &sidecar.DaemonProgramImportParams{}
			if err := decoder.Decode(imported); err != nil {
				return nil, err
			}
			if imported.Review != "synthetic-review" {
				return nil, sidecar.ErrProgramImportReviewExpired
			}
			if imported.Models["checker"] != "model-a" {
				return nil, sidecar.ErrProgramImportModelChoice
			}
			return &sidecar.ProgramImportResult{ProgramId: program, Kind: sidecar.ProgramKindImported, Source: "ab12"}, nil
		case sidecar.DaemonMethodProgramTrust:
			trust := &sidecar.DaemonProgramTrustParams{}
			if err := decoder.Decode(trust); err != nil {
				return nil, err
			}
			if trust.Program != program.String() {
				return nil, sidecar.ErrProgramNotFound
			}
			return &sidecar.ProgramTrustResult{ProgramId: program, Trusted: true, Changed: true}, nil
		}
		return nil, errors.New("method not found")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	sheetJson, err := remote.ReviewImport("/synthetic/weekly.agentx")
	if err != nil {
		t.Fatal(err)
	}
	sheet := &sidecar.ProgramImportReview{}
	if err := json.Unmarshal([]byte(sheetJson), sheet); err != nil || sheet.ReviewId != "synthetic-review" || !sheet.Agents[0].ModelRefused {
		t.Fatalf("the sheet: %s, %v", sheetJson, err)
	}
	if _, err := remote.Import(sheet.ReviewId, ""); err == nil || err.Error() != sidecar.ErrProgramImportModelChoice.Error() {
		t.Fatalf("an import without the refused agent's model kept no code: %v", err)
	}
	resultJson, err := remote.Import(sheet.ReviewId, `{"models":{"checker":"model-a"}}`)
	if err != nil {
		t.Fatal(err)
	}
	result := &sidecar.ProgramImportResult{}
	if err := json.Unmarshal([]byte(resultJson), result); err != nil || result.ProgramId != program || result.Trusted {
		t.Fatalf("the result: %s, %v", resultJson, err)
	}
	if _, err := remote.Import("another review", ""); err == nil || err.Error() != sidecar.ErrProgramImportReviewExpired.Error() {
		t.Fatalf("an unknown review kept no code: %v", err)
	}
	if err := remote.Trust(program.String()); err != nil {
		t.Fatal(err)
	}
	if err := remote.Trust(sidecar.NewId().String()); err == nil || err.Error() != sidecar.ErrProgramNotFound.Error() {
		t.Fatalf("an unknown program kept no code: %v", err)
	}
	made := len(calls)
	for _, bad := range []func() error{
		func() error { _, err := remote.ReviewImport(""); return err },
		func() error { _, err := remote.Import("", ""); return err },
		func() error { _, err := remote.Import("synthetic-review", `{"trusted":true}`); return err },
		func() error { return remote.Trust("not an id") },
	} {
		if err := bad(); !errors.Is(err, errSidecarProgramsRequest) {
			t.Errorf("a malformed request: %v", err)
		}
	}
	if len(calls) != made {
		t.Fatalf("a malformed request reached the daemon: %v", calls)
	}
	bare := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background()})
	if _, err := bare.ReviewImport("/synthetic/weekly.agentx"); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatalf("no core: %v", err)
	}
	if err := bare.Trust(program.String()); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatalf("no core trust: %v", err)
	}
}
