//go:build !ios_extension && !js

package sdk

// The cloud setup's own behavior over a scripted daemon (sidecar_cloud_setup.go): a create waits out the person's
// admission card and resumes the stack it began, every act goes confirmed and every read not, a refusal keeps its code,
// a sign-in hands on the account alone, and the plans Create takes lapse and are bounded. The daemon's own methods and
// a real daemon are sidecar_cloud_setup_daemon_test.go's.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A daemon answering the cloud methods from handle, recording each call.
type testCloudDaemon struct {
	*testComputeDaemon
	handle func(method string, params json.RawMessage, confirmed bool) (any, error)
}

func newTestCloudDaemon(handle func(method string, params json.RawMessage, confirmed bool) (any, error)) *testCloudDaemon {
	return &testCloudDaemon{testComputeDaemon: newTestComputeDaemon(nil), handle: handle}
}

func (self *testCloudDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, testComputeDaemonCall{method: method, confirmed: confirmed, params: paramsJson})
	}()
	reply, err := self.handle(method, paramsJson, confirmed)
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		return refusal
	}
	if err != nil {
		return &sidecarControlError{Code: -32000, Message: err.Error()}
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(replyJson, result)
}

// The methods called, in order.
func (self *testCloudDaemon) methods() []string {
	methods := []string{}
	for _, call := range self.taken() {
		methods = append(methods, call.method)
	}
	return methods
}

// A callback whose answer a test waits for.
func testCloudCallback[T any](t *testing.T) (connect.ApiCallback[T], func() (T, error)) {
	type answer struct {
		result T
		err    error
	}
	answers := make(chan answer, 1)
	callback := connect.NewApiCallback[T](func(result T, err error) {
		answers <- answer{result: result, err: err}
	})
	return callback, func() (T, error) {
		t.Helper()
		select {
		case answered := <-answers:
			return answered.result, answered.err
		case <-time.After(testSidecarTimeout):
			t.Fatal("the callback never answered")
			var none T
			return none, nil
		}
	}
}

// One result of a SidecarResultCallback method.
func testCloudResult(t *testing.T, run func(callback SidecarResultCallback)) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	run(callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		t.Fatal("the result never came")
		return nil
	}
}

// A create's listener, each step it heard on a channel.
type testCloudListener struct {
	heard chan *SidecarCloudResource
}

func newTestCloudListener() *testCloudListener {
	return &testCloudListener{heard: make(chan *SidecarCloudResource, 16)}
}

func (self *testCloudListener) CloudProgress(resource *SidecarCloudResource) {
	self.heard <- resource
}

// The next step heard.
func (self *testCloudListener) next(t *testing.T) *SidecarCloudResource {
	t.Helper()
	select {
	case resource := <-self.heard:
		return resource
	case <-time.After(testSidecarTimeout):
		t.Fatal("the listener heard nothing")
		return nil
	}
}

// A plan as a scripted daemon answers one: priced from a catalog.
func testCloudPlanReply(args *sidecar.CloudPlanArgs) *sidecar.CloudPlan {
	disk := args.DataDiskGiB
	if disk == 0 {
		disk = 10
	}
	return &sidecar.CloudPlan{
		Cloud: args.Cloud, Kind: args.Kind, Shape: args.Shape, Region: args.Region, MachineType: "fake-" + args.Shape,
		DataDiskGiB: disk,
		Price:       &sidecar.CloudPrice{VmNanoUsdPerHour: 50_000_000, DiskNanoUsdPerHour: 1_000_000, Source: sidecar.CloudPriceSourceCatalog},
	}
}

// A spec on gcp's indexer.
func testCloudSpec() *SidecarCloudSpec {
	services := NewStringList()
	services.Add("search")
	services.Add("mail")
	return &SidecarCloudSpec{Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer, Services: services, Region: "us-central1", Size: "cpu-2", DiskByteCount: 20 << 30}
}

// One plan answered.
func testCloudPlan(t *testing.T, setup *SidecarCloudSetup, spec *SidecarCloudSpec) *SidecarCloudPlan {
	t.Helper()
	callback, answer := testCloudCallback[*SidecarCloudPlan](t)
	setup.Plan(spec, callback)
	plan, err := answer()
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return plan
}

