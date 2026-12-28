//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The person's own cloud as the pages ask it, over a daemon that a test answers for.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func newTestCloudCoreSource(t *testing.T, handle func(method string, params json.RawMessage) (any, error)) (*sidecarCloudCoreSource, *testCloudDaemon) {
	t.Helper()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		return handle(method, params)
	})
	owner := newTestEnrolledSidecar(t)
	func() {
		owner.stateLock.Lock()
		defer owner.stateLock.Unlock()
		owner.cloudSetup = newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, owner)
	}()
	return &sidecarCloudCoreSource{owner: owner}, daemon
}

func testCloudStack(kindId string) *sidecar.CloudStackStatus {
	stackId, sidecarId := sidecar.NewId(), sidecar.NewId()
	return &sidecar.CloudStackStatus{
		StackId: stackId,
		Record: &sidecar.CloudStackRecord{
			StackId: stackId, Cloud: sidecar.CloudGcp, Kind: kindId, Shape: "cpu-2", Region: "us-central1", MachineType: "n2d-standard-2",
			DataDiskGiB: 20, Store: true, Step: sidecar.CloudStepDesignate, SidecarId: &sidecarId,
			Resources: &sidecar.CloudStackResources{Account: "synthetic-project"},
		},
	}
}

// What the clouds offer is read as the wizard answers it, and a store on this
// device is one a machine can take.
func TestSidecarCloudSourceReads(t *testing.T) {
	source, daemon := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		return []*sidecar.CloudOffer{{
			Cloud: sidecar.CloudGcp, Kinds: []string{sidecar.CloudKindIndexer}, Shapes: []string{"cpu-2"},
			MachineTypes: map[string]string{"cpu-2": "n2d-standard-2"}, SignIn: true,
		}}, nil
	})
	reading, err := source.reading(context.Background())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(reading.listed), 1)
	connect.AssertEqual(t, reading.listed[0].cloudId, SidecarCloudGoogle)
	connect.AssertEqual(t, reading.listed[0].signsIn, true)
	connect.AssertEqual(t, reading.unhosted, true)
	connect.AssertEqual(t, daemon.methods(), []string{sidecarControlMethodCloudClouds})
	connect.AssertEqual(t, len(source.signInCloudIds()), 0)
}

// A machine may hold the network's storage only where this device holds it and
// the core says that its files can move there. One that doesn't know the question
// says no (owner decision 1481).
func TestSidecarCloudSourceHoldsNoStoreWithoutTheCoresWord(t *testing.T) {
	for _, one := range []struct {
		name   string
		mode   string
		stores []bool
		holds  bool
	}{
		{name: "this device's, and files can't move", mode: SidecarStorageStoreIsland, stores: []bool{false, false}},
		{name: "this device's, and files can move", mode: SidecarStorageStoreIsland, stores: []bool{false, true}, holds: true},
		{name: "another device's", mode: SidecarStorageStoreNetwork, stores: []bool{true, true}},
		{name: "ours", mode: SidecarStorageStoreHosted, stores: []bool{true, true}},
	} {
		source, _ := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
			offers := []*sidecar.CloudOffer{}
			for i, cloud := range []string{sidecar.CloudAws, sidecar.CloudGcp} {
				offers = append(offers, &sidecar.CloudOffer{Cloud: cloud, Kinds: []string{sidecar.CloudKindIndexer}, Shapes: []string{"cpu-2"}, SignIn: true, Store: one.stores[i]})
			}
			return offers, nil
		})
		backend := newTestStorageBackend()
		backend.statusValue = &SidecarStorageStatus{Mode: one.mode, HolderThis: one.mode == SidecarStorageStoreIsland, StoreByteCount: 12 << 30}
		storage := newTestStorage(t, backend, nil)
		func() {
			source.owner.stateLock.Lock()
			defer source.owner.stateLock.Unlock()
			source.owner.storage = storage
		}()
		reading, err := source.reading(t.Context())
		if err != nil {
			t.Fatalf("%s: %v", one.name, err)
		}
		// the machine itself stays on offer
		if reading.canHoldStore != one.holds || len(reading.listed) != 2 || reading.storeByteCount != 12<<30 {
			t.Errorf("%s: %+v", one.name, reading)
		}
	}
}

// A cloud this build offers none of is not there, and a refusal keeps its id
// and its own words.
func TestSidecarCloudSourceRefusals(t *testing.T) {
	refusal := ""
	source, _ := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		return nil, errors.New(refusal)
	})
	refusal = "CLOUD_NOT_OFFERED: no cloud here"
	_, err := source.reading(context.Background())
	var unread *sidecarReadError
	if !errors.As(err, &unread) || unread.state != SidecarReadUnavailable || unread.id != SidecarCloudErrorNotOffered {
		t.Fatalf("a cloud not offered: %v", err)
	}

	refusal = "CLOUD_HOLDS_STORE: this machine holds the network's store"
	_, err = source.erase(context.Background(), sidecar.NewId().String(), false, false)
	var refused *sidecarCloudRefusal
	if !errors.As(err, &refused) || refused.id != "CLOUD_HOLDS_STORE" || refused.text != "this machine holds the network's store" {
		t.Fatalf("a refused delete: %#v", err)
	}

	// a key that is no machine's asks nothing
	if _, err := source.machine(context.Background(), "not a key"); !errors.As(err, &unread) {
		t.Fatalf("a machine of no key: %v", err)
	}
}

