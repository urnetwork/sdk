//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind

package sdk

// The cloud setup against ur daemon's own cloud methods (the root's daemon_cloud.go, which builds on desktop legs alone,
// as this file does): the method names and params are the daemon's, and the first path, an app's CloudSetup over a
// real root daemon on a Unix socket hosting an enrolled core, whose wizard runs on a fake cloud in memory (the sdk's
// tests import no sidecartest server package, dependency_boundary_test.go): the offers, a priced plan, the sign-in
// through the app's browser seam, a stack's state, and the person's stop, resize, start and delete, each answered
// alike by the local backend over the same wizard in process. The daemon refuses every act sent unconfirmed, and the
// app's acts reach the wizard.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's, the acts its Confirm methods and the reads not, and each params decodes into the
// daemon's with no field left over.
func TestCloudSetupControlWireMatchesTheDaemon(t *testing.T) {
	ours := map[string]string{
		sidecarControlMethodCloudClouds:      sidecar.DaemonMethodCloudClouds,
		sidecarControlMethodCloudPlan:        sidecar.DaemonMethodCloudPlan,
		sidecarControlMethodCloudStatus:      sidecar.DaemonMethodCloudStatus,
		sidecarControlMethodCloudStacks:      sidecar.DaemonMethodCloudStacks,
		sidecarControlMethodCloudProjects:    sidecar.DaemonMethodCloudProjects,
		sidecarControlMethodCloudSignInBegin: sidecar.DaemonMethodCloudSignInBegin,
		sidecarControlMethodCloudSignInEnd:   sidecar.DaemonMethodCloudSignInEnd,
		sidecarControlMethodCloudCreate:      sidecar.DaemonMethodCloudCreate,
		sidecarControlMethodCloudUpdate:      sidecar.DaemonMethodCloudUpdate,
		sidecarControlMethodCloudStart:       sidecar.DaemonMethodCloudStart,
		sidecarControlMethodCloudStop:        sidecar.DaemonMethodCloudStop,
		sidecarControlMethodCloudResize:      sidecar.DaemonMethodCloudResize,
		sidecarControlMethodCloudDelete:      sidecar.DaemonMethodCloudDelete,
	}
	for own, daemon := range ours {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	acts := map[string]bool{
		sidecarControlMethodCloudCreate: true, sidecarControlMethodCloudStart: true, sidecarControlMethodCloudStop: true,
		sidecarControlMethodCloudResize: true, sidecarControlMethodCloudDelete: true, sidecarControlMethodCloudUpdate: true,
	}
	served := map[string]bool{}
	for _, method := range sidecar.DaemonCloudMethods(&sidecar.DaemonCloudBackends{}) {
		served[method.Name] = true
		if _, called := ours[method.Name]; called && method.Confirm != acts[method.Name] {
			t.Errorf("%s: Confirm %v", method.Name, method.Confirm)
		}
		if !method.Network {
			t.Errorf("%s names no network", method.Name)
		}
	}
	for own := range ours {
		if !served[own] {
			t.Errorf("the daemon serves no %s", own)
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
	stackId := sidecar.NewId()
	stack := &sidecar.DaemonCloudStackParams{}
	strict("status", &sidecarControlCloudStackParams{Network: "n", StackId: &stackId}, stack)
	if stack.StackId != stackId || stack.Network != "n" {
		t.Errorf("status's params read %+v", stack)
	}
	strict("clouds", &sidecarControlCloudStackParams{Network: "n"}, &sidecar.DaemonCloudStackParams{})
	plan := &sidecar.DaemonCloudPlanParams{}
	strict("plan", &sidecarControlCloudPlanParams{Network: "n", CloudPlanArgs: sidecar.CloudPlanArgs{Cloud: "gcp", Kind: "indexer", Shape: "cpu-2", Region: "r", DataDiskGiB: 20}}, plan)
	if plan.Cloud != "gcp" || plan.Shape != "cpu-2" || plan.DataDiskGiB != 20 {
		t.Errorf("plan's params read %+v", plan)
	}
	create := &sidecar.DaemonCloudCreateParams{}
	strict("create", &sidecarControlCloudCreateParams{Network: "n", CloudCreateParams: sidecar.CloudCreateParams{StackId: &stackId,
		Plan: sidecar.CloudPlanArgs{Cloud: "gcp"}, Services: []string{"mail"}, Store: true}}, create)
	if create.StackId == nil || *create.StackId != stackId || !create.Store || create.Plan.Cloud != "gcp" {
		t.Errorf("create's params read %+v", create)
	}
	fresh := &sidecar.DaemonCloudCreateParams{}
	strict("new stack", &sidecarControlCloudCreateParams{Network: "n", CloudCreateParams: sidecar.CloudCreateParams{NewStackId: &stackId}}, fresh)
	if fresh.NewStackId == nil || *fresh.NewStackId != stackId || fresh.StackId != nil {
		t.Errorf("new stack's params read %+v", fresh)
	}
	projects := &sidecar.DaemonCloudProjectsParams{}
	strict("projects", &sidecarControlCloudProjectsParams{Network: "n", SignInId: stackId, RedirectUrl: "redirect"}, projects)
	if projects.SignInId != stackId || projects.RedirectUrl != "redirect" {
		t.Errorf("projects' params read %+v", projects)
	}
	resize := &sidecar.DaemonCloudResizeParams{}
	strict("resize", &sidecarControlCloudResizeParams{Network: "n", StackId: stackId, Shape: "cpu-4", DataDiskGiB: 30}, resize)
	if resize.StackId != stackId || resize.Shape != "cpu-4" || resize.DataDiskGiB != 30 {
		t.Errorf("resize's params read %+v", resize)
	}
	deleted := &sidecar.DaemonCloudDeleteParams{}
	strict("delete", &sidecarControlCloudDeleteParams{Network: "n", StackId: stackId, DeleteStore: true}, deleted)
	if deleted.StackId != stackId || !deleted.DeleteStore {
		t.Errorf("delete's params read %+v", deleted)
	}
	begin := &sidecar.DaemonCloudSignInBeginParams{}
	strict("sign-in begin", &sidecarControlCloudSignInBeginParams{Network: "n", CloudSignInBeginArgs: sidecar.CloudSignInBeginArgs{Cloud: "aws", StackId: stackId, Region: "r"}}, begin)
	if begin.Cloud != "aws" || begin.StackId != stackId || begin.Region != "r" {
		t.Errorf("sign-in begin's params read %+v", begin)
	}
	end := &sidecar.DaemonCloudSignInEndParams{}
	strict("sign-in end", &sidecarControlCloudSignInEndParams{Network: "n", SignInId: stackId, Answer: "a"}, end)
	if end.SignInId != stackId || end.Answer != "a" {
		t.Errorf("sign-in end's params read %+v", end)
	}
}

// Stack records in memory, in place of the member's vault (the root's cloud_vault store), each write on the record
// the read saw.
type testCloudStacks struct {
	stateLock sync.Mutex
	records   map[sidecar.Id]*sidecar.CloudStackRecord
}

func (self *testCloudStacks) Read(ctx context.Context, stackId sidecar.Id) (*sidecar.CloudStackRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecar.CloudStackRead{StackId: stackId, Record: self.records[stackId]}, nil
}

func (self *testCloudStacks) Write(ctx context.Context, read *sidecar.CloudStackRead, record *sidecar.CloudStackRecord) (*sidecar.CloudStackRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.records[read.StackId] != read.Record {
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeConflict, Reason: "another write landed first"}
	}
	if record == nil {
		delete(self.records, read.StackId)
	} else {
		self.records[read.StackId] = record
	}
	return &sidecar.CloudStackRead{StackId: read.StackId, Record: record}, nil
}

// One stack the fake cloud holds.
type testCloudVm struct {
	resources   *sidecar.CloudStackResources
	machineType string
	diskGiB     int64
	state       string
}

// A cloud in memory with a setup sign-in, the wizard's adapter: each call on a stack needs the device's kept credential
// for it (CLOUD_SIGN_IN without, CLOUD_ACCESS_REMOVED for one of another account), as a real adapter's cloud asks; its
// sign-in's page hands back testCloudSignInAnswer, and the credential it keeps names the stack the sign-in names, or,
// for a new stack, newStackId. It keeps the accounts each call carried, never an identifier.
type testCloudSignInAdapter struct {
	credentials *sidecar.CloudCredentialStore
	keyring     *sidecar.CloudKeyring
	sidecarId   sidecar.Id
	newStackId  sidecar.Id

	stateLock sync.Mutex
	vms       map[sidecar.Id]*testCloudVm
	// each call's operation and the account its credential named
	calls []string
}

const (
	testCloudSignInAnswer = "https://signin.sdktest.example/back?code=synthetic"
	testCloudAccount      = "synthetic-project"
	testCloudCanary       = "synthetic-workload-pool-canary"
)

func newTestCloudSignInAdapter(credentials *sidecar.CloudCredentialStore, keyring *sidecar.CloudKeyring, sidecarId sidecar.Id) *testCloudSignInAdapter {
	return &testCloudSignInAdapter{
		credentials: credentials, keyring: keyring, sidecarId: sidecarId,
		newStackId: sidecar.NewId(), vms: map[sidecar.Id]*testCloudVm{},
	}
}

// The stack's vm under the device's credential, the call kept. The caller holds stateLock.
func (self *testCloudSignInAdapter) vm(op string, stackId sidecar.Id) (*testCloudVm, error) {
	credential, err := self.credentials.Get(stackId)
	if err != nil {
		return nil, err
	}
	if credential == nil {
		self.calls = append(self.calls, op+" refused")
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "this device keeps no credential for the stack"}
	}
	if credential.Account != testCloudAccount {
		self.calls = append(self.calls, op+" refused "+credential.Account)
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeAccessRemoved, Reason: "the cloud refused this device's credential"}
	}
	self.calls = append(self.calls, op+" "+credential.Account)
	vm := self.vms[stackId]
	if vm == nil && op != "create" && op != "find" {
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeUnknownStack, Reason: "the cloud holds no such stack"}
	}
	return vm, nil
}