// An enclave awaiting the kind 19 signature resumes the same way as an ordinary pending admission.
func TestSidecarCloudSetupCreateWaitsForApproval(t *testing.T) {
	testSidecarCloudSetupWait(t, sidecarCloudPendingApproval)
}

// An enclave's request stands before its first step: the listener hears once that it waits for the person, not again while
// a look finds the wizard at work, and once more when they said yes.
func TestSidecarCloudSetupEnclaveAsksBeforeItsFirstStep(t *testing.T) {
	stackId := sidecar.Id{}
	record := func(step string) *sidecar.CloudStackRecord {
		return &sidecar.CloudStackRecord{StackId: stackId, Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexerEnclave, Shape: "cpu-2",
			Region: "us-central1", MachineType: "fake-cpu-2", DataDiskGiB: 20, Services: []string{"search"}, Step: step}
	}
	createCount := 0
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudPlan:
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			return testCloudPlanReply(args), nil
		case sidecarControlMethodCloudCreate:
			request := &sidecar.CloudCreateParams{}
			if err := json.Unmarshal(params, request); err != nil {
				return nil, err
			}
			if request.NewStackId != nil {
				stackId = *request.NewStackId
			}
			createCount += 1
			switch createCount {
			case 1:
				return &sidecar.CloudCreateResult{Record: record(sidecar.CloudStepNone), Pending: sidecarCloudPendingApproval}, nil
			case 2:
				return &sidecar.CloudCreateResult{Record: record(sidecar.CloudStepNone), Running: true}, nil
			}
			return &sidecar.CloudCreateResult{Record: record(sidecar.CloudStepDesignate)}, nil
		case sidecarControlMethodCloudStatus:
			return &sidecar.CloudStackStatus{StackId: stackId, Record: record(sidecar.CloudStepInvite)}, nil
		}
		return nil, errors.New("method not found")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	setup.after = func(d time.Duration) <-chan time.Time {
		wake := make(chan time.Time, 1)
		wake <- time.Time{}
		return wake
	}
	spec := testCloudSpec()
	spec.Kind = sidecar.CloudKindIndexerEnclave
	listener := newTestCloudListener()
	setup.Create(testCloudPlan(t, setup, spec).PlanId, listener)
	for _, want := range []struct {
		step string
		asks bool
	}{{sidecar.CloudStepInvite, false}, {sidecar.CloudStepInvite, true}, {sidecar.CloudStepCreate, false}, {"", false}} {
		if heard := listener.next(t); heard.Step != want.step || heard.asks != want.asks {
			t.Fatalf("heard step %q, asking %v, for %q, %v", heard.Step, heard.asks, want.step, want.asks)
		}
	}
	setup.running.Wait()
}

// The name an app's person gave an agents' enclave goes with the create of the plan they confirmed, whatever the app
// makes of its sheet meanwhile.
func TestSidecarCloudSetupCreateNamesTheEnclave(t *testing.T) {
	names := make(chan string, 1)
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudPlan:
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			return testCloudPlanReply(args), nil
		case sidecarControlMethodCloudCreate:
			request := &sidecar.CloudCreateParams{}
			if err := json.Unmarshal(params, request); err != nil {
				return nil, err
			}
			names <- request.Name
		}
		return nil, errors.New("no cloud here")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	spec := testCloudSpec()
	spec.Kind, spec.Name = sidecar.CloudKindAgentsEnclave, "build1"
	plan := testCloudPlan(t, setup, spec)
	spec.Name, plan.Spec.Name = "build2", "build3"
	listener := newTestCloudListener()
	setup.Create(plan.PlanId, listener)
	if name := <-names; name != "build1" {
		t.Fatalf("the create named the enclave %q", name)
	}
	setup.running.Wait()
}

// An open admission card keeps the listener attached.
func TestSidecarCloudSetupCreateWaitsForTheAdmission(t *testing.T) {
	testSidecarCloudSetupWait(t, sidecarCloudPendingAdmission)
}

