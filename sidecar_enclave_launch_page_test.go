//go:build !ios_extension && !sidecar_http && ((js && sidecar_page) || (sidecar_testhooks && linux && !android && !sdk_mobile_bind))

package sdk

// Starting an enclave from ur.io, over machines that are not real. No start leaves these
// tests. The rules of the form are tested with the apps' sheet
// (sidecar_compute_plans_launch_test.go): these are what the page does by itself.

import (
	"cmp"
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
)

// The view's goroutine and the test share the page's one thread, and the test looks only
// once the view settled.
type testEnclaveLaunchPage struct {
	availableNanoUsd int64
	tiersNeeded      bool
	accepted         chan struct{}
	launchErr        error
	rows             []sidecarComputeEnclave
	// the hour of what the device would start, where it isn't the chosen seller's
	planHourNanoUsd int64
	reads           int
	planned         []sidecarComputeLaunchSpec
	launched        []any
}

func (self *testEnclaveLaunchPage) current() bool { return true }

func (self *testEnclaveLaunchPage) askModelTiers(ctx context.Context) error {
	if self.tiersNeeded {
		return errSidecarModelTiersNeeded
	}
	return nil
}

func (self *testEnclaveLaunchPage) waitModelTiers(ctx context.Context) (bool, error) {
	select {
	case <-self.accepted:
		self.tiersNeeded = false
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (self *testEnclaveLaunchPage) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	self.reads += 1
	return &sidecarComputeCatalog{
		networkPlan: "team",
		sellers:     []sidecarComputeSeller{{shape: "cpu-1", provider: "tee-a", hourNanoUsd: 6_000_000, reserveNanoUsd: 4_320_000_000}},
		shapeMonths: []sidecarComputeShapeMonth{{shape: "cpu-1", monthNanoUsd: 4_380_000_000}},
	}, nil
}

func (self *testEnclaveLaunchPage) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	return &sidecarComputeAmounts{availableNanoUsd: self.availableNanoUsd}, nil
}

func (self *testEnclaveLaunchPage) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	return self.rows, nil
}

func (self *testEnclaveLaunchPage) indexerShape(ctx context.Context) (string, error) {
	return "cpu-1", nil
}

func (self *testEnclaveLaunchPage) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	return []sidecarComputeMachine{{shape: "cpu-1", provider: "tee-a", hourNanoUsd: 6_000_000, label: "AP", regionClaim: "Finland"}}, nil
}

func (self *testEnclaveLaunchPage) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	return nil
}

func (self *testEnclaveLaunchPage) cloudsWait() bool { return false }

func (self *testEnclaveLaunchPage) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	self.planned = append(self.planned, spec)
	terms := &sidecarComputeLaunchTerms{
		enclaveId: "enclave-a", name: spec.name, incarnation: 1, shape: spec.shape, role: spec.role, provider: spec.provider,
		label: "AP", regionClaim: "Finland", egress: "auto", hourNanoUsd: cmp.Or(self.planHourNanoUsd, 6_000_000), reserveMonth: spec.reserve, disclosureVersion: 3,
	}
	if spec.reserve {
		terms.reserveNanoUsd = 4_320_000_000
	}
	return &sidecarComputeLaunchPlan{terms: terms, origin: len(self.planned)}, nil
}

func (self *testEnclaveLaunchPage) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	self.launched = append(self.launched, plan.origin)
	return self.launchErr
}

// The form of an enclave for agents with the only seller chosen, once it was read.
func openTestEnclaveLaunchPage(t *testing.T, ctx context.Context, source *testEnclaveLaunchPage, reserve bool) *SidecarEnclaveLaunchViewController {
	t.Helper()
	view := newSidecarEnclaveLaunchViewController(ctx, source, defaultSidecarViewSettings())
	t.Cleanup(view.Close)
	view.Start()
	view.Open(SidecarComputeSheetTask)
	view.SetEnclaveName("studio")
	sidecarViewSettle()
	view.ChooseSeller("tee-a")
	view.SetReserve(reserve)
	sidecarViewSettle()
	return view
}

func proceedTestEnclaveLaunchPage(t *testing.T, view *SidecarEnclaveLaunchViewController, act string) *SidecarEnclaveLaunchSnapshot {
	t.Helper()
	snapshot := view.GetSnapshot()
	if snapshot.Button.Act != act || snapshot.Button.State != SidecarComputeButtonReady {
		t.Fatalf("the button is %+v, and not ready to %s", snapshot.Button, act)
	}
	view.Proceed(snapshot.Button.OfferId)
	sidecarViewSettle()
	return view.GetSnapshot()
}

func TestSidecarEnclaveLaunchPageStartsWhatWasReviewedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
		snapshot := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		connect.AssertEqual(t, snapshot.Launch.Terms.Name, "studio")
		connect.AssertEqual(t, len(source.launched), 0)
		offerId := snapshot.Button.OfferId
		view.Proceed(offerId)
		view.Proceed(offerId)
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().Launch.State, SidecarComputeLaunchStarted)
		connect.AssertEqual(t, source.launched, []any{1})
	})
}

