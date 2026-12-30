package sdk

// Each app refreshes its bundled space at launch with its build's values
// (UpdateNetworkSpace on Android and Apple, UpdateNetworkSpaceValues on
// Windows and Linux), on the thread that starts it. On Android that is the
// startup thread a boot broadcast waits for. The refresh rebuilt the space
// whatever the values, so every launch built a second space beside the one
// the manager had just loaded -- its strategy, directory, local state and
// extender workers -- and closed the first. Play Android vitals (12-10 to
// 12-16) had that thread inside updateNetworkSpace, parked while the Go
// collector ran, when a boot broadcast held for the startup was declared not
// responding (crash cause A20). A refresh that leaves the values as they are
// keeps the space.

import (
	"context"
	"reflect"
	"testing"
)

// The update callback of the apps' gomobile form.
type testingNetworkSpaceUpdate func(values *NetworkSpaceValues)

func (self testingNetworkSpaceUpdate) Update(values *NetworkSpaceValues) {
	self(values)
}

func testingRefreshKey() *NetworkSpaceKey {
	return NewNetworkSpaceKey("refresh.example", "test")
}

// the build's values of the bundled space, as each app writes them
func testingRefreshValues(values *NetworkSpaceValues) {
	values.EnvSecret = "synthetic-env-secret"
	values.Bundled = true
	values.NetExposeServerIps = true
	values.LinkHostName = "link.refresh.example"
	values.Store = "synthetic-store"
	values.SsoGoogle = true
}

// A launch: a manager loads the space an earlier launch stored.
func testingRefreshLaunch(t *testing.T) (*NetworkSpaceManager, *NetworkSpace) {
	t.Helper()
	storagePath := t.TempDir()
	setup := NewNetworkSpaceManager(storagePath)
	created := setup.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(testingRefreshValues))
	if created == nil {
		t.Fatal("the bundled space was not created")
	}
	setup.SetActiveNetworkSpace(created)
	setup.Close()

	manager := NewNetworkSpaceManager(storagePath)
	t.Cleanup(manager.Close)
	loaded := manager.GetNetworkSpace(testingRefreshKey())
	if loaded == nil {
		t.Fatal("the stored space did not load")
	}
	if manager.GetActiveNetworkSpace() != loaded {
		t.Fatal("the stored space did not load active")
	}
	return manager, loaded
}

func TestNetworkSpaceManagerUnchangedRefreshKeepsTheLoadedSpace(t *testing.T) {
	manager, loaded := testingRefreshLaunch(t)
	changes := &testingNetworkSpacesChangeCounter{}
	manager.AddNetworkSpacesChangeListener(changes)
	activeChanges := &testingActiveNetworkSpaceRecorder{}
	manager.AddActiveNetworkSpaceChangeListener(activeChanges)

	// the launch refresh, in the gomobile form android and apple call
	refreshed := manager.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(testingRefreshValues))
	if refreshed != loaded {
		t.Fatalf("the refresh built another space: got %p, loaded %p", refreshed, loaded)
	}
	if err := loaded.ctx.Err(); err != nil {
		t.Fatalf("the refresh closed the loaded space: %v", err)
	}

	// and in the values form windows and linux call, with the stored values
	values := loaded.valuesCopy()
	refreshed = manager.UpdateNetworkSpaceValues(testingRefreshKey(), &values)
	if refreshed != loaded {
		t.Fatalf("the values refresh built another space: got %p, loaded %p", refreshed, loaded)
	}
	if err := loaded.ctx.Err(); err != nil {
		t.Fatalf("the values refresh closed the loaded space: %v", err)
	}

	// and with empty lists where the stored values have none, as values that
	// crossed the c abi can have: the manager stores the same document
	values.ExtenderHosts = []string{}
	values.ControlDohUrlsIpv4 = []string{}
	values.ExtenderSeedMirrors = []ExtenderSeedMirrorValue{}
	refreshed = manager.UpdateNetworkSpaceValues(testingRefreshKey(), &values)
	if refreshed != loaded {
		t.Fatalf("a values refresh with empty lists built another space: got %p, loaded %p", refreshed, loaded)
	}

	if count := changes.count.Load(); count != 0 {
		t.Fatalf("an unchanged refresh reported %d space changes", count)
	}
	if count := activeChanges.count.Load(); count != 0 {
		t.Fatalf("an unchanged refresh reported %d active space changes", count)
	}
	if manager.GetNetworkSpace(testingRefreshKey()) != loaded || manager.GetActiveNetworkSpace() != loaded {
		t.Fatal("the manager no longer holds the loaded space")
	}
}