// The plan keeps the choices and monthly estimate despite later edits. Create goes confirmed, then, while the person's
// admission card is open, resumes the stack it began every CreatePendingInterval, telling the listener of the open card
// once, and ends running; the plan is taken, so a second Create of it fails, telling the listener why.
func testSidecarCloudSetupWait(t *testing.T, pending string) {
	t.Helper()
	spec := testCloudSpec()
	var stackId sidecar.Id
	vmId := sidecar.NewId()
	record := func(step string) *sidecar.CloudStackRecord {
		return &sidecar.CloudStackRecord{
			StackId: stackId, Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer, Shape: "cpu-2", Region: "us-central1",
			MachineType: "fake-cpu-2", DataDiskGiB: 20, Services: []string{"search", "mail"}, Step: step, SidecarId: &vmId,
			Resources: &sidecar.CloudStackResources{StackId: stackId, Cloud: sidecar.CloudGcp, Account: "synthetic-project", Region: "us-central1"},
		}
	}
	createCount := 0
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudPlan:
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			// The app edits the next request while this one is with the daemon.
			spec.Store = true
			spec.Size = "cpu-4"
			spec.Services.Add("mirror")
			return testCloudPlanReply(args), nil
		case sidecarControlMethodCloudCreate:
			createCount += 1
			if createCount == 1 {
				request := &sidecar.CloudCreateParams{}
				if err := json.Unmarshal(params, request); err != nil || request.NewStackId == nil {
					return nil, errors.New("no new stack id")
				}
				stackId = *request.NewStackId
			}
			if createCount < 3 {
				return &sidecar.CloudCreateResult{Record: record(sidecar.CloudStepEvidence), Pending: pending}, nil
			}
			return &sidecar.CloudCreateResult{Record: record(sidecar.CloudStepDesignate)}, nil
		}
		return nil, errors.New("method not found")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	waits := make(chan chan time.Time, 4)
	setup.after = func(d time.Duration) <-chan time.Time {
		wake := make(chan time.Time, 1)
		waits <- wake
		return wake
	}
	plan := testCloudPlan(t, setup, spec)
	// (50_000_000 + 20 GiB's 1_000_000) nano-USD an hour, 730 hours
	if plan.MachineType != "fake-cpu-2" || plan.ShapeMicros != 36_500_000 || plan.DiskMicros != 730_000 ||
		plan.MonthlyMicros != 37_230_000 || plan.Currency != "USD" || plan.PricedMillis == 0 || plan.PlanId == nil {
		t.Fatalf("the plan: %+v", plan)
	}
	if plan.Spec.Store || plan.Spec.Size != "cpu-2" || plan.Spec.DiskByteCount != 20<<30 || plan.Spec.Services.Len() != 2 {
		t.Errorf("the plan's spec: %+v", plan.Spec)
	}

	// Changes to the callback's copy cannot change what Create does or reports.
	monthlyMicros := plan.MonthlyMicros
	plan.MonthlyMicros = 0
	plan.Spec.Store = true
	plan.Spec.Services.Add("mirror")
	listener := newTestCloudListener()
	setup.Create(plan.PlanId, listener)
	first := listener.next(t)
	if first.State != sidecarCloudStateCreating || first.Step != sidecar.CloudStepInvite || first.ResourceId == nil ||
		first.HoldsStore || first.MonthlyMicros != monthlyMicros {
		t.Errorf("the first step: %+v", first)
	}
	waiting := listener.next(t)
	if waiting.State != sidecarCloudStateCreating || waiting.Step != sidecar.CloudStepAdmit || waiting.ResourceId == nil ||
		*waiting.ResourceId != *sidecarIdOfValue(stackId) || *first.ResourceId != *waiting.ResourceId ||
		waiting.Account != "synthetic-project" || waiting.SidecarId == nil {
		t.Fatalf("waiting for the admission: %+v", waiting)
	}
	// the card is still open: the resume tells nothing new
	(<-waits) <- time.Time{}
	(<-waits) <- time.Time{}
	done := listener.next(t)
	if done.State != sidecarCloudStateRunning || done.Step != "" || done.Code != "" || done.DiskByteCount != 20<<30 || done.MonthlyMicros != monthlyMicros {
		t.Errorf("the last step: %+v", done)
	}
	setup.running.Wait()
	select {
	case extra := <-listener.heard:
		t.Fatalf("heard after the last step: %+v", extra)
	default:
	}
	calls := daemon.taken()
	if len(calls) != 4 {
		t.Fatalf("calls: %v", daemon.methods())
	}
	for i, call := range calls[1:] {
		if call.method != sidecarControlMethodCloudCreate || !call.confirmed {
			t.Fatalf("create call %d: %s, confirmed %v", i, call.method, call.confirmed)
		}
		params := &sidecar.CloudCreateParams{}
		if err := json.Unmarshal(call.params, params); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if params.Plan.Cloud != sidecar.CloudGcp || params.Plan.Shape != "cpu-2" || params.Plan.DataDiskGiB != 20 ||
				params.Store || len(params.Services) != 2 || params.NewStackId == nil || *params.NewStackId != stackId || params.StackId != nil {
				t.Fatalf("create call %d's params: %s", i, call.params)
			}
		} else if params.NewStackId != nil || params.StackId == nil || *params.StackId != stackId ||
			params.Plan.Cloud != "" || params.Store || len(params.Services) != 0 {
			t.Fatalf("a resume must only name its stack: %s", call.params)
		}
	}
	if calls[0].confirmed {
		t.Error("the plan, a read, went confirmed")
	}

	// the plan is taken
	again := newTestCloudListener()
	setup.Create(plan.PlanId, again)
	if refused := again.next(t); refused.State != sidecarCloudStateFailed || refused.Code != sidecar.CloudCodeInvalid {
		t.Fatalf("a second create of the plan: %+v", refused)
	}
	if count := len(daemon.taken()); count != 4 {
		t.Fatalf("a refused create called the daemon: %v", daemon.methods())
	}
}

