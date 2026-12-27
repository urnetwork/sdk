//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !sidecar_page && !ios_extension

package sdk

// The two cloud price comparisons through both backends over one synthetic reader: a desktop app on `ur daemon` gets
// the rows and the ids an app with its own core gets (owner decision 1100).

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Synthetic prices, and the questions they were asked with.
type testCloudPrices struct {
	regions   []sidecar.CloudRegionOffer
	offers    []sidecar.CloudEnclaveOffer
	err       error
	questions chan sidecar.CloudPlanArgs
}

func (self *testCloudPrices) Regions(ctx context.Context, question sidecar.CloudPlanArgs) ([]sidecar.CloudRegionOffer, error) {
	self.questions <- question
	return self.regions, self.err
}

func (self *testCloudPrices) EnclaveOffers(ctx context.Context, request sidecar.CloudPlanArgs) ([]sidecar.CloudEnclaveOffer, error) {
	self.questions <- request
	return self.offers, self.err
}

// The question of the read that ended last.
func (self *testCloudPrices) asked(t *testing.T) sidecar.CloudPlanArgs {
	t.Helper()
	select {
	case question := <-self.questions:
		return question
	default:
		t.Fatal("the reader was asked nothing")
		return sidecar.CloudPlanArgs{}
	}
}

func TestSidecarCloudComparisonsAlikeOnBothBackends(t *testing.T) {
	prices := &testCloudPrices{
		regions: []sidecar.CloudRegionOffer{
			{Region: "us-east-2", HourNanoUsd: 23_000_000, RoundTripMicros: 50_001, Label: sidecar.ComputeLabelAp, Holder: "AWS", Disclosure: "synthetic"},
			{Region: "eu-west-1", HourNanoUsd: 25_200_000, RoundTripMicros: 50_000, Label: sidecar.ComputeLabelAp, Holder: "AWS", Disclosure: "synthetic", Preferred: true},
		},
		offers: []sidecar.CloudEnclaveOffer{
			{Cloud: sidecar.CloudGcp, Region: "us-central1", Shape: "cpu-2", Label: sidecar.ComputeLabelAp, Holder: "Google", Disclosure: "synthetic", HourNanoUsd: 2_100},
		},
		questions: make(chan sidecar.CloudPlanArgs, 1),
	}
	local := newTestEnrolledSidecar(t)
	remote, backend := newTestDaemonPair(t, local.Core(), sidecar.DaemonCloudMethods(&sidecar.DaemonCloudBackends{
		Comparisons:  func(*sidecar.Sidecar) (sidecar.DaemonCloudComparisons, error) { return prices, nil },
		UnderHarness: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	}))
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	const gib = int64(1) << 30
	// each comparison: how an app asks for it, what the reader must be asked, and its rows
	for name, compare := range map[string]struct {
		spec     *SidecarCloudSpec
		ask      func(setup *SidecarCloudSetup, spec *SidecarCloudSpec, callback SidecarBytesCallback)
		direct   func(visit *sidecarCloudVisit, question sidecar.CloudPlanArgs) ([]byte, error)
		question sidecar.CloudPlanArgs
	}{
		"regions": {
			spec: &SidecarCloudSpec{Cloud: sidecar.CloudAws, Kind: sidecar.CloudKindAgentsEnclave, Size: "cpu-2", DiskByteCount: 20 * gib},
			ask: func(setup *SidecarCloudSetup, spec *SidecarCloudSpec, callback SidecarBytesCallback) {
				setup.Regions(spec, callback)
			},
			direct: func(visit *sidecarCloudVisit, question sidecar.CloudPlanArgs) ([]byte, error) {
				rows, err := visit.Regions(t.Context(), question)
				return sidecarCloudRows(visit, rows, err)
			},
			question: sidecar.CloudPlanArgs{Cloud: sidecar.CloudAws, Kind: sidecar.CloudKindAgentsEnclave, Shape: "cpu-2", DataDiskGiB: 20},
		},
		"enclave offers": {
			spec: &SidecarCloudSpec{Kind: sidecar.CloudKindIndexerEnclave, Size: "cpu-2", DiskByteCount: 20 * gib},
			ask: func(setup *SidecarCloudSetup, spec *SidecarCloudSpec, callback SidecarBytesCallback) {
				setup.EnclaveOffers(spec, callback)
			},
			direct: func(visit *sidecarCloudVisit, question sidecar.CloudPlanArgs) ([]byte, error) {
				rows, err := visit.EnclaveOffers(t.Context(), question)
				return sidecarCloudRows(visit, rows, err)
			},
			question: sidecar.CloudPlanArgs{Kind: sidecar.CloudKindIndexerEnclave, Shape: "cpu-2", DataDiskGiB: 20},
		},
	} {
		// in this process: the same reader with no socket between
		visit := &sidecarCloudVisit{sidecarCloudComparisons: prices, current: func() bool { return true }}
		inProcess, err := compare.direct(visit, compare.question)
		if err != nil || len(inProcess) == 0 {
			t.Fatalf("%s in this process: %s, %v", name, inProcess, err)
		}
		prices.asked(t)
		ask := func() *SidecarBytes {
			callback, answer := testCloudCallback[*SidecarBytes](t)
			compare.ask(remote.CloudSetup(), compare.spec, callback)
			reply, err := answer()
			if err != nil || reply == nil {
				t.Fatalf("%s through the daemon: %+v, %v", name, reply, err)
			}
			return reply
		}
		if reply := ask(); !reply.Ok || string(reply.Data) != string(inProcess) {
			t.Errorf("%s through the daemon: %+v %s, in this process %s", name, reply, reply.Data, inProcess)
		}
		if question := prices.asked(t); question.Cloud != compare.question.Cloud || question.Kind != compare.question.Kind ||
			question.Shape != compare.question.Shape || question.DataDiskGiB != compare.question.DataDiskGiB || question.Region != "" {
			t.Errorf("%s asked the daemon's wizard for %+v", name, question)
		}
		prices.err = sidecar.ErrCloudEnclaveEvidence
		if reply := ask(); reply.Ok || reply.Code != sidecar.CloudCodeNotOffered || len(reply.Data) != 0 || reply.Message == "" {
			t.Errorf("%s with a missing proof: %+v", name, reply)
		}
		prices.err = nil
		prices.asked(t)
	}
}