func (self *testCloudSignInAdapter) Cloud() string {
	return sidecar.CloudGcp
}

func (self *testCloudSignInAdapter) Plan(ctx context.Context, args *sidecar.CloudPlanArgs) (*sidecar.CloudPlan, error) {
	return testCloudPlanReply(args), nil
}

func (self *testCloudSignInAdapter) CreateStack(ctx context.Context, args *sidecar.CloudCreateArgs) (*sidecar.CloudStackResources, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	vm, err := self.vm("create", args.StackId)
	if err != nil {
		return nil, err
	}
	if vm != nil {
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeConflict, Reason: "the stack's resources exist"}
	}
	resources := &sidecar.CloudStackResources{StackId: args.StackId, Cloud: sidecar.CloudGcp, Account: testCloudAccount, Region: args.Plan.Region,
		Names: map[string]string{"instance": "ur-" + args.StackId.String()}}
	self.vms[args.StackId] = &testCloudVm{resources: resources, machineType: args.Plan.MachineType, diskGiB: args.Plan.DataDiskGiB, state: "running"}
	copied := *resources
	return &copied, nil
}

func (self *testCloudSignInAdapter) FindStack(ctx context.Context, stackId sidecar.Id) (*sidecar.CloudStackResources, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	vm, err := self.vm("find", stackId)
	if err != nil || vm == nil {
		return nil, err
	}
	copied := *vm.resources
	return &copied, nil
}