// A create the daemon refuses ends failed with the refusal's code and the stack it began; one the Sidecar's Close ends
// tells nothing more.
func TestSidecarCloudSetupCreateFailsWithItsCode(t *testing.T) {
	var stackId sidecar.Id
	createCount := 0
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudPlan:
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			return testCloudPlanReply(args), nil
		case sidecarControlMethodCloudCreate:
			createCount += 1
			if createCount == 1 {
				request := &sidecar.CloudCreateParams{}
				if err := json.Unmarshal(params, request); err != nil || request.NewStackId == nil {
					return nil, errors.New("no new stack id")
				}
				stackId = *request.NewStackId
				return &sidecar.CloudCreateResult{Record: &sidecar.CloudStackRecord{StackId: stackId, Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer,
					Shape: "cpu-2", Region: "us-central1", DataDiskGiB: 20, Step: sidecar.CloudStepEvidence}, Pending: sidecarCloudPendingAdmission}, nil
			}
			return nil, &sidecar.CloudError{Code: sidecar.CloudCodeDenied, Reason: "the person denied the VM's admission"}
		}
		return nil, errors.New("method not found")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	waits := make(chan chan time.Time, 4)
	setup.after = func(d time.Duration) <-chan time.Time {
		wake := make(chan time.Time, 1)
		waits <- wake
		return wake
	}
	listener := newTestCloudListener()
	setup.Create(testCloudPlan(t, setup, testCloudSpec()).PlanId, listener)
	listener.next(t)
	waiting := listener.next(t)
	(<-waits) <- time.Time{}
	failed := listener.next(t)
	if waiting.State != sidecarCloudStateCreating || waiting.Step != sidecar.CloudStepAdmit || waiting.Code != "" ||
		waiting.Message != "" || waiting.ResourceId == nil || *waiting.ResourceId != *sidecarIdOfValue(stackId) {
		t.Fatalf("the refusal changed the admission step: %+v", waiting)
	}
	if failed.State != sidecarCloudStateFailed || failed.Step != sidecar.CloudStepAdmit || failed.Code != sidecar.CloudCodeDenied ||
		failed.ResourceId == nil || failed.ResourceId == waiting.ResourceId ||
		*failed.ResourceId != *sidecarIdOfValue(stackId) || !strings.Contains(failed.Message, "denied") {
		t.Fatalf("a denied create: %+v", failed)
	}

	// a create the Sidecar's Close ends tells nothing after it
	createCount = 0
	closing := newTestCloudListener()
	setup.Create(testCloudPlan(t, setup, testCloudSpec()).PlanId, closing)
	closing.next(t)
	closing.next(t)
	wake := <-waits
	setup.close()
	wake <- time.Time{}
	setup.running.Wait()
	select {
	case heard := <-closing.heard:
		t.Fatalf("heard after the close: %+v", heard)
	default:
	}
	refused := newTestCloudListener()
	setup.Create(sidecarIdOfValue(sidecar.NewId()), refused)
	if after := refused.next(t); after.State != sidecarCloudStateFailed {
		t.Fatalf("a create after the close: %+v", after)
	}
}

