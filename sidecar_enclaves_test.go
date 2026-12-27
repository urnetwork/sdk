//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// A paired control backend with no connections. Each operation must name
// the correct network and only a confirmation may change state.
type testEnclaveBackend struct {
	sidecarBackend
	t       *testing.T
	id      sidecar.Id
	guest   sidecar.Id
	member  sidecar.Id
	changes int
	preview func() error
	shape   string
	// what a change comes to
	changeErr error
}

// A fixed synthetic network on the paired backend.
func (self *testEnclaveBackend) network() string {
	return "test-lab"
}

// Exercise the wire shapes directly, including the actual JSON encoding.
func (self *testEnclaveBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.t.Helper()
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var request struct {
		Network string                    `json:"network"`
		Spec    sidecar.EnclaveLaunchSpec `json:"spec"`
		Review  json.RawMessage           `json:"review"`
		Remove  bool                      `json:"remove"`
		Revoke  bool                      `json:"revoke"`
	}
	if err := json.Unmarshal(encoded, &request); err != nil {
		return err
	}
	if request.Network != self.network() {
		self.t.Fatal("incorrect network", method)
	}
	effect := method == "enclave.launch" || method == "enclave.change" || method == "mail.indexer_confirm"
	if effect != confirmed || effect != (request.Review != nil) {
		self.t.Fatal("wrong confirmation or review", method)
	}
	if effect {
		self.changes++
	}
	var answer any
	switch method {
	case "enclave.machines":
		answer = []*sidecar.EnclaveShape{{Provider: "test", ShapeId: "cpu-1", Label: "A1", RegionClaim: "Finland", HourNanoUsd: 6_000_000}}
	case "enclave.indexer_shape":
		answer = map[string]string{"indexer_shape": self.shape}
	case "enclave.list":
		answer = &sidecarEnclaveList{Cards: []*sidecar.EnclaveSummary{{EnclaveId: self.id, Name: "studio", Role: "indexer"}}}
	case "enclave.launch_plan":
		answer = &sidecar.EnclaveLaunchReview{
			EnclaveId: self.id, MemberId: self.member, Name: request.Spec.Name, Role: request.Spec.Role,
			Provider: "cathedral", HourNanoUsd: 6_000_000, ReserveNanoUsd: 4_320_000_000, ReserveMonth: true,
		}
	case "enclave.launch":
		answer = &sidecarEnclaveLaunchResult{EnclaveId: self.id.String()}
	case "enclave.change_plan":
		answer = &sidecar.EnclaveLifecycleReview{
			Target: sidecar.EnclaveLifecycleTarget{EnclaveId: self.id, SidecarId: self.guest, Incarnation: 2},
			Name:   "studio", Remove: request.Remove,
		}
	case "mail.indexer_plan":
		if self.preview != nil {
			if err := self.preview(); err != nil {
				return err
			}
		}
		answer = &sidecar.EnclaveMailboxPlan{
			NetworkId: self.id, MemberId: self.member, MailboxId: self.id, SidecarId: self.guest, Revoke: request.Revoke, DisclosureVersion: 1,
			Consent: sidecar.EnclaveIndexerConsent{EnclaveId: self.id, Provider: "cathedral"},
		}
	case "enclave.change":
		if self.changeErr != nil {
			return self.changeErr
		}
		answer = struct{}{}
	case "mail.indexer_confirm":
		answer = struct{}{}
	default:
		self.t.Fatal("unexpected method", method)
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

// A native SDK wrapper over the synthetic paired network.
func testEnclaveController(t *testing.T) (*SidecarEnclaves, *testEnclaveBackend) {
	t.Helper()
	backend := &testEnclaveBackend{t: t, id: sidecar.NewId(), guest: sidecar.NewId(), member: sidecar.NewId()}
	return newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: backend}), backend
}

// The paired backend with a daemon that also opens sessions of a wrapper's own, on which it answers acts.
type testEnclaveDaemon struct {
	*testEnclaveBackend
	acted   []string
	bounded []string
	opened  int
	closed  int
	silent  chan struct{}
	dialErr error
}