// The refresh still rebuilds when the build's values differ from the stored
// ones, as after an app update that changes them: the replacement is stored
// and active, and the loaded space closes.
func TestNetworkSpaceManagerChangedRefreshRebuildsTheSpace(t *testing.T) {
	manager, loaded := testingRefreshLaunch(t)
	changes := &testingNetworkSpacesChangeCounter{}
	manager.AddNetworkSpacesChangeListener(changes)

	refreshed := manager.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(func(values *NetworkSpaceValues) {
		testingRefreshValues(values)
		values.LinkHostName = "link2.refresh.example"
	}))
	if refreshed == nil || refreshed == loaded {
		t.Fatalf("a changed refresh kept the space: got %p, loaded %p", refreshed, loaded)
	}
	if loaded.ctx.Err() == nil {
		t.Fatal("the replaced space is still running")
	}
	if manager.GetNetworkSpace(testingRefreshKey()) != refreshed || manager.GetActiveNetworkSpace() != refreshed {
		t.Fatal("the replacement is not the stored, active space")
	}
	if got := refreshed.GetLinkHostName(); got != "link2.refresh.example" {
		t.Fatalf("link host name = %q", got)
	}
	if count := changes.count.Load(); count != 1 {
		t.Fatalf("a changed refresh reported %d space changes, want 1", count)
	}
}

// An update written through a value's pointer, which the update's copy of the
// values shares with the space, is a change.
func TestNetworkSpaceManagerRefreshThroughAPointerRebuildsTheSpace(t *testing.T) {
	manager, loaded := testingRefreshLaunch(t)
	refreshed := manager.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(func(values *NetworkSpaceValues) {
		values.SnChain = &SnChainSettings{ChainId: 1}
	}))
	if refreshed == nil || refreshed == loaded {
		t.Fatalf("setting a value kept the space: got %p, loaded %p", refreshed, loaded)
	}
	loaded = refreshed

	refreshed = manager.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(func(values *NetworkSpaceValues) {
		values.SnChain.ChainId = 2
	}))
	if refreshed == nil || refreshed == loaded {
		t.Fatalf("a write through the chain settings' pointer kept the space: got %p, loaded %p", refreshed, loaded)
	}
	if got := refreshed.valuesCopy().SnChain.ChainId; got != 2 {
		t.Fatalf("the replacement's chain id = %d, want 2", got)
	}
	// the update wrote to its own copy, not to the space it replaced
	if got := loaded.valuesCopy().SnChain.ChainId; got != 1 {
		t.Fatalf("the write reached the replaced space's values: chain id = %d", got)
	}
}

// A space an update reads after its manager closed is not kept: the update
// answers nil, as it did.
func TestNetworkSpaceManagerUnchangedRefreshAfterCloseIsNil(t *testing.T) {
	manager, _ := testingRefreshLaunch(t)
	manager.Close()
	if refreshed := manager.UpdateNetworkSpace(testingRefreshKey(), testingNetworkSpaceUpdate(testingRefreshValues)); refreshed != nil {
		t.Fatalf("a closed manager refreshed a space: %p", refreshed)
	}
}