// An app that reopens a still running stack sends no create, even as it sees the VM's last step fail.
func TestSidecarCloudResumeFollowsRunningStack(t *testing.T) {
	stackId := sidecar.NewId()
	polls := 0
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		if method != sidecarControlMethodCloudStatus || confirmed {
			return nil, errors.New("a running VM only needs a status read")
		}
		polls += 1
		status := &sidecar.CloudStackStatus{StackId: stackId, Record: &sidecar.CloudStackRecord{StackId: stackId, Step: sidecar.CloudStepCreate}}
		if polls == 1 {
			status.Running = true
		} else {
			status.Code, status.Message = sidecar.CloudCodeEnroll, "enrollment lapsed"
		}
		return status, nil
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	defer setup.close()
	wake := make(chan time.Time)
	close(wake)
	setup.after = func(time.Duration) <-chan time.Time { return wake }
	listener := newTestCloudListener()
	setup.Resume(sidecarIdOfValue(stackId), listener)
	first, failed := listener.next(t), listener.next(t)
	setup.running.Wait()
	if first.State != sidecarCloudStateCreating || first.Step != sidecar.CloudStepBoot ||
		failed.State != sidecarCloudStateFailed || failed.Code != sidecar.CloudCodeEnroll || failed.Step != sidecar.CloudStepBoot ||
		polls != 2 || len(daemon.taken()) != 2 {
		t.Fatalf("the running stack and its refusal: %+v, %+v, %v", first, failed, daemon.methods())
	}
}

// A foreign create reply cannot replace the app's recoverable id or trigger any further step.
func TestSidecarCloudCreateRejectsAnotherStack(t *testing.T) {
	foreign := sidecar.NewId()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		if method == sidecarControlMethodCloudPlan {
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			return testCloudPlanReply(args), nil
		}
		return &sidecar.CloudCreateResult{Record: &sidecar.CloudStackRecord{StackId: foreign, Step: sidecar.CloudStepDesignate}}, nil
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	defer setup.close()
	listener := newTestCloudListener()
	setup.Create(testCloudPlan(t, setup, testCloudSpec()).PlanId, listener)
	first, failed := listener.next(t), listener.next(t)
	setup.running.Wait()
	if first.ResourceId == nil || failed.ResourceId == nil || *first.ResourceId != *failed.ResourceId ||
		*failed.ResourceId == *sidecarIdOfValue(foreign) || failed.State != sidecarCloudStateFailed || len(daemon.taken()) != 2 {
		t.Fatalf("a foreign stack replaced the chosen id: %+v, %+v", first, failed)
	}
}