// Each machine is shown as the cloud and its record have it, and each act on one
// goes to the daemon once, confirmed, with what the person chose.
func TestSidecarCloudSourceMachines(t *testing.T) {
	indexer, enclave := testCloudStack(sidecar.CloudKindIndexer), testCloudStack(sidecar.CloudKindAgentsEnclave)
	indexer.Vm = &sidecar.CloudVmStatus{State: "stopped"}
	source, daemon := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case sidecarControlMethodCloudStacks:
			return []*sidecar.CloudStackStatus{indexer, enclave}, nil
		case sidecarControlMethodCloudStatus:
			return enclave, nil
		case sidecarControlMethodCloudStart, sidecarControlMethodCloudResize, sidecarControlMethodCloudDelete:
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected " + method)
	})
	ctx := context.Background()
	machines, err := source.machines(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(machines), 2)
	first := machines[0]
	connect.AssertEqual(t, first.Key, indexer.StackId.String())
	connect.AssertEqual(t, first.StateId, SidecarCloudMachineStopped)
	connect.AssertEqual(t, first.AccountName, "synthetic-project")
	connect.AssertEqual(t, first.DiskByteCount, int64(20<<30))
	connect.AssertEqual(t, first.HoldsStore, true)
	connect.AssertEqual(t, first.ConfidentialId, "")
	connect.AssertEqual(t, machines[1].ConfidentialId, "sev-snp")
	machine, err := source.machine(ctx, enclave.StackId.String())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, machine.Key, enclave.StackId.String())

	connect.AssertEqual(t, source.start(ctx, first.Key), nil)
	connect.AssertEqual(t, source.resize(ctx, first.Key, "cpu-4", 40), nil)
	_, err = source.erase(ctx, first.Key, true, false)
	connect.AssertEqual(t, err, nil)
	calls := daemon.taken()[2:]
	connect.AssertEqual(t, len(calls), 3)
	if slices.ContainsFunc(calls, func(call testComputeDaemonCall) bool { return !call.confirmed }) {
		t.Fatal("an act went without the person's confirmation")
	}
	resize := &sidecarControlCloudResizeParams{}
	connect.AssertEqual(t, json.Unmarshal(calls[1].params, resize), nil)
	connect.AssertEqual(t, resize.StackId, indexer.StackId)
	connect.AssertEqual(t, resize.Shape, "cpu-4")
	connect.AssertEqual(t, resize.DataDiskGiB, int64(40))
	remove := &sidecarControlCloudDeleteParams{}
	connect.AssertEqual(t, json.Unmarshal(calls[2].params, remove), nil)
	connect.AssertEqual(t, remove.DeleteStore, true)
	connect.AssertEqual(t, remove.Removed, false)

	_, err = source.erase(ctx, first.Key, false, true)
	connect.AssertEqual(t, err, nil)
	calls = daemon.taken()[5:]
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].confirmed, true)
	remove = &sidecarControlCloudDeleteParams{}
	connect.AssertEqual(t, json.Unmarshal(calls[0].params, remove), nil)
	connect.AssertEqual(t, remove.StackId, indexer.StackId)
	connect.AssertEqual(t, remove.Removed, true)
}

// A machine that only a removed device wrote down has no record of its own: it is
// shown from the list as that device wrote it, never as deleted, and leaves it by
// one confirmed call.
func TestSidecarCloudSourceUnchecked(t *testing.T) {
	written := testCloudStack(sidecar.CloudKindIndexer)
	claimed := &sidecar.CloudStackStatus{
		StackId: written.StackId, Code: sidecar.CloudCodeUnchecked, Message: "nobody has checked it",
		Claim: &sidecar.CloudStackClaim{Record: written.Record, SidecarId: sidecar.NewId(), TimeMillis: 70, ConsoleUrl: "https://console.invalid/stack"},
	}
	source, daemon := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case sidecarControlMethodCloudStacks:
			return []*sidecar.CloudStackStatus{claimed}, nil
		case sidecarControlMethodCloudStatus:
			return nil, errors.New(sidecar.CloudCodeUnchecked + ": nobody has checked it")
		case sidecarControlMethodCloudForget:
			return map[string]any{}, nil
		}
		return nil, errors.New("unexpected " + method)
	})
	ctx := context.Background()
	key := written.StackId.String()
	machine, err := source.machine(ctx, key)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, machine.Key, key)
	connect.AssertEqual(t, machine.IsUnchecked, true)
	connect.AssertEqual(t, machine.StateId, SidecarCloudMachineFailed)
	connect.AssertEqual(t, machine.ErrorId, sidecar.CloudCodeUnchecked)
	connect.AssertEqual(t, machine.CloudId, SidecarCloudGoogle)
	connect.AssertEqual(t, machine.AccountName, "synthetic-project")
	connect.AssertEqual(t, machine.ByDeviceId, claimed.Claim.SidecarId.String())
	connect.AssertEqual(t, machine.ByTimeMillis, int64(70))
	connect.AssertEqual(t, machine.ConsoleUrl, "https://console.invalid/stack")

	before := len(daemon.taken())
	connect.AssertEqual(t, source.forget(ctx, key), nil)
	calls := daemon.taken()[before:]
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].method, sidecarControlMethodCloudForget)
	connect.AssertEqual(t, calls[0].confirmed, true)
	params := &sidecarControlCloudStackParams{}
	connect.AssertEqual(t, json.Unmarshal(calls[0].params, params), nil)
	connect.AssertEqual(t, *params.StackId, written.StackId)
}