// A balance without the month opens no payment here: the page shows its plans, and the
// choice is as it was once they closed.
func TestSidecarEnclaveLaunchPageWaitsForTheMonthToBePaid(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 1_000_000_000}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, true)
		snapshot := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		if snapshot.Launch.Terms != nil {
			snapshot = proceedTestEnclaveLaunchPage(t, view, SidecarComputeActStart)
		}
		connect.AssertEqual(t, snapshot.Launch.State, SidecarComputeLaunchUnfunded)
		connect.AssertEqual(t, len(source.launched), 0)

		reads := source.reads
		source.availableNanoUsd = 50_000_000_000
		view.Refresh()
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, source.reads, reads+1)
		connect.AssertEqual(t, []any{snapshot.Launch.State, snapshot.Launch.Name, snapshot.Launch.Provider, snapshot.Launch.Reserve}, []any{SidecarComputeLaunchChoosing, "studio", "tee-a", true})
		// and what is paid is reviewed before it starts
		snapshot = proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		connect.AssertEqual(t, snapshot.Launch.Terms.ReserveNanoUsd, int64(4_320_000_000))
		connect.AssertEqual(t, len(source.launched), 0)
	})
}

// An offer from before a change starts nothing.
func TestSidecarEnclaveLaunchPageRefusesAnOfferThatWasChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
		offerId := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview).Button.OfferId
		view.SetReserve(true)
		view.Proceed(offerId)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Launch.State, snapshot.Launch.ErrorId}, []any{SidecarComputeLaunchChoosing, SidecarComputeErrorTermsChanged})
		connect.AssertEqual(t, len(source.launched), 0)
	})
}

// The passkey's sheet was closed: nothing was started, no error is shown, and the choice is
// there to be reviewed again.
func TestSidecarEnclaveLaunchPageWithoutThePasskey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000, launchErr: &sidecarComputeActError{refused: true}}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
		proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		snapshot := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActStart)
		connect.AssertEqual(t, []any{snapshot.Launch.State, snapshot.Launch.ErrorId, snapshot.Launch.Name}, []any{SidecarComputeLaunchChoosing, SidecarComputeErrorNone, "studio"})
		connect.AssertEqual(t, []any{snapshot.Button.Act, snapshot.Button.State}, []any{SidecarComputeActReview, SidecarComputeButtonReady})
		connect.AssertEqual(t, len(source.launched), 1)
	})
}

// The answer of a start was lost. Only its own enclave, on its way or running, shows it as
// started: no other one, no earlier machine of its own, and none that failed.
func TestSidecarEnclaveLaunchPageLostAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			name    string
			row     sidecarComputeEnclave
			errorId string
		}{
			{"on its way", sidecarComputeEnclave{enclaveId: "enclave-a", incarnation: 1, state: "creating"}, SidecarComputeErrorNone},
			{"running", sidecarComputeEnclave{enclaveId: "enclave-a", incarnation: 1, state: "running"}, SidecarComputeErrorNone},
			{"failed", sidecarComputeEnclave{enclaveId: "enclave-a", incarnation: 1, state: "failed"}, SidecarComputeErrorFailed},
			{"stopped", sidecarComputeEnclave{enclaveId: "enclave-a", incarnation: 1, state: "stopped"}, SidecarComputeErrorUnanswered},
			{"an earlier machine", sidecarComputeEnclave{enclaveId: "enclave-a", incarnation: 0, state: "running"}, SidecarComputeErrorUnanswered},
			{"another enclave", sidecarComputeEnclave{enclaveId: "enclave-b", incarnation: 1, state: "running"}, SidecarComputeErrorUnanswered},
		} {
			source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000, launchErr: errors.New("connection reset")}
			view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
			proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
			source.rows = []sidecarComputeEnclave{test.row}
			launch := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActStart).Launch
			if started := launch.State == SidecarComputeLaunchStarted; launch.ErrorId != test.errorId || started != (test.errorId == SidecarComputeErrorNone) {
				t.Errorf("%s: %s, %q", test.name, launch.State, launch.ErrorId)
			}
			connect.AssertEqual(t, len(source.launched), 1)
			view.Close()
		}
	})
}

// What the device would start isn't what was chosen: no button starts it.
func TestSidecarEnclaveLaunchPageStartsNoOtherTerms(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000, planHourNanoUsd: 6_000_001}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
		snapshot := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		connect.AssertEqual(t, []any{snapshot.Launch.Terms == nil, snapshot.Launch.ErrorId, snapshot.Button.Act}, []any{true, SidecarComputeErrorTermsChanged, SidecarComputeActReview})
		connect.AssertEqual(t, len(source.launched), 0)
	})
}

// The page of the privacy tiers comes before the review, and what was pressed goes on once
// it is accepted.
func TestSidecarEnclaveLaunchPageWaitsForTheTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testEnclaveLaunchPage{availableNanoUsd: 50_000_000_000, tiersNeeded: true, accepted: make(chan struct{})}
		view := openTestEnclaveLaunchPage(t, ownerCtx, source, false)
		snapshot := proceedTestEnclaveLaunchPage(t, view, SidecarComputeActReview)
		connect.AssertEqual(t, []any{snapshot.Launch.NeedsTiers, len(source.planned)}, []any{true, 0})
		close(source.accepted)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Launch.NeedsTiers, len(source.planned), len(source.launched)}, []any{false, 1, 0})
	})
}

func TestSidecarEnclaveLaunchPageOpensOnlyWhatStartsAnEnclave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarEnclaveLaunchViewController(ownerCtx, &testEnclaveLaunchPage{}, defaultSidecarViewSettings())
		t.Cleanup(view.Close)
		view.Start()
		view.Open(SidecarComputeSheetPlans)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Sheet, snapshot.Launch == nil}, []any{"", true})
	})
}