// What a daemon refuses in either comparison, by the id a screen shows. No refused one falls back to this process.
func TestSidecarCloudComparisonsRefusedByTheDaemon(t *testing.T) {
	for _, refusal := range []struct {
		err  error
		code string
	}{
		{err: &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}, code: SidecarErrorUnsupported},
		{err: &sidecarControlError{Message: sidecar.ErrDaemonCloudPersonOnly.Error()}, code: sidecar.CloudCodeNotOffered},
	} {
		calls := make(chan string, 2)
		remote := newTestCloudDaemon(func(method string, _ json.RawMessage, confirmed bool) (any, error) {
			if !confirmed {
				t.Errorf("%s is not the person's own ask", method)
			}
			calls <- method
			return nil, refusal.err
		})
		setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: remote}, newTestEnrolledSidecar(t))
		for method, ask := range map[string]func(callback SidecarBytesCallback){
			sidecar.DaemonMethodCloudRegions: func(callback SidecarBytesCallback) {
				setup.Regions(&SidecarCloudSpec{Cloud: sidecar.CloudAws, Kind: sidecar.CloudKindAgentsEnclave, Size: "cpu-2"}, callback)
			},
			sidecar.DaemonMethodCloudEnclaveOffers: func(callback SidecarBytesCallback) {
				setup.EnclaveOffers(&SidecarCloudSpec{Kind: sidecar.CloudKindAgentsEnclave, Size: "cpu-2"}, callback)
			},
		} {
			callback, answer := testCloudCallback[*SidecarBytes](t)
			ask(callback)
			reply, err := answer()
			if err != nil || reply == nil || reply.Ok || reply.Code != refusal.code || len(reply.Data) != 0 || reply.Message == "" {
				t.Errorf("%s refused with %v: %+v, %v", method, refusal.err, reply, err)
			}
			if called := <-calls; called != method {
				t.Errorf("%s called %s", method, called)
			}
		}
	}
}

// The cloud setup's region step and the start sheet compare through the app's daemon as they do in this process. The
// region step shows an older daemon's refusal by its id, and the sheet waits for a tap before it asks a daemon.
func TestSidecarCloudPagesCompareThroughTheDaemon(t *testing.T) {
	prices := &testCloudPrices{
		regions:   []sidecar.CloudRegionOffer{{Region: "eu-west-1", HourNanoUsd: 25_200_000, RoundTripMicros: 50_000, Preferred: true}},
		offers:    []sidecar.CloudEnclaveOffer{{Cloud: sidecar.CloudGcp, Region: "us-central1", Shape: "cpu-2", HourNanoUsd: 2_100}},
		questions: make(chan sidecar.CloudPlanArgs, 1),
	}
	remote, backend := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), sidecar.DaemonCloudMethods(&sidecar.DaemonCloudBackends{
		Comparisons:  func(*sidecar.Sidecar) (sidecar.DaemonCloudComparisons, error) { return prices, nil },
		UnderHarness: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	}))
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	choice := SidecarCloudChoice{CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindAgentsEnclave, SizeId: "cpu-2", DiskGib: 20}
	source := &sidecarCloudCoreSource{owner: remote}
	if !source.compares(choice) {
		t.Fatal("the page offers no comparison through a daemon")
	}
	regions, err := source.regions(t.Context(), choice, nil)
	if err != nil || len(regions) != 1 || regions[0].Id != "eu-west-1" || regions[0].HourNanoUsd != 25_200_000 || !regions[0].Preferred {
		t.Fatalf("the regions through the daemon: %+v, %v", regions, err)
	}
	if question := prices.asked(t); question.Cloud != sidecar.CloudAws || question.Shape != "cpu-2" || question.DataDiskGiB != 20 {
		t.Errorf("the daemon was asked for %+v", question)
	}
	sheet := newSidecarComputePlansCoreSource(remote, nil)
	if offers := sheet.clouds(t.Context(), sidecarComputeRoleTask, "cpu-2"); !sheet.cloudsWait() || len(offers) != 1 || offers[0].hourNanoUsd != 2_100 {
		t.Errorf("the sheet's offers through the daemon: %+v", offers)
	}
	if question := prices.asked(t); question.Kind != sidecar.CloudKindAgentsEnclave || question.Shape != "cpu-2" {
		t.Errorf("the daemon was asked for %+v", question)
	}
	if newSidecarComputePlansCoreSource(newTestEnrolledSidecar(t), nil).cloudsWait() {
		t.Error("an app with its own core waits for a tap to compare")
	}

	older, _ := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		return nil, &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
	var unread *sidecarReadError
	if _, err := older.regions(t.Context(), choice, nil); !errors.As(err, &unread) || unread.state != SidecarReadUnavailable || unread.id != SidecarErrorUnsupported {
		t.Errorf("an older daemon's regions: %v", err)
	}
}