func (self *testEnclaveDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if confirmed {
		self.t.Errorf("%s ran on the session the app's other calls share", method)
	}
	return self.testEnclaveBackend.call(ctx, method, params, confirmed, result)
}

func (self *testEnclaveDaemon) dialOwn(context.Context) (sidecarControlChannel, error) {
	if self.dialErr != nil {
		return nil, self.dialErr
	}
	self.opened++
	return &testEnclaveSession{daemon: self}, nil
}

type testEnclaveSession struct {
	daemon *testEnclaveDaemon
}

func (self *testEnclaveSession) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.daemon.acted = append(self.daemon.acted, method)
	if _, bounded := ctx.Deadline(); bounded {
		self.daemon.bounded = append(self.daemon.bounded, method)
	}
	if self.daemon.silent != nil {
		close(self.daemon.silent)
		<-ctx.Done()
		return ctx.Err()
	}
	return self.daemon.testEnclaveBackend.call(ctx, method, params, confirmed, result)
}

func (self *testEnclaveSession) close() { self.daemon.closed++ }

// A create and a removal wait for a person's approval, given on whichever device they have, for as long as it stands: the
// daemon goes on with them, so the app sets them no bound, holds none of its other calls up meanwhile, and gives them up
// only as it closes (TIER-1).
func TestSidecarEnclavesActWaitsForApproval(t *testing.T) {
	_, backend := testEnclaveController(t)
	daemon := &testEnclaveDaemon{testEnclaveBackend: backend}
	ctx, closeApp := context.WithCancel(t.Context())
	defer closeApp()
	controller := newSidecarEnclaves(&sidecarComputeArgs{ctx: ctx, remote: daemon})
	planned := func() string {
		t.Helper()
		plan, err := controller.LaunchPlan(`{"name":"studio","role":"indexer","shape":"cpu-1","provider":"cathedral"}`)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	if _, err := controller.Create(planned()); err != nil {
		t.Fatal(err)
	}
	review, err := controller.ChangePlan(backend.id.String(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.Delete(review); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(daemon.acted, []string{"enclave.launch", "enclave.change"}) || daemon.opened != 2 || daemon.closed != 2 {
		t.Fatalf("the acts %v opened %d sessions of their own and closed %d", daemon.acted, daemon.opened, daemon.closed)
	}
	if 0 < len(daemon.bounded) {
		t.Fatalf("the app gives %v up while the approval stands", daemon.bounded)
	}

	plan := planned()
	daemon.dialErr = errors.New("no socket")
	if _, err := controller.Create(plan); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a daemon that is gone answered %v", err)
	}
	daemon.dialErr, daemon.silent = nil, make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		_, err := controller.Create(plan)
		ended <- err
	}()
	<-daemon.silent
	closeApp()
	if err := <-ended; err == nil {
		t.Fatal("a create that the app's close ended read as done")
	}
	if daemon.opened != 3 || daemon.closed != 3 {
		t.Fatalf("%d sessions opened and %d closed", daemon.opened, daemon.closed)
	}
}

// A missing or unknown daemon answer never presents an app-selected default.
func TestSidecarEnclavesIndexerShape(t *testing.T) {
	controller, backend := testEnclaveController(t)
	for _, shape := range []string{"cpu-1", "cpu-2s", "", "cpu-2"} {
		backend.shape = shape
		actual, err := controller.IndexerShape()
		if shape == "cpu-1" || shape == "cpu-2s" {
			if err != nil || actual != shape {
				t.Fatal("wrong verified shape", actual, err)
			}
		} else if !errors.Is(err, sidecar.ErrEnclaveIndexerUnavailable) || actual != "" {
			t.Fatal("unverified room", actual, err)
		}
	}
	if backend.changes != 0 {
		t.Fatal("a preview performed a launch")
	}
}

// An indexer's 30-day quote survives the JSON trip. Neither action can
// substitute its counterpart and the SDK cannot switch the network.
func TestSidecarEnclavesJsonRoundTrips(t *testing.T) {
	controller, backend := testEnclaveController(t)
	cards, err := controller.List()
	if err != nil || !strings.Contains(cards, "studio") {
		t.Fatal(cards, err)
	}
	plan, err := controller.LaunchPlan(`{"name":"studio","role":"indexer","shape":"cpu-1","provider":"cathedral"}`)
	if err != nil || !strings.Contains(plan, "4320000000") {
		t.Fatal(plan, err)
	}
	if _, err := controller.Start(plan); !errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		t.Fatal("start used create review", err)
	}
	if _, err := controller.Create(strings.Replace(plan, "test-lab", "other", 1)); !errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		t.Fatal("different network", err)
	}
	if _, err := controller.Create(plan); err != nil || backend.changes != 1 {
		t.Fatal("confirmed create", err)
	}
	start, err := controller.LaunchPlan(`{"name":"studio","start_id":"` + backend.id.String() + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Start(start); err != nil || backend.changes != 2 {
		t.Fatal("confirmed start", err)
	}
	stop, err := controller.ChangePlan(backend.id.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.Delete(stop); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) {
		t.Fatal("stop became removal", err)
	}
	if err := controller.Stop(stop); err != nil || backend.changes != 3 {
		t.Fatal("confirmed stop", err)
	}
	removal, err := controller.ChangePlan(backend.id.String(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.Delete(removal); err != nil || backend.changes != 4 {
		t.Fatal("confirmed removal", err)
	}
}

// A grant is the member's act. Neither a missing review, a concurrent
// different review nor replay of the button can send a confirmation.
func TestSidecarEnclavesGrantMailboxNeedsConfirmation(t *testing.T) {
	controller, backend := testEnclaveController(t)
	requireRefusal := func() {
		t.Helper()
		if err := controller.GrantMailbox(true); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) {
			t.Fatal("unreviewed grant", err)
		}
	}
	requireRefusal()
	if _, err := controller.MailboxPlan(true); err != nil {
		t.Fatal(err)
	}
	backend.guest = sidecar.NewId()
	if _, err := controller.MailboxPlan(true); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) {
		t.Fatal("changed reader", err)
	}
	requireRefusal()
	for _, on := range []bool{true, false} {
		if _, err := controller.MailboxPlan(on); err != nil {
			t.Fatal(err)
		}
		if err := controller.GrantMailbox(on); err != nil {
			t.Fatal(err)
		}
		requireRefusal()
	}
	if backend.changes != 2 {
		t.Fatal("wrong effect count", backend.changes)
	}
}

