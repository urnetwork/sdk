//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// The shared archive crosses the existing SDK file review and the pack
// Get as separate acts. The backend alone chooses the network for each.
package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// A T17 caller can hand the displayed pin and offer to the ordinary
// T56 approval path. No generic import id, lookup or trust is needed.
func TestProgramsImportSharedReference(t *testing.T) {
	daemon := newTestingListenersDaemon(nil)
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	calls := 0
	commit := strings.Repeat("b", 40)
	const path = "/fixture/folding.agentx"
	daemon.handle = func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		if !confirmed {
			return nil, sidecar.ErrProgramPersonAct
		}
		switch method {
		case sidecar.DaemonMethodProgramImportReview:
			var request sidecar.DaemonProgramImportReviewParams
			if json.Unmarshal(params, &request) != nil || request.Network != daemon.network() || request.Path != path {
				return nil, sidecar.ErrProgramImportSource
			}
			return &sidecar.ProgramImportReview{
				FileKind: sidecar.ProgramKindImport, Name: "folding", Sha256: strings.Repeat("a", 64),
				ProgramPackReview: &sidecar.ProgramPackReview{
					Reference: &sidecar.ProgramImportReference{Name: "folding", Task: "build", Fields: &protocol.ImportFields{Commit: commit}},
					Offer:     &sidecar.ProgramImportOffer{Provider: "hippius", Label: "AP", PricePerHour: 120_000_000},
				},
			}, nil
		case sidecar.DaemonMethodPackGet:
			var request sidecar.ProgramPackRequest
			if json.Unmarshal(params, &request) != nil || request.Network != daemon.network() ||
				request.Reference == nil || request.Reference.Fields.GetCommit() != commit ||
				request.Input != "" || request.Ref != "" || request.Offer == nil || request.Offer.PricePerHour != 120_000_000 {
				return nil, sidecar.ErrProgramImportChanged
			}
			return &sidecar.ProgramImportProgress{Phase: "ready"}, nil
		}
		return nil, sidecar.ErrProgramImportTree
	}
	raw, err := programs.ReviewImport(path)
	var review sidecar.ProgramImportReview
	if err != nil || json.Unmarshal([]byte(raw), &review) != nil || review.FileKind != sidecar.ProgramKindImport ||
		review.ReviewId != "" || review.Trusted || review.ProgramPackReview == nil || review.Reference == nil || review.Offer == nil || calls != 1 {
		t.Fatal("missing review", err)
	}
	if _, err := programs.Import(review.ReviewId, ""); err == nil || calls != 1 {
		t.Fatal("ordinary Import reached the daemon", err)
	}
	if _, err := programs.Get(raw); err == nil || calls != 1 {
		t.Fatal("the whole sheet reached approval", err)
	}
	request, err := json.Marshal(map[string]any{"reference": review.Reference, "offer": review.Offer})
	if err != nil {
		t.Fatal(err)
	}
	result, err := programs.Get(string(request))
	var state sidecar.ProgramImportProgress
	if err != nil || calls != 2 || json.Unmarshal([]byte(result), &state) != nil || state.Phase != "ready" {
		t.Fatal("missing confirmed Get", calls, err)
	}
}
