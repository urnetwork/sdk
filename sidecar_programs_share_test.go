//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The share pair's and revoking's remote wire against ur daemon's own (the root's program_share_daemon.go, which builds
// on desktop legs alone, as this file does): the method names are the daemon's, every params decodes whole into the
// daemon's, and every call goes confirmed, as the person's acts in the app's UI.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's and served by it, none a Confirm method, and each params decodes into the daemon's
// with no field left over.
func TestProgramsShareWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodProgramShareReview: sidecar.DaemonMethodProgramShareReview,
		sidecarControlMethodProgramShare:       sidecar.DaemonMethodProgramShare,
		sidecarControlMethodProgramUnshare:     sidecar.DaemonMethodProgramUnshare,
		sidecarControlMethodProgramShareNarrow: sidecar.DaemonMethodProgramShareNarrow,
		// the audiences go by the core's words
		SidecarShareAnyone: sidecar.ProgramShareAudienceNameAnyone,
		SidecarShareTeam:   sidecar.ProgramShareAudienceNameTeam,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	served := map[string]bool{}
	for _, method := range sidecar.NewDaemonProgramShareMethods(&sidecar.DaemonProgramShareArgs{
		Shares: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramShares, error) {
			return nil, errors.New("no shares")
		},
	}) {
		served[method.Name] = true
		if method.Confirm {
			t.Errorf("%s is a Confirm method", method.Name)
		}
	}
	for _, name := range []string{sidecarControlMethodProgramShareReview, sidecarControlMethodProgramShare, sidecarControlMethodProgramUnshare, sidecarControlMethodProgramShareNarrow} {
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
	review := &sidecar.DaemonProgramShareReviewParams{}
	strict("review", &sidecarControlProgramShareReviewParams{Network: "n", Program: "p", Goal: "g", History: true, Audience: "anyone", Description: "d"}, review)
	if review.Network != "n" || review.Program != "p" || review.Goal != "g" || !review.History || review.Audience != "anyone" || review.Description != "d" {
		t.Errorf("review's params read %+v", review)
	}
	share := &sidecar.DaemonProgramShareParams{}
	strict("share", &sidecarControlProgramShareParams{Network: "n", Review: "r"}, share)
	if share.Review != "r" {
		t.Errorf("share's params read %+v", share)
	}
	unshare := &sidecar.DaemonProgramUnshareParams{}
	strict("unshare", &sidecarControlProgramUnshareParams{Network: "n", Program: "p", All: true, Share: "s"}, unshare)
	if unshare.Program != "p" || !unshare.All || unshare.Share != "s" {
		t.Errorf("unshare's params read %+v", unshare)
	}
	narrow := &sidecar.DaemonProgramShareNarrowParams{}
	strict("narrow", &sidecarControlProgramShareNarrowParams{Network: "n", Share: "s"}, narrow)
	if narrow.Network != "n" || narrow.Share != "s" {
		t.Errorf("narrow's params read %+v", narrow)
	}
}