// Missing hosts and canceled owners publish no action.
func TestSidecarEnclavesNoHost(t *testing.T) {
	bare := newSidecarEnclaves(&sidecarComputeArgs{})
	if _, err := bare.List(); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatal("bare controller", err)
	}
	controller, backend := testEnclaveController(t)
	if _, err := controller.LaunchPlan(`{"name":"studio","approval":"yes"}`); !errors.Is(err, sidecar.ErrEnclaveSettingsInvalid) {
		t.Fatal("unknown launch field", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	controller.args.ctx = ctx
	cancel()
	if _, err := controller.List(); !errors.Is(err, context.Canceled) || backend.changes != 0 {
		t.Fatal("closed owner", err)
	}
}

// A failed replacement preview must leave no earlier confirmation armed.
func TestSidecarEnclavesGrantMailboxAfterFailedPreview(t *testing.T) {
	controller, backend := testEnclaveController(t)
	if _, err := controller.MailboxPlan(true); err != nil {
		t.Fatal(err)
	}
	backend.preview = func() error { return context.Canceled }
	if _, err := controller.MailboxPlan(true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := controller.GrantMailbox(true); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) || backend.changes != 0 {
		t.Fatal("confirmed a saved plan after a failed preview", backend.changes, err)
	}
}

// Simulate a second app sheet opening while the first backend call is in
// flight. No goroutine scheduling or real provider is needed.
func TestSidecarEnclavesGrantMailboxOverlappingPreviews(t *testing.T) {
	controller, backend := testEnclaveController(t)
	var innerErr error
	backend.preview = func() error {
		backend.preview = nil
		_, innerErr = controller.MailboxPlan(false)
		return nil
	}
	_, outerErr := controller.MailboxPlan(true)
	if !errors.Is(innerErr, sidecar.ErrEnclaveSettingsConflict) || !errors.Is(outerErr, sidecar.ErrEnclaveSettingsConflict) {
		t.Fatal("overlapping reviews were not both refused", innerErr, outerErr)
	}
	if err := controller.GrantMailbox(false); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) || backend.changes != 0 {
		t.Fatal(backend.changes, err)
	}
	if _, err := controller.MailboxPlan(true); err != nil {
		t.Fatal(err)
	}
	if err := controller.GrantMailbox(true); err != nil || backend.changes != 1 {
		t.Fatal(backend.changes, err)
	}
}