// The enclaves left unfinished are asked for alone, which reads no cloud, and an
// older daemon's answer of every machine is no reason to show the others. Among
// all the machines such a one says that it failed, whatever its cloud says.
func TestSidecarCloudSourceUnfinished(t *testing.T) {
	whole, cut := testCloudStack(sidecar.CloudKindAgentsEnclave), testCloudStack(sidecar.CloudKindAgentsEnclave)
	cut.Unfinished, cut.Record.Step = true, sidecar.CloudStepEvidence
	cut.Vm = &sidecar.CloudVmStatus{State: "running"}
	// where it was going is all that is known of one that was cut off while it was being made
	cut.Record.Resources, cut.Record.Planned = nil, cut.Record.Resources
	source, daemon := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		return []*sidecar.CloudStackStatus{whole, cut}, nil
	})
	unfinished, err := source.unfinished(context.Background())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(unfinished), 1)
	connect.AssertEqual(t, unfinished[0].Key, cut.StackId.String())
	connect.AssertEqual(t, unfinished[0].IsUnfinished, true)
	connect.AssertEqual(t, unfinished[0].AccountName, "synthetic-project")
	asked := &sidecar.DaemonCloudStacksParams{}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].method, sidecar.DaemonMethodCloudStacks)
	connect.AssertEqual(t, json.Unmarshal(calls[0].params, asked), nil)
	connect.AssertEqual(t, asked.UnfinishedOnly, true)

	machines, err := source.machines(context.Background())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(machines), 2)
	connect.AssertEqual(t, machines[0].IsUnfinished, false)
	connect.AssertEqual(t, machines[1].IsUnfinished, true)
	connect.AssertEqual(t, machines[1].StateId, SidecarCloudMachineFailed)
}

// A price is of the machine and the disk asked for, and its plan is made once.
func TestSidecarCloudSourceMakes(t *testing.T) {
	stack := testCloudStack(sidecar.CloudKindIndexer)
	diskGib := int64(0)
	source, _ := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case sidecarControlMethodCloudPlan:
			args := &sidecar.CloudPlanArgs{}
			if err := json.Unmarshal(params, args); err != nil {
				return nil, err
			}
			if diskGib != 0 {
				args.DataDiskGiB = diskGib
			}
			return testCloudPlanReply(args), nil
		case sidecarControlMethodCloudCreate:
			request := &sidecar.CloudCreateParams{}
			if err := json.Unmarshal(params, request); err != nil {
				return nil, err
			}
			// the daemon makes the machine it was given the id of
			stack.Record.StackId = *request.NewStackId
			return &sidecar.CloudCreateResult{Record: stack.Record}, nil
		}
		return nil, errors.New("unexpected " + method)
	})
	ctx := context.Background()
	choice := SidecarCloudChoice{
		CloudId: SidecarCloudGoogle, KindId: SidecarCloudKindIndexer, RegionId: "us-central1", SizeId: "cpu-2", DiskGib: 20,
	}
	priced, err := source.price(ctx, choice, []string{"search"})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, priced.price.MonthlyMicros, int64(37_230_000))
	connect.AssertEqual(t, priced.price.DiskMicros, int64(730_000))

	states := []string{}
	tell := func(machine *SidecarCloudMachine) { states = append(states, machine.StateId) }
	connect.AssertEqual(t, source.create(ctx, priced.planId, tell), nil)
	connect.AssertEqual(t, states[len(states)-1], SidecarCloudMachineRunning)
	states = nil
	connect.AssertEqual(t, source.create(ctx, priced.planId, tell), nil)
	connect.AssertEqual(t, states, []string{SidecarCloudMachineFailed})

	diskGib = 50
	if _, err := source.price(ctx, choice, nil); err == nil {
		t.Fatal("a price of another disk was given")
	}
}

// A page that goes away waits for no answer.
func TestSidecarCloudSourceStops(t *testing.T) {
	asked, answered := make(chan struct{}), make(chan struct{})
	source, _ := newTestCloudCoreSource(t, func(method string, params json.RawMessage) (any, error) {
		close(asked)
		<-answered
		return []*sidecar.CloudOffer{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	ends := make(chan error, 1)
	go func() {
		_, err := source.reading(ctx)
		ends <- err
	}()
	<-asked
	cancel()
	connect.AssertEqual(t, <-ends, context.Canceled)
	close(answered)
}