func (self *testCloudSignInAdapter) ReadConsole(ctx context.Context, stack *sidecar.CloudStackResources, maxByteCount int64) ([]byte, error) {
	return nil, &sidecar.CloudError{Code: sidecar.CloudCodeConsole, Reason: "no console in this fake"}
}

// Runs change on the stack's vm.
func (self *testCloudSignInAdapter) change(op string, stack *sidecar.CloudStackResources, change func(vm *testCloudVm) error) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	vm, err := self.vm(op, stack.StackId)
	if err != nil {
		return err
	}
	return change(vm)
}

func (self *testCloudSignInAdapter) Start(ctx context.Context, stack *sidecar.CloudStackResources) error {
	return self.change("start", stack, func(vm *testCloudVm) error {
		vm.state = "running"
		return nil
	})
}

func (self *testCloudSignInAdapter) Stop(ctx context.Context, stack *sidecar.CloudStackResources) error {
	return self.change("stop", stack, func(vm *testCloudVm) error {
		vm.state = "stopped"
		return nil
	})
}

func (self *testCloudSignInAdapter) Resize(ctx context.Context, stack *sidecar.CloudStackResources, machineType string, dataDiskGiB int64) error {
	return self.change("resize", stack, func(vm *testCloudVm) error {
		if vm.state != "stopped" {
			return &sidecar.CloudError{Code: sidecar.CloudCodeConflict, Reason: "the VM is running"}
		}
		vm.machineType, vm.diskGiB = machineType, dataDiskGiB
		return nil
	})
}

func (self *testCloudSignInAdapter) Delete(ctx context.Context, stack *sidecar.CloudStackResources) error {
	return self.change("delete", stack, func(vm *testCloudVm) error {
		delete(self.vms, stack.StackId)
		return nil
	})
}

func (self *testCloudSignInAdapter) AddIdentity(ctx context.Context, stack *sidecar.CloudStackResources, identity *sidecar.CloudDeviceIdentity) error {
	return self.change("add_identity", stack, func(vm *testCloudVm) error { return nil })
}