// The person's acts go confirmed and reads go unconfirmed. A refused inventory keeps its CLOUD_ code.
func TestSidecarCloudSetupRefusalsKeepTheirCodes(t *testing.T) {
	stackId := sidecar.NewId()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudStart, sidecarControlMethodCloudStop, sidecarControlMethodCloudResize, sidecarControlMethodCloudUpdate:
			return &map[string]bool{"done": true}, nil
		case sidecarControlMethodCloudDelete:
			return nil, &sidecar.CloudError{Code: sidecar.CloudCodeHoldsStore, Reason: "the VM's sidecar holds the network's store"}
		case sidecarControlMethodCloudStatus:
			return nil, &sidecar.CloudError{Code: sidecar.CloudCodeAccessRemoved, Reason: "the cloud refused this device's credential"}
		case sidecarControlMethodCloudStacks:
			if confirmed {
				return nil, errors.New("a read went confirmed")
			}
			return nil, &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "this device keeps no cloud credentials"}
		case sidecarControlMethodCloudClouds:
			return []*sidecar.CloudOffer{{Cloud: sidecar.CloudGcp, Kinds: []string{sidecar.CloudKindIndexer}, Shapes: []string{"cpu-2"}}}, nil
		}
		return nil, errors.New("method not found")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	resourceId := sidecarIdOfValue(stackId)
	for name, act := range map[string]func(callback SidecarResultCallback){
		sidecarControlMethodCloudStart:  func(callback SidecarResultCallback) { setup.Start(resourceId, callback) },
		sidecarControlMethodCloudStop:   func(callback SidecarResultCallback) { setup.Stop(resourceId, callback) },
		sidecarControlMethodCloudResize: func(callback SidecarResultCallback) { setup.Resize(resourceId, "cpu-4", 30<<30, callback) },
		sidecarControlMethodCloudUpdate: func(callback SidecarResultCallback) { setup.Update(resourceId, callback) },
	} {
		if result := testCloudResult(t, act); !result.Ok || result.Code != "" {
			t.Errorf("%s: %+v", name, result)
		}
	}
	deleted := testCloudResult(t, func(callback SidecarResultCallback) { setup.Delete(resourceId, false, callback) })
	if deleted.Ok || deleted.Code != sidecar.CloudCodeHoldsStore || !strings.HasPrefix(deleted.Message, sidecar.CloudCodeHoldsStore+":") {
		t.Fatalf("a store holder's delete: %+v", deleted)
	}
	resourceCallback, resourceAnswer := testCloudCallback[*SidecarCloudResource](t)
	setup.Resource(resourceId, resourceCallback)
	if resource, err := resourceAnswer(); resource != nil || sidecarCloudCodeOf(err) != sidecar.CloudCodeAccessRemoved {
		t.Fatalf("a stack whose credential the cloud refused: %+v, %v", resource, err)
	}
	cloudsCallback, cloudsAnswer := testCloudCallback[*SidecarBytes](t)
	setup.Clouds(cloudsCallback)
	if offers, err := cloudsAnswer(); err != nil || !offers.Ok || !strings.Contains(string(offers.Data), `"cloud":"gcp"`) {
		t.Fatalf("the offers: %+v, %v", offers, err)
	}
	confirmed := map[string]bool{}
	for _, call := range daemon.taken() {
		confirmed[call.method] = call.confirmed
		if call.method == sidecarControlMethodCloudResize {
			params := &sidecarControlCloudResizeParams{}
			if err := json.Unmarshal(call.params, params); err != nil || params.Shape != "cpu-4" || params.DataDiskGiB != 30 || params.StackId != stackId {
				t.Errorf("resize's params: %s", call.params)
			}
		}
	}
	for method, want := range map[string]bool{
		sidecarControlMethodCloudStart: true, sidecarControlMethodCloudStop: true, sidecarControlMethodCloudResize: true,
		sidecarControlMethodCloudUpdate: true, sidecarControlMethodCloudDelete: true, sidecarControlMethodCloudStatus: false, sidecarControlMethodCloudClouds: false,
	} {
		if got, ok := confirmed[method]; !ok || got != want {
			t.Errorf("%s: called %v, confirmed %v", method, ok, got)
		}
	}

	// Status lists nothing it cannot read
	statusCallback, statusAnswer := testCloudCallback[*SidecarCloudResourceList](t)
	setup.Status(statusCallback)
	if list, err := statusAnswer(); list != nil || sidecarCloudCodeOf(err) != sidecar.CloudCodeSignIn {
		t.Fatalf("Status: %+v, %v", list, err)
	}
	// requests that do not read send nothing
	before := len(daemon.taken())
	for name, act := range map[string]func(callback SidecarResultCallback){
		"a start of no resource": func(callback SidecarResultCallback) { setup.Start(nil, callback) },
		"a resize to no size":    func(callback SidecarResultCallback) { setup.Resize(resourceId, "", 0, callback) },
		"a negative disk":        func(callback SidecarResultCallback) { setup.Resize(resourceId, "cpu-4", -1, callback) },
		"a delete of the zero id": func(callback SidecarResultCallback) {
			setup.Delete(sidecarIdOfValue(sidecar.Id{}), true, callback)
		},
	} {
		if result := testCloudResult(t, act); result.Ok || result.Message == "" {
			t.Errorf("%s: %+v", name, result)
		}
	}
	planCallback, planAnswer := testCloudCallback[*SidecarCloudPlan](t)
	setup.Plan(&SidecarCloudSpec{Cloud: sidecar.CloudGcp}, planCallback)
	if plan, err := planAnswer(); plan != nil || !errors.Is(err, errSidecarCloudRequest) {
		t.Fatalf("a spec with no kind: %+v, %v", plan, err)
	}
	if after := len(daemon.taken()); after != before {
		t.Fatalf("a request that does not read was sent: %v", daemon.methods()[before:])
	}

	// a daemon's refusal that names no CLOUD_ code keeps none
	if code := sidecarCloudCodeOf(&sidecarControlError{Message: "CLOUD_lower: not a code"}); code != "" {
		t.Errorf("a code with lower case: %q", code)
	}
	if code := sidecarCloudCodeOf(&sidecarControlError{Message: "confirmation required"}); code != "" {
		t.Errorf("no code: %q", code)
	}

	// a Sidecar with no core answers that, and a closed one that
	bare := newSidecarCloudSetup(&sidecarComputeArgs{}, nil)
	if result := testCloudResult(t, func(callback SidecarResultCallback) { bare.Start(resourceId, callback) }); result.Ok || result.Message != errSidecarCloudNoCore.Error() {
		t.Errorf("no core: %+v", result)
	}
	setup.close()
	if result := testCloudResult(t, func(callback SidecarResultCallback) { setup.Stop(resourceId, callback) }); result.Ok || result.Message != errSidecarCloudClosed.Error() {
		t.Errorf("closed: %+v", result)
	}
}