// The ios packet tunnel extension's path: a manager loads the stored space with
// no active selection, then imports that space with the values it already
// stores. The import keeps the space, and still restores the space's persisted
// control ip family policy, as the rebuild it used to make did.
func TestNetworkSpaceManagerUnchangedImportRestoresThePolicy(t *testing.T) {
	defer SetControlIpFamilyPolicy(IpFamilyPolicyAuto)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	storagePath := t.TempDir()
	key := *NewNetworkSpaceKey("import.refresh.example", "main")
	seedPersistedControlIpFamilyPolicy(t, ctx, storagePath, &key, IpFamilyPolicyForce6)
	writeNetworkSpaceIndex(t, storagePath, []NetworkSpaceKey{key}, nil)

	SetControlIpFamilyPolicy(IpFamilyPolicyAuto)
	manager := newNetworkSpaceManagerWithContext(ctx, storagePath)
	defer manager.Close()
	loaded := manager.GetNetworkSpace(&key)
	if loaded == nil || manager.GetActiveNetworkSpace() != nil {
		t.Fatal("the stored space did not load, or loaded active")
	}
	if got := GetControlIpFamilyPolicy(); got != IpFamilyPolicyAuto {
		t.Fatalf("policy is %d before the import, want auto: nothing is active", got)
	}

	networkSpaceJson, err := loaded.ToJson()
	if err != nil {
		t.Fatal(err)
	}
	imported, err := manager.ImportNetworkSpaceFromJson(networkSpaceJson)
	if err != nil {
		t.Fatal(err)
	}
	if imported != loaded {
		t.Fatalf("the unchanged import built another space: got %p, loaded %p", imported, loaded)
	}
	if got := GetControlIpFamilyPolicy(); got != IpFamilyPolicyForce6 {
		t.Fatalf("policy is %d after the import, want force6", got)
	}
}

// Fills v with values other than the zero: a pointer with a new value, a slice
// with one element. A kind it does not know fails the test.
func testingFillNonZero(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("synthetic")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		testingFillNonZero(t, v.Elem(), path)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		testingFillNonZero(t, v.Index(0), path+"[0]")
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				testingFillNonZero(t, v.Field(i), path+"."+v.Type().Field(i).Name)
			}
		}
	default:
		t.Fatalf("%s is a %s: copy it in networkSpaceValuesDeepCopy and fill it here", path, v.Kind())
	}
}

// Fails when a and b share a pointer target or a slice's elements, at any depth.
func testingAssertSharesNothing(t *testing.T, a reflect.Value, b reflect.Value, path string) {
	t.Helper()
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return
		}
		if a.Pointer() == b.Pointer() {
			t.Fatalf("the copy shares %s with the values", path)
		}
		testingAssertSharesNothing(t, a.Elem(), b.Elem(), path)
	case reflect.Slice:
		if a.Len() == 0 || b.Len() == 0 {
			return
		}
		if a.Pointer() == b.Pointer() {
			t.Fatalf("the copy shares the elements of %s with the values", path)
		}
		for i := 0; i < a.Len() && i < b.Len(); i++ {
			testingAssertSharesNothing(t, a.Index(i), b.Index(i), path+"[]")
		}
	case reflect.Map:
		if !a.IsNil() && a.Pointer() == b.Pointer() {
			t.Fatalf("the copy shares %s with the values", path)
		}
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			testingAssertSharesNothing(t, a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name)
		}
	}
}

// The update hands its callback a copy that shares nothing with the running
// space's values, so a write through the copy reaches neither the space nor
// the comparison the update makes. A value added to NetworkSpaceValues that
// the copy shares fails here.
func TestNetworkSpaceValuesDeepCopySharesNothing(t *testing.T) {
	var values NetworkSpaceValues
	testingFillNonZero(t, reflect.ValueOf(&values).Elem(), "NetworkSpaceValues")
	// the chain settings' list is not exported
	values.SnChain.AddRpcUrl("https://rpc.refresh.example")

	c := networkSpaceValuesDeepCopy(&values)
	if !reflect.DeepEqual(values, c) {
		t.Fatal("the copy differs from the values")
	}
	if !networkSpaceValuesEqual(&values, &c) {
		t.Fatal("the copy stores differently from the values")
	}
	testingAssertSharesNothing(t, reflect.ValueOf(values), reflect.ValueOf(c), "NetworkSpaceValues")
}