func (self *testCloudSignInAdapter) RemoveIdentity(ctx context.Context, stack *sidecar.CloudStackResources, certificateSha256 string) error {
	return self.change("remove_identity", stack, func(vm *testCloudVm) error { return nil })
}

func (self *testCloudSignInAdapter) Status(ctx context.Context, stack *sidecar.CloudStackResources) (*sidecar.CloudVmStatus, error) {
	status := &sidecar.CloudVmStatus{}
	err := self.change("status", stack, func(vm *testCloudVm) error {
		status.State, status.MachineType, status.DataDiskGiB = vm.state, vm.machineType, vm.diskGiB
		return nil
	})
	return status, err
}

func (self *testCloudSignInAdapter) BeginSignIn(ctx context.Context, args *sidecar.CloudSignInBeginArgs) (*sidecar.CloudSignInStart, error) {
	return &sidecar.CloudSignInStart{Url: "https://signin.sdktest.example/start"}, nil
}

// The Google redirect is spent at listing. The project choice needs no second redirect or kept credential.
func (self *testCloudSignInAdapter) SignInProjects(ctx context.Context, start *sidecar.CloudSignInStart, redirectUrl string) ([]*sidecar.CloudProject, error) {
	if redirectUrl != testCloudSignInAnswer {
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "the sign-in has no redirect"}
	}
	enabled := true
	return []*sidecar.CloudProject{{Id: testCloudAccount, BillingEnabled: &enabled}}, nil
}

func (self *testCloudSignInAdapter) EndSignIn(ctx context.Context, start *sidecar.CloudSignInStart, answer string) (*sidecar.CloudCredential, error) {
	choice := map[string]string{}
	if json.Unmarshal([]byte(answer), &choice) == nil && choice["project"] == testCloudAccount && choice["redirect_url"] == "" {
		return &sidecar.CloudCredential{Cloud: sidecar.CloudGcp, Account: testCloudAccount}, nil
	}
	if start.StackId() != (sidecar.Id{}) {
		if len(choice) != 2 || choice["project"] != "" {
			return nil, &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "another project"}
		}
		answer = choice["redirect_url"]
	}
	if answer != testCloudSignInAnswer {
		return nil, &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "the page handed back something else"}
	}
	stackId := start.StackId()
	if stackId == (sidecar.Id{}) {
		stackId = self.newStackId
	} else {
		// Existing-stack sign-in adds this device's own certificate, just as the Google adapter does.
		if _, err := self.keyring.Identity(stackId, self.sidecarId, true); err != nil {
			return nil, err
		}
	}
	return &sidecar.CloudCredential{Cloud: sidecar.CloudGcp, StackId: stackId, Account: testCloudAccount, Region: "us-central1",
		Identifiers: map[string]string{"pool": testCloudCanary, "service_account": testCloudCanary + "-sa"}}, nil
}

// A project choice and expiry go through both real backends. Before the VM exists neither stores a credential.
func TestSidecarCloudProjectSignInOnBothBackends(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	for _, setup := range []*SidecarCloudSetup{world.local.CloudSetup(), world.remote.CloudSetup()} {
		projectList := func() *sidecarCloudProjects {
			t.Helper()
			callback, answer := testCloudCallback[*SidecarBytes](t)
			setup.Projects(callback)
			result, err := answer()
			if err != nil || result == nil || !result.Ok {
				t.Fatalf("Projects: %+v, %v", result, err)
			}
			list := &sidecarCloudProjects{}
			if err := json.Unmarshal(result.Data, list); err != nil || len(list.Projects) != 1 ||
				list.Projects[0].Id != testCloudAccount || list.Projects[0].BillingEnabled == nil || !*list.Projects[0].BillingEnabled ||
				bytes.Contains(result.Data, []byte(testCloudCanary)) || bytes.Contains(result.Data, []byte(testCloudSignInAnswer)) {
				t.Fatalf("a project list: %+v, %v", list, err)
			}
			return list
		}
		pick := func(list *sidecarCloudProjects) *SidecarResult {
			t.Helper()
			return testCloudResult(t, func(callback SidecarResultCallback) {
				setup.SignInProject(sidecarIdOfValue(list.SignInId), testCloudAccount, callback)
			})
		}
		if result := pick(projectList()); !result.Ok || result.Value != testCloudAccount {
			t.Fatalf("the choice: %+v", result)
		}
		lapsed := projectList()
		setup.now = func() time.Time { return time.UnixMilli(lapsed.ExpiresMs) }
		if result := pick(lapsed); result.Ok || result.Code != sidecar.CloudCodeSignIn {
			t.Fatalf("the lapsed choice: %+v", result)
		}
		if ids, err := world.adapter.credentials.StackIds(); err != nil || len(ids) != 0 {
			t.Fatalf("a setup sign-in persisted a credential: %v, %v", ids, err)
		}
	}
}