// A browser seam whose Open answers what the test set, keeping each request.
type testCloudConnectHost struct {
	stateLock sync.Mutex
	answer    string
	err       error
	opened    []string
}

func (self *testCloudConnectHost) Open(requestJson string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.opened = append(self.opened, requestJson)
	return self.answer, self.err
}

func (self *testCloudConnectHost) Authorize(requestJson string) (string, error) {
	return "", errors.New("the cloud's sign-in authorizes nothing here")
}

// A sign-in begins, opens the wizard's page through the app's browser seam, and gives the wizard what the page handed
// back; its result names the account alone, none of the credential's identifiers. No seam is refused CLOUD_SIGN_IN with
// nothing asked of the daemon, and a page the person left with nothing ends no sign-in.
func TestSidecarCloudSetupSignInCarriesNoCredential(t *testing.T) {
	const canary = "synthetic-workload-pool-canary"
	signInId := sidecar.NewId()
	stackId := sidecar.NewId()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		switch method {
		case sidecarControlMethodCloudSignInBegin:
			return &sidecar.CloudSignInStart{SignInId: signInId, Cloud: sidecar.CloudGcp, Url: "https://signin.sdktest.example/start", ExpiresMs: 1_000}, nil
		case sidecarControlMethodCloudSignInEnd:
			return &sidecar.CloudCredential{Cloud: sidecar.CloudGcp, StackId: stackId, Account: "synthetic-project", Region: "us-central1",
				Identifiers: map[string]string{"pool": canary, "service_account": canary + "-sa"}}, nil

		}
		return nil, errors.New("method not found")
	})
	owner := &Sidecar{}
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, owner)

	// no browser seam
	if result := testCloudResult(t, func(callback SidecarResultCallback) { setup.SignIn(sidecar.CloudGcp, callback) }); result.Ok || result.Code != sidecar.CloudCodeSignIn {
		t.Fatalf("no seam: %+v", result)
	}
	if len(daemon.taken()) != 0 {
		t.Fatalf("a sign-in with no seam asked the daemon: %v", daemon.methods())
	}

	host := &testCloudConnectHost{answer: "https://signin.sdktest.example/back?code=synthetic"}
	owner.SetConnectHost(host)
	result := testCloudResult(t, func(callback SidecarResultCallback) { setup.SignIn(sidecar.CloudGcp, callback) })
	if !result.Ok || result.Value != "synthetic-project" {
		t.Fatalf("a sign-in: %+v", result)
	}
	if encoded, _ := json.Marshal(result); strings.Contains(string(encoded), canary) {
		t.Fatalf("the result carries the credential's identifiers: %s", encoded)
	}
	open := &sidecarCloudOpen{}
	if len(host.opened) != 1 || json.Unmarshal([]byte(host.opened[0]), open) != nil || open.Url != "https://signin.sdktest.example/start" || open.ExpiresAtMs != 1_000 {
		t.Fatalf("the page opened: %v", host.opened)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodCloudSignInBegin || calls[1].method != sidecarControlMethodCloudSignInEnd ||
		calls[0].confirmed || calls[1].confirmed {
		t.Fatalf("the sign-in's calls: %+v", calls)
	}
	end := &sidecarControlCloudSignInEndParams{}
	if err := json.Unmarshal(calls[1].params, end); err != nil || end.SignInId != signInId || end.Answer != host.answer || end.Network != "the paired network" {
		t.Fatalf("the sign-in's end: %s", calls[1].params)
	}

	// CL10's "Sign in here": the wizard resolves the stack without VM access
	result = testCloudResult(t, func(callback SidecarResultCallback) { setup.SignInTo(sidecarIdOfValue(stackId), callback) })
	if !result.Ok || result.Value != "synthetic-project" {
		t.Fatalf("a sign-in to a stack: %+v", result)
	}
	calls = daemon.taken()
	if len(calls) != 4 || calls[2].method != sidecarControlMethodCloudSignInBegin || calls[3].method != sidecarControlMethodCloudSignInEnd ||
		calls[2].confirmed || calls[3].confirmed {
		t.Fatalf("the existing stack's sign-in calls: %v", daemon.methods())
	}
	begin := &sidecar.CloudSignInBeginArgs{}
	if err := json.Unmarshal(calls[2].params, begin); err != nil || begin.Cloud != "" || begin.StackId != stackId || begin.Region != "" {
		t.Fatalf("the stack's sign-in began on %s", calls[2].params)
	}

	endHere := &sidecarControlCloudSignInEndParams{}
	answer := map[string]string{}
	if json.Unmarshal(calls[3].params, endHere) != nil || endHere.SignInId != signInId ||
		json.Unmarshal([]byte(endHere.Answer), &answer) != nil || len(answer) != 2 ||
		answer["redirect_url"] != host.answer || answer["project"] != "" {
		t.Fatal("the callback and the bound project did not stay on the same sign-in")
	}

	// the person left the page: refused, the wizard's sign-in not ended
	host.answer, host.err = "", errors.New("the person closed https://signin.sdktest.example/start")
	before := len(daemon.taken())
	result = testCloudResult(t, func(callback SidecarResultCallback) { setup.SignIn(sidecar.CloudGcp, callback) })
	if result.Ok || result.Code != sidecar.CloudCodeSignIn || strings.Contains(result.Message, "signin.sdktest.example") {
		t.Fatalf("a page left: %+v", result)
	}
	if methods := daemon.methods()[before:]; len(methods) != 1 || methods[0] != sidecarControlMethodCloudSignInBegin {
		t.Fatalf("a left page's calls: %v", methods)
	}
	if result := testCloudResult(t, func(callback SidecarResultCallback) { setup.SignIn("", callback) }); result.Ok {
		t.Fatalf("a sign-in to no cloud: %+v", result)
	}
}