// The remote backend sends every call confirmed with the daemon's params and answers the daemon's JSON as it came,
// pending and then shared; a malformed request is refused before any call, and a Sidecar with no core answers so.
func TestProgramsShareOverDaemon(t *testing.T) {
	program := sidecar.NewId()
	approval := sidecar.NewId()
	calls := []string{}
	approved := false
	unshared := []*sidecar.DaemonProgramUnshareParams{}
	narrowed, audiences := []string{}, []string{}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls = append(calls, name)
		if !confirmed {
			return nil, sidecar.ErrProgramPersonAct
		}
		decoder := json.NewDecoder(bytes.NewReader(params))
		decoder.DisallowUnknownFields()
		switch name {
		case sidecar.DaemonMethodProgramShareReview:
			review := &sidecar.DaemonProgramShareReviewParams{}
			if err := decoder.Decode(review); err != nil {
				return nil, err
			}
			audiences = append(audiences, review.Audience)
			if review.History {
				return nil, sidecar.ErrProgramExportHistoryUnbuilt
			}
			if review.Goal != "" {
				return nil, sidecar.ErrProgramShareGoalUnbuilt
			}
			return &sidecar.ProgramShareReview{ReviewId: "synthetic-review", ProgramId: program, ShareId: "synthetic-share",
				Link: "https://programs-abcdefgh.example.test/synthetic-share", Description: review.Description}, nil
		case sidecar.DaemonMethodProgramShare:
			share := &sidecar.DaemonProgramShareParams{}
			if err := decoder.Decode(share); err != nil {
				return nil, err
			}
			if share.Review != "synthetic-review" {
				return nil, sidecar.ErrProgramShareReviewExpired
			}
			if !approved {
				return &sidecar.ProgramShareResult{State: sidecar.ProgramShareStatePending, ApprovalId: &approval}, nil
			}
			return &sidecar.ProgramShareResult{State: sidecar.ProgramShareStateShared, ShareId: "synthetic-share",
				Link: "https://programs-abcdefgh.example.test/synthetic-share"}, nil
		case sidecar.DaemonMethodProgramUnshare:
			unshare := &sidecar.DaemonProgramUnshareParams{}
			if err := decoder.Decode(unshare); err != nil {
				return nil, err
			}
			unshared = append(unshared, unshare)
			return &sidecar.ProgramUnshareResult{Revoked: []string{"synthetic-share"}}, nil
		case sidecar.DaemonMethodProgramShareNarrow:
			narrow := &sidecar.DaemonProgramShareNarrowParams{}
			if err := decoder.Decode(narrow); err != nil {
				return nil, err
			}
			narrowed = append(narrowed, narrow.Share)
			return &sidecar.ProgramShareNarrowResult{ShareId: narrow.Share, Narrowed: true}, nil
		}
		return nil, errors.New("method not found")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	sheetJson, err := remote.ReviewShare(program.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	sheet := &sidecar.ProgramShareReview{}
	if err := json.Unmarshal([]byte(sheetJson), sheet); err != nil || sheet.ReviewId != "synthetic-review" {
		t.Fatalf("the sheet: %s, %v", sheetJson, err)
	}
	described, err := remote.ReviewShare(program.String(), `{"description":"Folds our sheets."}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(described), sheet); err != nil || sheet.Description != "Folds our sheets." {
		t.Fatalf("the described sheet: %s, %v", described, err)
	}
	for options, want := range map[string]error{
		`{"history":true}`: sidecar.ErrProgramExportHistoryUnbuilt,
		`{"goal":"x"}`:     sidecar.ErrProgramShareGoalUnbuilt,
	} {
		if _, err := remote.ReviewShare(program.String(), options); err == nil || err.Error() != want.Error() {
			t.Errorf("%s kept no code: %v", options, err)
		}
	}
	for _, approvedNow := range []bool{false, true} {
		approved = approvedNow
		resultJson, err := remote.Share(sheet.ReviewId)
		if err != nil {
			t.Fatal(err)
		}
		result := &sidecar.ProgramShareResult{}
		if err := json.Unmarshal([]byte(resultJson), result); err != nil {
			t.Fatal(err)
		}
		if approvedNow && (result.State != sidecar.ProgramShareStateShared || result.Link == "") ||
			!approvedNow && (result.State != sidecar.ProgramShareStatePending || result.ApprovalId == nil || *result.ApprovalId != approval) {
			t.Fatalf("approved %t: %s", approvedNow, resultJson)
		}
	}
	if _, err := remote.Share("another review"); err == nil || err.Error() != sidecar.ErrProgramShareReviewExpired.Error() {
		t.Fatalf("an unknown review kept no code: %v", err)
	}
	if err := remote.Unshare("synthetic-share"); err != nil {
		t.Fatal(err)
	}
	if err := remote.UnshareAll(program.String()); err != nil {
		t.Fatal(err)
	}
	if len(unshared) != 2 || unshared[0].Share != "synthetic-share" || unshared[0].All || unshared[1].Program != program.String() ||
		!unshared[1].All || unshared[1].Share != "" {
		t.Fatalf("the revocations sent: %+v", unshared)
	}
	if err := remote.NarrowShare("synthetic-share"); err != nil || !slices.Equal(narrowed, []string{"synthetic-share"}) {
		t.Fatalf("the share narrowed: %v, %v", narrowed, err)
	}
	audiences = nil
	if _, err := remote.ReviewShare(program.String(), `{"audience":"anyone"}`); err != nil || !slices.Equal(audiences, []string{"anyone"}) {
		t.Fatalf("the audience sent: %v, %v", audiences, err)
	}
	made := len(calls)
	for _, bad := range []func() error{
		func() error { _, err := remote.ReviewShare("not an id", ""); return err },
		func() error { _, err := remote.ReviewShare(program.String(), `{"audience":"x"}`); return err },
		func() error { _, err := remote.Share(""); return err },
		func() error { _, err := remote.ReviewShare(program.String(), `{"who":"anyone"}`); return err },
		func() error { return remote.NarrowShare("") },
		func() error { return remote.Unshare("") },
		func() error { return remote.UnshareAll("not an id") },
	} {
		if err := bad(); !errors.Is(err, errSidecarProgramsRequest) {
			t.Errorf("a malformed request: %v", err)
		}
	}
	if len(calls) != made {
		t.Fatalf("a malformed request reached the daemon: %v", calls)
	}
	bare := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background()})
	if _, err := bare.ReviewShare(program.String(), ""); !errors.Is(err, errSidecarProgramsNoCore) {
		t.Fatalf("no core: %v", err)
	}
}