// The calls the cloud took, each its operation and account.
func (self *testCloudSignInAdapter) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.calls...)
}

// The first path's world: an enrolled local Sidecar, a root daemon hosting its core on a Unix socket with the cloud
// methods over one wizard on a fake cloud, and a remote-mode Sidecar on that socket; both set the same browser seam.
type testCloudDaemonWorld struct {
	local   *Sidecar
	remote  *Sidecar
	backend *sidecarRemoteBackend
	adapter *testCloudSignInAdapter
	stacks  *testCloudStacks
	wizard  *sidecar.CloudWizard
	host    *testCloudConnectHost
	core    *sidecar.Sidecar
}

func newTestCloudDaemonWorld(t *testing.T) *testCloudDaemonWorld {
	t.Helper()
	local := newTestEnrolledSidecar(t)
	core := local.Core()
	identity := core.Identity()
	secrets := newTestCloudSecrets()
	credentials := sidecar.NewCloudCredentialStore(secrets)
	keyring, err := sidecar.NewCloudKeyring(&sidecar.CloudKeyringArgs{Secrets: secrets, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	adapter := newTestCloudSignInAdapter(credentials, keyring, identity.SidecarId)
	stacks := &testCloudStacks{records: map[sidecar.Id]*sidecar.CloudStackRecord{}}
	wizard, err := sidecar.NewCloudWizard(&sidecar.CloudWizardArgs{
		Sidecar: core, Adapters: map[string]sidecar.CloudAdapter{sidecar.CloudGcp: adapter}, Stacks: stacks, Keyring: keyring,
		Credentials: credentials,
	})
	if err != nil {
		t.Fatal(err)
	}

	socketPath := testRemoteSocketPath(t)
	stateDirectory := t.TempDir()
	daemon, err := sidecar.NewDaemon(context.Background(), &sidecar.DaemonSettings{
		Instance:       "default",
		StateDirectory: stateDirectory,
		SocketPath:     socketPath,
		Local:          sidecar.DefaultSidecarSettings().LocalSettings,
		Version:        testRemoteDaemonVersion,
		Log:            sidecar.NewNoopLogger(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.RegisterMethod(&sidecar.DaemonMethod{Name: sidecarControlMethodStatus, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		return map[string]any{
			"instance":   "default",
			"state":      "online",
			"generation": identity.Generation,
			"key_store":  "keychain",
			"networks": []map[string]any{{
				"network_id": identity.NetworkId,
				"sidecar_id": identity.SidecarId,
				"state":      "online",
				"generation": identity.Generation,
			}},
		}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	for _, method := range sidecar.DaemonCloudMethods(&sidecar.DaemonCloudBackends{Wizard: func(running *sidecar.Sidecar) (*sidecar.CloudWizard, error) {
		if running != core {
			return nil, errors.New("another network's wizard")
		}
		return wizard, nil
	}}) {
		if err := daemon.RegisterMethod(method); err != nil {
			t.Fatal(err)
		}
	}
	if err := daemon.AddSidecar(identity.NetworkId, core); err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 1)
	go func() {
		ran <- daemon.Run()
	}()
	t.Cleanup(func() {
		daemon.Close()
		<-ran
	})
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)

	// the local backend's wizard is the same one, so both answer from one cloud
	localSetup := local.CloudSetup()
	localSetup.stateLock.Lock()
	localSetup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
		return wizard, nil
	}
	localSetup.stateLock.Unlock()
	host := &testCloudConnectHost{answer: testCloudSignInAnswer}
	local.SetConnectHost(host)
	remote.SetConnectHost(host)
	return &testCloudDaemonWorld{
		local: local, remote: remote, backend: backend, adapter: adapter, stacks: stacks, wizard: wizard, host: host,
		core: core,
	}
}

// A stack made in the fake cloud under the credential a sign-in kept, its record through the designation.
func (self *testCloudDaemonWorld) madeStack(t *testing.T, stackId sidecar.Id) {
	t.Helper()
	plan := &sidecar.CloudPlan{Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer, Shape: "cpu-2", Region: "us-central1", MachineType: "fake-cpu-2", DataDiskGiB: 20}
	resources, err := self.adapter.CreateStack(context.Background(), &sidecar.CloudCreateArgs{StackId: stackId, Plan: plan, Invite: "synthetic invite"})
	if err != nil {
		t.Fatal(err)
	}
	self.stacks.stateLock.Lock()
	defer self.stacks.stateLock.Unlock()
	self.stacks.records[stackId] = &sidecar.CloudStackRecord{
		Version: 1, StackId: stackId, Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer, Shape: "cpu-2", Region: "us-central1",
		MachineType: "fake-cpu-2", DataDiskGiB: 20, Services: []string{"search"}, Resources: resources,
		Step: sidecar.CloudStepDesignate, CreatorSidecarId: self.core.Identity().SidecarId, Devices: []sidecar.CloudStackDevice{},
	}
}

// A resource's JSON, read through setup.
func testCloudResourceJson(t *testing.T, setup *SidecarCloudSetup, stackId sidecar.Id) (string, error) {
	t.Helper()
	callback, answer := testCloudCallback[*SidecarCloudResource](t)
	setup.Resource(sidecarIdOfValue(stackId), callback)
	resource, err := answer()
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(resource)
	return string(encoded), err
}

// The first path (the file's comment): over a real root daemon and over the local core, CloudSetup answers alike, from
// the offers to the stack's delete, and no answer carries the kept credential's identifiers.
func TestSidecarCloudSetupLocalAndRemote(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	local, remote := world.local.CloudSetup(), world.remote.CloudSetup()
	answers := []string{}
	keep := func(value any) {
		encoded, _ := json.Marshal(value)
		answers = append(answers, string(encoded))
	}

	// the offers
	offersOf := func(setup *SidecarCloudSetup) string {
		callback, answer := testCloudCallback[*SidecarBytes](t)
		setup.Clouds(callback)
		offers, err := answer()
		if err != nil || !offers.Ok {
			t.Fatalf("Clouds: %+v, %v", offers, err)
		}
		return string(offers.Data)
	}
	localOffers, remoteOffers := offersOf(local), offersOf(remote)
	if localOffers != remoteOffers || !strings.Contains(localOffers, `"cloud":"gcp"`) || !strings.Contains(localOffers, `"sign_in":true`) {
		t.Fatalf("the offers: local %s, remote %s", localOffers, remoteOffers)
	}

	// a priced plan
	localPlan, remotePlan := testCloudPlan(t, local, testCloudSpec()), testCloudPlan(t, remote, testCloudSpec())
	keep(localPlan)
	keep(remotePlan)
	if *localPlan.PlanId == *remotePlan.PlanId {
		t.Fatal("two plans share an id")
	}
	if localPlan.MachineType != "fake-cpu-2" || remotePlan.MachineType != localPlan.MachineType || localPlan.MonthlyMicros != 37_230_000 ||
		remotePlan.MonthlyMicros != localPlan.MonthlyMicros || remotePlan.Spec.DiskByteCount != 20<<30 {
		t.Fatalf("the plans: local %+v, remote %+v", localPlan, remotePlan)
	}
	notOffered := testCloudSpec()
	notOffered.Region = "a-region-no-cloud-offers"
	for _, setup := range []*SidecarCloudSetup{local, remote} {
		callback, answer := testCloudCallback[*SidecarCloudPlan](t)
		setup.Plan(notOffered, callback)
		if plan, err := answer(); plan != nil || sidecarCloudCodeOf(err) != sidecar.CloudCodeNotOffered {
			t.Fatalf("a region not offered: %+v, %v", plan, err)
		}
	}

	// the sign-in, through the app's browser seam; the daemon's wizard keeps the credential for the new stack
	stackId := world.adapter.newStackId
	for _, setup := range []*SidecarCloudSetup{remote, local} {
		result := testCloudResult(t, func(callback SidecarResultCallback) { setup.SignIn(sidecar.CloudGcp, callback) })
		keep(result)
		if !result.Ok || result.Value != testCloudAccount {
			t.Fatalf("SignIn: %+v", result)
		}
	}
	if len(world.host.opened) != 2 {
		t.Fatalf("the browser seam opened %d pages", len(world.host.opened))
	}
	world.madeStack(t, stackId)

	// the stack's state, alike
	same := func(when string) string {
		t.Helper()
		localJson, err := testCloudResourceJson(t, local, stackId)
		if err != nil {
			t.Fatalf("%s: the local read: %v", when, err)
		}
		remoteJson, err := testCloudResourceJson(t, remote, stackId)
		if err != nil {
			t.Fatalf("%s: the remote read: %v", when, err)
		}
		if localJson != remoteJson {
			t.Fatalf("%s: local %s, remote %s", when, localJson, remoteJson)
		}
		answers = append(answers, localJson)
		return localJson
	}
	if running := same("made"); !strings.Contains(running, `"state":"running"`) || !strings.Contains(running, `"account":"synthetic-project"`) ||
		!strings.Contains(running, `"disk_byte_count":21474836480`) {
		t.Fatalf("the made stack: %s", running)
	}

	// the person's acts, each through one backend, seen by the other
	resourceId := sidecarIdOfValue(stackId)
	act := func(name string, run func(callback SidecarResultCallback)) {
		t.Helper()
		result := testCloudResult(t, run)
		keep(result)
		if !result.Ok {
			t.Fatalf("%s: %+v", name, result)
		}
	}
	act("Stop", func(callback SidecarResultCallback) { remote.Stop(resourceId, callback) })
	if stopped := same("stopped"); !strings.Contains(stopped, `"state":"stopped"`) {
		t.Fatalf("the stopped stack: %s", stopped)
	}
	act("Resize", func(callback SidecarResultCallback) { remote.Resize(resourceId, "cpu-4", 30<<30, callback) })
	if resized := same("resized"); !strings.Contains(resized, `"size":"cpu-4"`) || !strings.Contains(resized, `"disk_byte_count":32212254720`) {
		t.Fatalf("the resized stack: %s", resized)
	}
	shrunk := testCloudResult(t, func(callback SidecarResultCallback) { local.Resize(resourceId, "cpu-4", 10<<30, callback) })
	if shrunk.Ok || shrunk.Code != sidecar.CloudCodeInvalid {
		t.Fatalf("a shrinking disk: %+v", shrunk)
	}
	act("Start", func(callback SidecarResultCallback) { local.Start(resourceId, callback) })
	if started := same("started"); !strings.Contains(started, `"state":"running"`) {
		t.Fatalf("the started stack: %s", started)
	}
	act("Delete", func(callback SidecarResultCallback) { remote.Delete(resourceId, false, callback) })
	for _, setup := range []*SidecarCloudSetup{local, remote} {
		if _, err := testCloudResourceJson(t, setup, stackId); sidecarCloudCodeOf(err) != sidecar.CloudCodeUnknownStack {
			t.Fatalf("the deleted stack: %v", err)
		}
	}

	// Delete dropped this device's only credential, so both inventories are empty.
	for _, setup := range []*SidecarCloudSetup{local, remote} {
		callback, answer := testCloudCallback[*SidecarCloudResourceList](t)
		setup.Status(callback)
		if list, err := answer(); err != nil || list == nil || list.Len() != 0 {
			t.Fatalf("Status: %+v, %v", list, err)
		}
	}

	for _, answer := range append(answers, localOffers, remoteOffers) {
		if strings.Contains(answer, testCloudCanary) {
			t.Fatalf("an answer carries the credential's identifiers: %s", answer)
		}
	}
	// the cloud took every act under this device's credential
	for _, call := range world.adapter.taken() {
		if !strings.HasSuffix(call, " "+testCloudAccount) {
			t.Fatalf("a call the cloud took without the device's credential: %s", call)
		}
	}
}

// The daemon refuses each act sent unconfirmed and takes the reads as they are; the app's acts go confirmed, and a
// create on a plan reaches the wizard, which answers this core's refusal (it mints no invite here) rather than the
// daemon's confirmation gate.
func TestSidecarCloudSetupActsConfirmed(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	remote := world.remote.CloudSetup()
	stackId := world.adapter.newStackId
	if result := testCloudResult(t, func(callback SidecarResultCallback) { remote.SignIn(sidecar.CloudGcp, callback) }); !result.Ok {
		t.Fatalf("SignIn: %+v", result)
	}
	world.madeStack(t, stackId)
	ctx := context.Background()
	for _, act := range []struct {
		method string
		params any
	}{
		{method: sidecarControlMethodCloudStop, params: &sidecarControlCloudStackParams{StackId: &stackId}},
		{method: sidecarControlMethodCloudStart, params: &sidecarControlCloudStackParams{StackId: &stackId}},
		{method: sidecarControlMethodCloudUpdate, params: &sidecarControlCloudStackParams{StackId: &stackId}},
		{method: sidecarControlMethodCloudResize, params: &sidecarControlCloudResizeParams{StackId: stackId, Shape: "cpu-4"}},
		{method: sidecarControlMethodCloudDelete, params: &sidecarControlCloudDeleteParams{StackId: stackId}},
		{method: sidecarControlMethodCloudCreate, params: &sidecarControlCloudCreateParams{CloudCreateParams: sidecar.CloudCreateParams{
			Plan: sidecar.CloudPlanArgs{Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindIndexer, Shape: "cpu-2", Region: "us-central1"}}}},
	} {
		var reply json.RawMessage
		err := world.backend.call(ctx, act.method, act.params, false, &reply)
		var refusal *sidecarControlError
		if !errors.As(err, &refusal) || refusal.Code != sidecar.DaemonRpcConfirmationRequired {
			t.Errorf("%s unconfirmed: %v", act.method, err)
		}
	}
	// nothing of it reached the cloud: the VM still runs, its record stands
	if resource, err := testCloudResourceJson(t, remote, stackId); err != nil || !strings.Contains(resource, `"state":"running"`) {
		t.Fatalf("after the refused acts: %s, %v", resource, err)
	}
	// a read goes unconfirmed and is answered
	var offers json.RawMessage
	if err := world.backend.call(ctx, sidecarControlMethodCloudClouds, &sidecarControlCloudStackParams{}, false, &offers); err != nil {
		t.Fatalf("an unconfirmed read: %v", err)
	}

	// the app's acts go confirmed and are taken
	resourceId := sidecarIdOfValue(stackId)
	// a plain cloud indexer has no image update, which reaches the app as the wizard's own refusal
	if result := testCloudResult(t, func(callback SidecarResultCallback) { remote.Update(resourceId, callback) }); result.Ok || result.Code != sidecar.CloudCodeNotOffered {
		t.Fatalf("Update of a plain indexer: %+v", result)
	}
	if result := testCloudResult(t, func(callback SidecarResultCallback) { remote.Stop(resourceId, callback) }); !result.Ok {
		t.Fatalf("Stop: %+v", result)
	}
	if resource, err := testCloudResourceJson(t, remote, stackId); err != nil || !strings.Contains(resource, `"state":"stopped"`) {
		t.Fatalf("after Stop: %s, %v", resource, err)
	}
	wake := make(chan time.Time)
	close(wake)
	remote.after = func(time.Duration) <-chan time.Time { return wake }
	listener := newTestCloudListener()
	remote.Create(testCloudPlan(t, remote, testCloudSpec()).PlanId, listener)
	// Read the retained first step after the refusal, as an app catching up on both callbacks would.
	first := listener.next(t)
	failed := listener.next(t)
	if first.State != sidecarCloudStateCreating || first.Step != sidecar.CloudStepInvite || first.Message != "" || first.Code != "" ||
		first.ResourceId == nil || failed.ResourceId == nil || *first.ResourceId != *failed.ResourceId {
		t.Fatalf("the create's first step: %+v", first)
	}
	if failed.State != sidecarCloudStateFailed || failed.Step != sidecar.CloudStepInvite ||
		strings.Contains(failed.Message, "confirmation") || !strings.Contains(failed.Message, "invite minter") {
		t.Fatalf("the create on a daemon that mints no invite: %+v", failed)
	}
}

// A second sign-in on the same device keeps the same single fingerprint for cleanup.
func TestSidecarCloudSignInRecordsDevice(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	id := sidecar.NewId()
	credential := &sidecar.CloudCredential{StackId: id, Cloud: sidecar.CloudGcp, Account: testCloudAccount}
	if err := world.adapter.credentials.Put(credential); err != nil {
		t.Fatal(err)
	}
	world.madeStack(t, id)
	for _, setup := range []*SidecarCloudSetup{world.local.CloudSetup(), world.remote.CloudSetup()} {
		if err := world.adapter.credentials.Delete(id); err != nil {
			t.Fatal(err)
		}
		result := testCloudResult(t, func(callback SidecarResultCallback) {
			setup.SignInTo(sidecarIdOfValue(id), callback)
		})
		if !result.Ok {
			t.Fatalf("sign-in refused with %s", result.Code)
		}
		identity, err := world.adapter.keyring.Identity(id, world.core.Identity().SidecarId, false)
		if err != nil {
			t.Fatal(err)
		}
		read, err := world.stacks.Read(t.Context(), id)
		if err != nil || read.Record == nil || len(read.Record.Devices) != 1 ||
			read.Record.Devices[0].SidecarId != identity.SidecarId ||
			read.Record.Devices[0].CertificateSha256 != identity.CertificateSha256 {
			t.Fatalf("the signed-in device needs one matching recorded certificate, read error %v", err)
		}
	}
}