// Plans lapse after PlanLifetime and at most PlanMaxCount stay open, the oldest going first: Create on either is
// refused CLOUD_INVALID with nothing sent.
func TestSidecarCloudSetupPlansLapseAndAreBounded(t *testing.T) {
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		if method != sidecarControlMethodCloudPlan {
			return nil, errors.New("method not found")
		}
		args := &sidecar.CloudPlanArgs{}
		if err := json.Unmarshal(params, args); err != nil {
			return nil, err
		}
		return testCloudPlanReply(args), nil
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	setup.settings.PlanMaxCount = 2
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	setup.now = func() time.Time { return now }
	oldest := testCloudPlan(t, setup, testCloudSpec())
	now = now.Add(time.Second)
	middle := testCloudPlan(t, setup, testCloudSpec())
	now = now.Add(time.Second)
	newest := testCloudPlan(t, setup, testCloudSpec())
	refusedOf := func(plan *SidecarCloudPlan) *SidecarCloudResource {
		listener := newTestCloudListener()
		setup.Create(plan.PlanId, listener)
		return listener.next(t)
	}
	if refused := refusedOf(oldest); refused.State != sidecarCloudStateFailed || refused.Code != sidecar.CloudCodeInvalid {
		t.Fatalf("the evicted plan: %+v", refused)
	}
	now = now.Add(setup.settings.PlanLifetime)
	for _, plan := range []*SidecarCloudPlan{middle, newest} {
		if refused := refusedOf(plan); refused.State != sidecarCloudStateFailed || refused.Code != sidecar.CloudCodeInvalid {
			t.Fatalf("a lapsed plan: %+v", refused)
		}
	}
	for _, method := range daemon.methods() {
		if method != sidecarControlMethodCloudPlan {
			t.Fatalf("a refused create called %s", method)
		}
	}
}