// A paired catalog read has no confirmation or approval. Neither a
// legacy preview nor a reconstructed create with no seller may launch.
func TestSidecarEnclavesHolderChoice(t *testing.T) {
	controller, backend := testEnclaveController(t)
	text, err := controller.Machines()
	if err != nil || !strings.Contains(text, `"hour_nano_usd":6000000`) || !strings.Contains(text, `"region_claim":"Finland"`) {
		t.Fatal(text, err)
	}
	if _, err := controller.LaunchPlan(`{"name":"studio","role":"indexer","shape":"cpu-1"}`); !errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		t.Fatal("old implicit offer", err)
	}
	plan, err := controller.LaunchPlan(`{"name":"studio","provider":"cathedral","role":"indexer","shape":"cpu-1"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"", "replacement"} {
		changed := strings.Replace(plan, `"provider":"cathedral"`, `"provider":"`+provider+`"`, 1)
		if _, err := controller.Create(changed); !errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
			t.Fatal("seller switched", provider, err)
		}
	}
	if backend.changes != 0 {
		t.Fatal("reached approval on read or forged choice")
	}
}

// A session of the daemon, which answers its calls one after another.
type testEnclaveActChannel struct {
	daemon *testEnclaveActDaemon
	closed atomic.Bool
}

// A daemon that does what it was asked once the person approved it, which the app says
// on whatever session it has free.
type testEnclaveActDaemon struct {
	id       sidecar.Id
	approved chan struct{}
	asked    chan string
	sessions atomic.Int32
}

func (self *testEnclaveActDaemon) dial(ctx context.Context) (sidecarControlChannel, error) {
	self.sessions.Add(1)
	return &testEnclaveActChannel{daemon: self}, nil
}

func (self *testEnclaveActChannel) close() { self.closed.Store(true) }

func (self *testEnclaveActChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if self.closed.Load() {
		return errors.New("the session is closed")
	}
	if method == "approve" {
		close(self.daemon.approved)
		return nil
	}
	if !confirmed {
		return errors.New("nobody confirmed it")
	}
	self.daemon.asked <- method
	select {
	case <-self.daemon.approved:
	case <-ctx.Done():
		return ctx.Err()
	}
	if launch, ok := result.(*sidecarEnclaveLaunchResult); ok {
		launch.EnclaveId = self.daemon.id.String()
	}
	return nil
}

// What a person confirmed waits for their approval, which the same app sends meanwhile:
// longer than any other call may take, and without holding up one.
func TestSidecarEnclavesActWhileTheAppApproves(t *testing.T) {
	id := sidecar.NewId()
	launch, err := json.Marshal(&sidecarEnclaveLaunch{
		Spec:   sidecar.EnclaveLaunchSpec{Name: "studio", Provider: "cathedral", Shape: "cpu-1", Role: "agents"},
		Review: &sidecar.EnclaveLaunchReview{EnclaveId: id, Name: "studio", Provider: "cathedral"},
	})
	if err != nil {
		t.Fatal(err)
	}
	removal, err := json.Marshal(&sidecar.EnclaveLifecycleReview{
		Target: sidecar.EnclaveLifecycleTarget{EnclaveId: id, SidecarId: sidecar.NewId(), Incarnation: 1}, Name: "studio", Remove: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	version := testHeldVersion()
	held := &sidecar.HarnessReleaseList{Name: "studio", EnclaveId: id, GuestId: sidecar.NewId(), Incarnation: 1, Version: 1, Held: []*sidecar.HarnessHeldVersion{&version}}
	for method, act := range map[string]func(enclaves *SidecarEnclaves) error{
		"enclave.launch": func(enclaves *SidecarEnclaves) error {
			_, err := enclaves.Create(string(launch))
			return err
		},
		"enclave.change": func(enclaves *SidecarEnclaves) error { return enclaves.Delete(string(removal)) },
		"enclave.egress": func(enclaves *SidecarEnclaves) error {
			enclaves.egress.name, enclaves.egress.choice, enclaves.egress.review = "studio", "direct", &sidecar.EnclaveEgressReview{}
			return enclaves.Egress("studio", "direct")
		},
		"enclave.keeper": func(enclaves *SidecarEnclaves) error {
			enclaves.keeper.name, enclaves.keeper.choice, enclaves.keeper.review = "studio", id.String(), &sidecar.EnclaveKeeperReview{}
			return enclaves.Keeper("studio", id.String())
		},
		"enclave.release": func(enclaves *SidecarEnclaves) error {
			enclaves.held.name, enclaves.held.review = "studio", held
			return enclaves.Release("studio", `["`+held.Held[0].Ref+`"]`)
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			daemon := &testEnclaveActDaemon{id: id, approved: make(chan struct{}), asked: make(chan string, 1)}
			settings := defaultSidecarRemoteSettings()
			remote := newSidecarRemoteBackend(t.Context(), daemon.dial, settings, nil, nil)
			enclaves := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: remote})
			ended := make(chan error, 1)
			go func() { ended <- act(enclaves) }()
			if asked := <-daemon.asked; asked != method {
				t.Fatalf("asked for %s, not %s", asked, method)
			}
			// a person who reads first takes longer than a call may
			time.Sleep(4 * settings.CallTimeout)
			synctest.Wait()
			select {
			case err := <-ended:
				t.Fatalf("%s ended before the person answered: %v", method, err)
			default:
			}
			if err := remote.call(t.Context(), "approve", nil, true, nil); err != nil {
				t.Fatalf("%s: the approval doesn't get through: %v", method, err)
			}
			if err := <-ended; err != nil || daemon.sessions.Load() != 2 {
				t.Fatalf("%s over %d sessions: %v", method, daemon.sessions.Load(), err)
			}
		})
	}
}

// The app's own core gets the shipped provisioning source. Its launcher stands before the device joins a network, so that
// the look-ups of its kinds do too, and offers no machine to a device that is in none (DESIGN-COMPUTE §11.7's "The device's
// source").
func TestSidecarEnclaveSourceIsAssignedAndClosed(t *testing.T) {
	assigned := false
	local := newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			assigned = settings.Enclave.Client.Provision != nil
			settings.ApiUrl, settings.PlatformUrl = "http://127.0.0.1:1", "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	if !assigned {
		t.Fatal("the sdk gives its core no enclave source")
	}
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	launch, err := local.Core().EnclaveLauncher()
	if err != nil {
		t.Fatalf("a device's launcher: %v", err)
	}
	if machines, err := launch.Machines(t.Context()); err == nil || len(machines) != 0 {
		t.Fatalf("a device in no network is offered %d machines, %v", len(machines), err)
	}
	if answer := local.Core().EnclaveProvider(); answer.None || !answer.Templates || answer.Imports {
		t.Fatalf("the app is told %+v", answer)
	}
}
