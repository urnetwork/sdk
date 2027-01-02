package main

// sdk.Sidecar's C ABI (SDK-M8-06; sidecar §18.5's Gate table, R-SDK-5, D-SDK-2, D-SDK-15, D-SDK-30): its handle types
// cross as opaque handles with every exported method but the Go-only ones, which are skipped by name; its data types
// cross as json, its lists as json arrays; its listeners and the app's interfaces as function pointers; and
// SidecarSettings decodes over DefaultSidecarSettings. M10's SidecarSearch and SidecarSearchHandle (SDK-M10-01), the
// desktop's SidecarDiscovery and DESIGN-COMPUTE §15.3's wrappers have their rows in sidecarHandleTypes, and a later
// handle adds its own, this test failing until behavioralTypes has it; a Sidecar type with no json shape fails
// TestNoSidecarTypeCrossesAsAnEmptyJsonShape before that. The app's compute hosts are skipped by name, with the reason:
// the desktop apps this abi serves run those engines in ur daemon (DESIGN-COMPUTE §6.5, §25.5, §27.5).

import (
	"encoding/json"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sdk"
)

// The handles §18.5's Gate table names, and DESIGN-COMPUTE §15.3's, that the sdk declares now.
var sidecarHandleTypes = []string{
	"Sidecar",
	"SidecarEvs",
	"SidecarMail",
	"SidecarSockets",
	"SidecarSocketListener",
	"SidecarApprovals",
	"SidecarDirectory",
	"SidecarSearch",
	"SidecarFiles",
	"SidecarSearchHandle",
	// a desktop app's view of service discovery (§17.7.1, owner decision 778)
	"SidecarDiscovery",
	// DESIGN-COMPUTE §15.3's (CSURF-M11-01) and the support conversation's (§28.4)
	"SidecarAgents",
	"SidecarAutoApprovals",
	"SidecarCalendar",
	"SidecarCompute",
	"SidecarConnections",
	"SidecarEnclaves",
	"SidecarHarness",
	"SidecarHarnessPreferences",
	"SidecarHarnessRuns",
	"SidecarHarnessWork",
	"SidecarListeners",
	"SidecarModels",
	"SidecarPlans",
	"SidecarRedactions",
	"SidecarHumanInputViewController",
	"SidecarPrivateInputs",
	"SidecarPrivacyViewController",
	"SidecarRemoteHarnesses",
	"SidecarSshSession",
	"SidecarSupport",
	"SidecarConnectedApps",
	// the person's programs (DESIGN-COMPUTE §29.6; PROG-M13-06)
	"SidecarPrograms",
	"SidecarThreads",
	// Storage() (§18.5; owner decision 816)
	"SidecarStorage",
	"SidecarMigrations",
	"SidecarPairings",
	// the cloud setup wizard's calls (§18.5's CloudSetup(), D-SDK-38; STORAGE-814 T73)
	"SidecarCloudSetup",
}

// The Go-only members, each skipped by name with its reason.
var sidecarGoOnlyMethods = []string{
	"Sidecar.Core",
	"Sidecar.CloseAndWait",
	"SidecarSockets.ListenContext",
	"DeviceLocal.NewBridgeLink",
}

// The app's compute hosts' setters (DESIGN-COMPUTE §15.3), each skipped by name with its reason, and the hosts'
// interfaces, which no export takes.
var sidecarAppHostMethods = []string{
	"SidecarFiles.AttachEditorWithHost",
	"Sidecar.SetFileHost",
	"Sidecar.SetConnectHost",
	"Sidecar.SetLocalInferenceHost",
	"Sidecar.SetSafetyClassifierHost",
	// the app's web engines for Go apps (DESIGN-COMPUTE §58.4)
	"Sidecar.SetGoAppEngineHost",
	"Sidecar.SetGoAppEngineHostWithDownload",
	"Sidecar.GoToolchainPackPath",
	"Sidecar.SetGivenFolderHost",
}

var sidecarAppHostTypes = []string{
	"SidecarFileHost",
	"SidecarConnectHost",
	"SidecarLocalEngineArgs",
	"SidecarLocalInferenceHost",
	"SidecarLocalInferenceListener",
	"SidecarSafetyClassifierHost",
	"GoAppEngineHost",
	"GoAppEngine",
	"GoAppEngineListener",
	"SidecarGivenFolderHost",
}

// The storage hosts' seams (§18.7), a phone's: each setter skipped by name with its reason, and each
// seam's interface, which no export takes.
var sidecarStorageHostMethods = []string{
	"Sidecar.SetStorageFolders",
	"SidecarStorage.SetFolders",
	"SidecarStorage.SetBackupHost",
}

var sidecarStorageHostTypes = []string{
	"SidecarStorageFolders",
	"SidecarStorageBackupHost",
}

// Every handle crosses as a handle and emits each of its exported methods but the Go-only ones, which the generator
// skips by name, never as unmappable: a new method that does not map fails here rather than vanishing.
func TestSidecarHandlesCrossWithEveryMethod(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range sidecarHandleTypes {
		object := testingPreferenceType(t, g, name)
		if !behavioralTypes[name] {
			t.Errorf("%s is not a handle", name)
			continue
		}
		if info := g.classify(types.NewPointer(object.Type())); info.kind != kindHandle {
			t.Errorf("%s crosses as kind %d", name, info.kind)
		}
		g.emitType(object)
	}
	for _, qualified := range slices.Concat(sidecarGoOnlyMethods, sidecarAppHostMethods, sidecarStorageHostMethods) {
		if skipMethods[qualified] == "" {
			t.Errorf("%s is not skipped by name", qualified)
		}
	}
	for _, name := range sidecarHandleTypes {
		methods := types.NewMethodSet(types.NewPointer(testingPreferenceType(t, g, name).Type()))
		for i := 0; i < methods.Len(); i += 1 {
			method := methods.At(i).Obj()
			if !method.Exported() || skipMethods[name+"."+method.Name()] != "" {
				continue
			}
			_ = testingPreferenceExport(t, g, name, method.Name())
		}
	}
	for _, skipped := range g.skipped {
		if strings.HasPrefix(skipped.symbol, "Sidecar") && strings.HasPrefix(skipped.reason, "unmappable") {
			t.Errorf("%s does not map: %s", skipped.symbol, skipped.reason)
		}
	}
}

func TestSidecarRunWindowChecksHandleBeforeAllocatingCallback(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	window := testingPreferenceExport(t, g, "Sidecar", "RunWindow")

	var output strings.Builder
	g.hppCallable(&output, window, "Sidecar")
	wrapper := output.String()
	check := strings.Index(wrapper, "\tif (!handle()) {\n\t\treturn;\n\t}\n")
	allocation := strings.Index(wrapper, "new SidecarResultCallback(")
	dispatch := strings.Index(wrapper, "urnet_sidecar_run_window(handle()")
	if check < 0 || allocation <= check || dispatch <= allocation {
		t.Fatalf("RunWindow must check the handle before allocating and dispatching the callback:\n%s", wrapper)
	}
	if !strings.Contains(wrapper, "&detail::oneshot_sidecar_result") {
		t.Error("RunWindow must retain its self-deleting callback trampoline")
	}
}

// The accessor returns a handle and the listener transfers ownership only through its dedicated native entry.
func TestSidecarConnectedAppsListenerTransfersNativeCapture(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const controller = "SidecarConnectedApps"
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	g.emitType(testingPreferenceType(t, g, controller))
	open := testingPreferenceExport(t, g, "Sidecar", "ConnectedApps")
	if want := "uint64_t urnet_sidecar_connected_apps(uint64_t self);"; open.cDecl != want {
		t.Errorf("ConnectedApps declares %q, want %q", open.cDecl, want)
	}
	add := testingPreferenceExport(t, g, controller, "AddListener")
	wantDeclaration := "uint64_t " + sidecarConnectedAppsAddListenerCName +
		"(uint64_t self, urnet_sidecar_connected_apps_cb listener_on_connected_apps_changed, void* listener_user_data, urnet_sidecar_connected_apps_cb release_user_data);"
	if add.cDecl != wantDeclaration {
		t.Errorf("AddListener declares %q, want %q", add.cDecl, wantDeclaration)
	}
	if !strings.Contains(add.goCode, "cAddSidecarConnectedAppsListener(self, listener_on_connected_apps_changed, listener_user_data, release_user_data)") {
		t.Error("AddListener does not pass the release hook to the native subscription")
	}
	var wrapper strings.Builder
	g.hppCallable(&wrapper, add, controller)
	for _, want := range []string{
		"URNETWORK_SDK_INLINE Sub SidecarConnectedApps::addListener(SidecarConnectedAppsListener listener) const",
		"&detail::retained_sidecar_connected_apps, listener_fn.release()",
		"delete static_cast<SidecarConnectedAppsListener*>(user_data)",
	} {
		if !strings.Contains(wrapper.String(), want) {
			t.Errorf("AddListener C++ wrapper is missing %q", want)
		}
	}
}

// The sign-in accessor returns a handle, every action crosses as JSON text, and the listener transfers ownership only
// through its dedicated native entry.
func TestSidecarTlsSignInListenerTransfersNativeCapture(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const controller = "SidecarTlsSignIn"
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	g.emitType(testingPreferenceType(t, g, controller))
	open := testingPreferenceExport(t, g, "Sidecar", "TlsSignIn")
	if want := "uint64_t urnet_sidecar_tls_sign_in(uint64_t self);"; open.cDecl != want {
		t.Errorf("TlsSignIn declares %q, want %q", open.cDecl, want)
	}
	for method, want := range map[string]string{
		"State":      "char* urnet_sidecar_tls_sign_in_state(uint64_t self, char** out_error);",
		"Refresh":    "void urnet_sidecar_tls_sign_in_refresh(uint64_t self);",
		"SetRoutes":  "char* urnet_sidecar_tls_sign_in_set_routes(uint64_t self, const char* name, const char* routes_json, char** out_error);",
		"SetInvites": "char* urnet_sidecar_tls_sign_in_set_invites(uint64_t self, const char* name, const char* emails_json, char** out_error);",
		"SetSignIn":  "char* urnet_sidecar_tls_sign_in_set_sign_in(uint64_t self, const char* name, const char* audience, const char* visitors_pay, char** out_error);",
	} {
		if export := testingPreferenceExport(t, g, controller, method); export.cDecl != want {
			t.Errorf("%s declares %q, want %q", method, export.cDecl, want)
		}
	}
	add := testingPreferenceExport(t, g, controller, "AddListener")
	wantDeclaration := "uint64_t " + sidecarTlsSignInAddListenerCName +
		"(uint64_t self, urnet_sidecar_tls_sign_in_cb listener_on_tls_sign_in_changed, void* listener_user_data, urnet_sidecar_tls_sign_in_cb release_user_data);"
	if add.cDecl != wantDeclaration {
		t.Errorf("AddListener declares %q, want %q", add.cDecl, wantDeclaration)
	}
	if !strings.Contains(add.goCode, "cAddSidecarTlsSignInListener(self, listener_on_tls_sign_in_changed, listener_user_data, release_user_data)") {
		t.Error("AddListener does not pass the release hook to the native subscription")
	}
	var wrapper strings.Builder
	g.hppCallable(&wrapper, add, controller)
	for _, want := range []string{
		"URNETWORK_SDK_INLINE Sub SidecarTlsSignIn::addListener(SidecarTlsSignInListener listener) const",
		"&detail::retained_sidecar_tls_sign_in, listener_fn.release()",
		"delete static_cast<SidecarTlsSignInListener*>(user_data)",
	} {
		if !strings.Contains(wrapper.String(), want) {
			t.Errorf("AddListener C++ wrapper is missing %q", want)
		}
	}
}

// The native generator holds the shell's handle, listener and error result forms.
func TestSidecarRemoteHarnessesShellBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const controller = "SidecarRemoteHarnesses"
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	g.emitType(testingPreferenceType(t, g, controller))
	for _, expected := range []struct {
		receiver    string
		method      string
		declaration string
		errorResult string
	}{
		{receiver: "Sidecar", method: "RemoteHarnesses", declaration: "uint64_t urnet_sidecar_remote_harnesses(uint64_t self);"},
		{receiver: controller, method: "List", declaration: "char* urnet_sidecar_remote_harnesses_list(uint64_t self, char** out_error);", errorResult: "nil"},
		{receiver: controller, method: "AddListener", declaration: "uint64_t urnet_sidecar_remote_harnesses_add_listener(uint64_t self, urnet_sidecar_remote_harnesses_cb listener_on_change, void* listener_user_data);"},
		{receiver: controller, method: "Attach", declaration: "char* urnet_sidecar_remote_harnesses_attach(uint64_t self, const char* harness, const char* session_id, char** out_error);", errorResult: "nil"},
		{receiver: controller, method: "Manage", declaration: "bool urnet_sidecar_remote_harnesses_manage(uint64_t self, const char* harness, char** out_error);", errorResult: "C.bool(false)"},
	} {
		call := testingPreferenceExport(t, g, expected.receiver, expected.method)
		if call.unixOnly || call.cDecl != expected.declaration {
			t.Errorf("%s.%s declares %q (Unix-only=%t), want %q on every native target",
				expected.receiver, expected.method, call.cDecl, call.unixOnly, expected.declaration)
		}
		if expected.errorResult != "" && !strings.Contains(call.goCode, "setErrorOut(outError, err)\n\t\treturn "+expected.errorResult+"\n") {
			t.Errorf("%s.%s does not return %s and set out_error on failure", expected.receiver, expected.method, expected.errorResult)
		}
	}
	callback := callbackCache["SidecarRemoteHarnessesListener"]
	const declaration = "typedef void (*urnet_sidecar_remote_harnesses_cb)(void* user_data, const char* change_json);"
	if callback == nil || len(callback.methods) != 1 || callback.methods[0].name != "OnChange" || callback.methods[0].typedef != declaration {
		t.Errorf("remote harness listener does not bind %s", declaration)
	}
}

func TestSidecarHarnessWorkTransfersNativeCapture(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const work = "SidecarHarnessWork"
	g.emitType(testingPreferenceType(t, g, "SidecarHarness"))
	g.emitType(testingPreferenceType(t, g, work))
	for _, row := range []struct{ receiver, method, declaration string }{
		{"SidecarHarness", "Work", "uint64_t urnet_sidecar_harness_work(uint64_t self, const char* agent_id, const char* run_id, char** out_error);"},
		{work, "EarlierGoals", "char* urnet_sidecar_harness_work_earlier_goals(uint64_t self, const char* before, char** out_error);"},
		{work, "Items", "char* urnet_sidecar_harness_work_items(uint64_t self, const char* query_json, char** out_error);"},
		{work, "State", "char* urnet_sidecar_harness_work_state(uint64_t self, char** out_error);"},
		{work, "Subscribe", "uint64_t urnet_sidecar_harness_work_subscribe(uint64_t self, urnet_sidecar_harness_work_cb listener_on_work_state, void* listener_user_data, urnet_sidecar_harness_work_release_cb release_user_data, char** out_error);"},
	} {
		call := testingPreferenceExport(t, g, row.receiver, row.method)
		if call.unixOnly || call.cDecl != row.declaration {
			t.Errorf("%s.%s declares %q (Unix-only=%t), want %q on all native targets",
				row.receiver, row.method, call.cDecl, call.unixOnly, row.declaration)
		}
	}
	subscribe := testingPreferenceExport(t, g, work, "Subscribe")
	if !strings.Contains(subscribe.goCode, "cSubscribeSidecarHarnessWork(self, listener_on_work_state, listener_user_data, release_user_data, outError)") {
		t.Fatal("Work.Subscribe does not pass callback ownership to its native adapter")
	}
	var wrapper strings.Builder
	g.hppCallable(&wrapper, subscribe, work)
	cpp := wrapper.String()
	guard := strings.Index(cpp, "if (!handle())")
	allocation := strings.Index(cpp, "std::make_unique<SidecarHarnessWorkListener>")
	dispatch := strings.Index(cpp, "urnet_sidecar_harness_work_subscribe(handle(), callback, capture.release(), release, &err_c)")
	if guard < 0 || allocation <= guard || dispatch <= allocation || strings.Contains(cpp, ".retain(") {
		t.Errorf("Work.Subscribe does not guard the receiver and transfer the capture:\n%s", cpp)
	}
	for _, want := range []string{
		"URNETWORK_SDK_INLINE Sub SidecarHarnessWork::subscribe(SidecarHarnessWorkListener listener) const",
		"&detail::owned_sidecar_harness_work",
		"&detail::release_sidecar_harness_work",
		"detail::throwError(err_c)",
	} {
		if !strings.Contains(cpp, want) {
			t.Errorf("Work.Subscribe's C++ wrapper is missing %q", want)
		}
	}
}

func TestSidecarHarnessWorkCallbackHasOnlyItsPrivateAdapter(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "SidecarHarnessWork"))
	callback := callbackCache["SidecarHarnessWorkListener"]
	if callback == nil || len(callback.methods) != 1 || callback.methods[0].name != "OnWorkState" {
		t.Fatal("Work must bind one state callback")
	}
	var output strings.Builder
	g.hppTrampolines(&output, callback)
	trampoline := output.String()
	for _, fragment := range []string{
		"URNETWORK_SDK_INLINE void owned_sidecar_harness_work(void* user_data, const char* state_json) noexcept",
		"std::string(state_json ? state_json : \"\")",
		"catch (...)",
		"delete static_cast<SidecarHarnessWorkListener*>(user_data)",
	} {
		if !strings.Contains(trampoline, fragment) {
			t.Errorf("Work's C++ trampoline is missing %q", fragment)
		}
	}
	for _, fragment := range []string{"e.what()", "stderr", "retained_sidecar_harness_work(", "oneshot_sidecar_harness_work("} {
		if strings.Contains(trampoline, fragment) {
			t.Errorf("Work's C++ trampoline contains the generic path %q", fragment)
		}
	}

	directory := t.TempDir()
	t.Chdir(directory)
	if err := g.write(); err != nil {
		t.Fatal(err)
	}
	readOutput := func(path string) string {
		t.Helper()
		contents, err := os.ReadFile(filepath.Join(directory, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}
	for _, path := range []string{"callbacks.h", "include/urnetwork_sdk.h"} {
		header := readOutput(path)
		for _, signature := range []string{
			"typedef void (*urnet_sidecar_harness_work_cb)(void* user_data, const char* state_json);",
			"typedef void (*urnet_sidecar_harness_work_release_cb)(void* user_data);",
		} {
			if strings.Count(header, signature) != 1 {
				t.Errorf("%s must declare %q once", path, signature)
			}
		}
	}
	if strings.Contains(readOutput("callbacks.c"), "urnet_invoke_sidecar_harness_work(") ||
		strings.Contains(readOutput("exports_gen.go"), "cAdapterSidecarHarnessWorkListener") {
		t.Error("Work must use its dedicated native callback adapter")
	}
}

// §18.5's data types cross as json, its lists as json arrays, and the constructors and the device revocation calls
// are exported: NewSidecarLocal and NewSidecarRemote with their settings decoded over DefaultSidecarSettings.
func TestSidecarDataCrossesAsJson(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{
		"SidecarSettings", "SidecarResult", "SidecarSecret", "SidecarEvent", "SidecarDevice", "SidecarDeviceList",
		"SidecarRevokePlan", "SidecarRevokeItem", "SidecarRevokeItemList", "SidecarApprovalItem", "SidecarApprovalList",
		"SidecarCleanupList", "SidecarAccessRequest",
		// SidecarMail's send capability (SDK-M9-01)
		"SidecarSendCheck", "SidecarSendResult", "SidecarSendDomain", "SidecarSendDomainList",
		// SidecarMail's place on Community (D-SDK-41; STORAGE-814.md T63)
		"SidecarMailPlace",
		// SidecarSearch's (SDK-M10-01), and its indexer list (SDK-M10-03)
		"SidecarSearchQuery", "SidecarSearchHit", "SidecarSearchHitList", "SidecarSearchProgress", "SidecarSearchStatus", "SidecarIndexer",
		"SidecarIndexerList", "SidecarSearchExclusion", "SidecarSearchExclusionList",
		// SidecarEvs's format 2 answers (SDK-M10-05): a version's row, the dry run and its lineages, and the drops
		"SidecarBytes", "SidecarHistory", "SidecarHistoryVersion", "SidecarHistoryVersionList",
		"SidecarDropPreview", "SidecarDropLineage", "SidecarDropLineageList", "SidecarDrop", "SidecarDropList", "SidecarDrops",
		// a file's erasure and the devices that may still hold a copy (sidecar §11.12)
		"SidecarFileErasePreview", "SidecarFileErased", "SidecarErasureHolder", "SidecarErasureHolderList",
		// the authorization features' prompt (CACL-M11-02, CACL-M11-03)
		"SidecarAuthFeature", "SidecarAuthFeatures",
		// Storage()'s (§18.5; owner decision 816)
		"SidecarStorageStatus", "SidecarMigration", "SidecarMigrationList", "SidecarMigrationRepo", "SidecarMigrationRepoList",
		"SidecarMigrationClash", "SidecarMigrationClashList", "SidecarMigrationReviewItem", "SidecarMigrationReviewItemList", "SidecarPairing", "SidecarPairingList",
	} {
		if info := g.classify(types.NewPointer(testingPreferenceType(t, g, name).Type())); info.kind != kindJson {
			t.Errorf("%s crosses as kind %d", name, info.kind)
		}
	}
	for name, list := range map[string]any{
		"SidecarDeviceList":          sdk.NewSidecarDeviceList(),
		"SidecarRevokeItemList":      sdk.NewSidecarRevokeItemList(),
		"SidecarApprovalList":        sdk.NewSidecarApprovalList(),
		"SidecarSendDomainList":      sdk.NewSidecarSendDomainList(),
		"SidecarSearchHitList":       sdk.NewSidecarSearchHitList(),
		"SidecarSearchExclusionList": sdk.NewSidecarSearchExclusionList(),
		"SidecarIndexerList":         sdk.NewSidecarIndexerList(),
		// SDK-M10-05's
		"SidecarDropLineageList":    sdk.NewSidecarDropLineageList(),
		"SidecarDropList":           sdk.NewSidecarDropList(),
		"SidecarHistoryVersionList": sdk.NewSidecarHistoryVersionList(),
		"SidecarErasureHolderList":  sdk.NewSidecarErasureHolderList(),
		// a list whose name lacks the List suffix
		"SidecarAuthFeatures": sdk.NewSidecarAuthFeatures(),
		// Storage()'s
		"SidecarMigrationList":           sdk.NewSidecarMigrationList(),
		"SidecarMigrationRepoList":       sdk.NewSidecarMigrationRepoList(),
		"SidecarMigrationClashList":      sdk.NewSidecarMigrationClashList(),
		"SidecarMigrationReviewItemList": sdk.NewSidecarMigrationReviewItemList(),
		"SidecarPairingList":             sdk.NewSidecarPairingList(),
	} {
		encoded, err := json.Marshal(list)
		if err != nil || !strings.HasPrefix(string(encoded), "[") {
			t.Errorf("%s is no json array: %s %v", name, encoded, err)
		}
	}
	// a list constructor is skipped, by the pattern or, where the name lacks the List suffix, by name
	g.emitFunc(g.scope.Lookup("NewSidecarAuthFeatures").(*types.Func))
	for _, export := range g.exports {
		if export.sig.goName == "NewSidecarAuthFeatures" {
			t.Error("NewSidecarAuthFeatures, a list constructor, is exported")
		}
	}
	if jsonParamDefaults["SidecarSettings"] != "DefaultSidecarSettings" {
		t.Error("SidecarSettings does not decode over its defaults")
	}
	for _, name := range []string{"NewSidecarLocal", "NewSidecarRemote", "DefaultSidecarSettings"} {
		g.emitFunc(g.scope.Lookup(name).(*types.Func))
	}
	for _, export := range g.exports {
		if export.sig.goName == "NewSidecarLocal" || export.sig.goName == "NewSidecarRemote" {
			if !strings.Contains(export.goCode, "settings_ := sdk.DefaultSidecarSettings()") {
				t.Errorf("%s does not decode its settings over their defaults", export.sig.goName)
			}
		}
	}
	g.emitType(testingPreferenceType(t, g, "SidecarApprovals"))
	for _, method := range []string{"GetPending", "Decide", "GetDevices", "PreviewRevokeDevice", "RevokeDevice", "AddPendingListener"} {
		_ = testingPreferenceExport(t, g, "SidecarApprovals", method)
	}
}

// The app's interfaces and every listener and callback cross as function pointers, the key store's statuses and its
// secret among them (D-SDK-15).
func TestSidecarInterfacesCrossAsFunctionPointers(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{
		"SidecarKeyStore", "SidecarPresenceSigner", "SidecarPresenceRegistration", "SidecarEventListener", "SidecarApprovalListener",
		"SidecarResultCallback", "SidecarRevokePlanCallback", "SidecarForwardKeyStore", "SidecarDirectoryListener",
		"SidecarSendCheckCallback", "SidecarSendResultCallback", "SidecarMailApprovalListener", "SidecarSearchListener",
		// SidecarEvs's reads and drops (SDK-M10-05)
		"SidecarBytesCallback", "SidecarHistoryCallback", "SidecarDropPreviewCallback", "SidecarDropsCallback",
		// DESIGN-COMPUTE §15.3's listeners: a Harness's events, a terminal session's and the support conversation's
		"SidecarHarnessListener", "SidecarHarnessWorkListener", "SidecarSshListener", "SidecarSupportListener",
		"SidecarConnectedAppsListener", "SidecarRemoteHarnessesListener", "SidecarProgramsListener", "SidecarThreadsListener",
		"SidecarPlansListener",
		// the calendar settings' link changes (AN-7)
		"SidecarCalendarListener",
		// the cloud setup wizard's create listener and its reads' answers (§18.5's CloudSetup(), D-SDK-38)
		"SidecarCloudListener", "SidecarCloudPlanCallback", "SidecarCloudResourceCallback", "SidecarCloudResourceListCallback",
	} {
		object := testingPreferenceType(t, g, name)
		if info := g.classify(object.Type()); info.kind != kindCallback {
			t.Errorf("%s crosses as kind %d", name, info.kind)
			continue
		}
		if _, err := g.callback(object.Type().(*types.Named)); err != nil {
			t.Errorf("%s has no function pointers: %v", name, err)
		}
	}
}

// The app's compute hosts do not cross: each setter is skipped by name with its reason, never as unmappable, and each
// host's interface is skipped too, so no export takes one and the report does not say it crosses.
func TestSidecarAppHostsAreSkippedByName(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	g.emitType(testingPreferenceType(t, g, "SidecarFiles"))
	for _, qualified := range sidecarAppHostMethods {
		reason := skipMethods[qualified]
		if !strings.Contains(reason, "DESIGN-COMPUTE §") {
			t.Errorf("%s is not skipped by name with the design's reason: %q", qualified, reason)
		}
		found := false
		for _, skipped := range g.skipped {
			if skipped.symbol == qualified {
				found = true
				if skipped.reason != "skipped: "+reason {
					t.Errorf("%s is skipped as %q", qualified, skipped.reason)
				}
			}
		}
		if !found {
			t.Errorf("%s is not in the generator's skips", qualified)
		}
		receiver, method, _ := strings.Cut(qualified, ".")
		for _, export := range g.exports {
			if export.sig.recvName == receiver && export.sig.goName == method {
				t.Errorf("%s is exported", qualified)
			}
		}
	}
	for _, name := range sidecarAppHostTypes {
		if skipTypes[name] == "" {
			t.Errorf("%s is not skipped by name", name)
		}
		if info := g.classify(testingPreferenceType(t, g, name).Type()); info.kind != kindBad {
			t.Errorf("%s crosses as kind %d", name, info.kind)
		}
	}
}

// The storage hosts' seams do not cross: each setter, Storage()'s and the Sidecar's own, is skipped by name with §18.7's reason, never as unmappable, and
// each seam's interface is skipped too, so no export takes one.
func TestSidecarStorageHostsAreSkippedByName(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{"Sidecar", "SidecarStorage"} {
		g.emitType(testingPreferenceType(t, g, name))
	}
	for _, qualified := range sidecarStorageHostMethods {
		reason := skipMethods[qualified]
		if !strings.Contains(reason, "sidecar §18.7") {
			t.Errorf("%s is not skipped by name with the design's reason: %q", qualified, reason)
		}
		found := false
		for _, skipped := range g.skipped {
			if skipped.symbol == qualified {
				found = true
				if skipped.reason != "skipped: "+reason {
					t.Errorf("%s is skipped as %q", qualified, skipped.reason)
				}
			}
		}
		if !found {
			t.Errorf("%s is not in the generator's skips", qualified)
		}
		receiver, method, _ := strings.Cut(qualified, ".")
		for _, export := range g.exports {
			if export.sig.recvName == receiver && export.sig.goName == method {
				t.Errorf("%s is exported", qualified)
			}
		}
	}
	for _, name := range sidecarStorageHostTypes {
		if skipTypes[name] == "" {
			t.Errorf("%s is not skipped by name", name)
		}
		if info := g.classify(testingPreferenceType(t, g, name).Type()); info.kind != kindBad {
			t.Errorf("%s crosses as kind %d", name, info.kind)
		}
	}
}

// No Sidecar type crosses as json with no json shape: a struct whose fields are all unexported is behavioral, so it is a
// handle or skipped by name. Every such wrapper DESIGN-COMPUTE §15.3 added crossed as "{}" until it was a handle, its
// accessors answering json that held nothing, and a later one fails here first.
func TestNoSidecarTypeCrossesAsAnEmptyJsonShape(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range g.scope.Names() {
		object, ok := g.scope.Lookup(name).(*types.TypeName)
		if !ok || !object.Exported() || !strings.HasPrefix(name, "Sidecar") {
			continue
		}
		structure, ok := object.Type().Underlying().(*types.Struct)
		if !ok || structure.NumFields() == 0 {
			continue
		}
		shaped := false
		for i := 0; i < structure.NumFields(); i += 1 {
			if structure.Field(i).Exported() || structure.Field(i).Embedded() {
				shaped = true
			}
		}
		if shaped {
			continue
		}
		if _, skipped := g.typeSkipReason(name); !behavioralTypes[name] && !skipped {
			t.Errorf("%s has no json shape and is not a handle", name)
		}
	}
	output := t.TempDir()
	t.Chdir(output)
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	for _, skipped := range g.skipped {
		if strings.HasPrefix(skipped.symbol, "Sidecar") && strings.Contains(skipped.reason, "empty json shape") {
			t.Errorf("%s: %s", skipped.symbol, skipped.reason)
		}
	}
}

// Nothing of sdk.Sidecar waits for this task any more: no symbol in the coverage report is skipped as pending, and
// every exported handle method or constructor is in it, exported or skipped by name.
func TestNoSidecarSymbolIsPending(t *testing.T) {
	exported, accounted := testingCoverageReport(t)
	report := testingGeneratedFile(t, "..", "coverage_report.txt")
	if strings.Contains(report, "SDK-M8-06") {
		t.Error("the coverage report still names a symbol pending SDK-M8-06")
	}
	for _, identifier := range []string{
		"NewSidecarLocal", "NewSidecarRemote", "Sidecar.GetApprovals", "Sidecar.ConfirmForwardingSetup", "Sidecar.SetForwardingDevice",
		"SidecarApprovals.RevokeDevice", "SidecarApprovals.PreviewRevokeDevice", "SidecarApprovals.Decide",
		"SidecarApprovals.CreateRecoveryCode",
		"SidecarMail.CheckSend", "SidecarMail.GetSendResult",
		"SidecarMail.SendOnApproval", "SidecarMail.CreateAddressOnApproval", "SidecarMail.UnsubscribeOnApproval", "SidecarMail.WithdrawApproval",
		"Sidecar.GetSearch", "SidecarSearch.Search", "SidecarSearch.GetStatus", "SidecarSearch.DropCache", "SidecarSearch.SetPolicy",
		"SidecarSearch.SetConditions", "SidecarSearch.SetForeground", "SidecarSearch.RunBackgroundSync", "SidecarSearchHandle.More",
		"SidecarSearchHandle.Cancel",
		// remote search's requester seams and the directory's repo id (SDK-M10-03, QD-1087)
		"SidecarSearch.GetIndexers", "SidecarSearch.SetRemote", "SidecarSearch.AcknowledgeIndexer", "SidecarDirectory.GetRepoId",
		// format 2's reads and the drop calls (SDK-M10-05)
		"SidecarEvs.ReadVersion", "SidecarEvs.Write", "SidecarEvs.History", "SidecarEvs.DropHistoryPreview", "SidecarEvs.DropHistory",
		"SidecarEvs.CancelDrop", "SidecarEvs.Drops",
		// a listen's grant lifetime and its end (owner decision 687, QD-1419), and the clock check that ends its
		// streams whose grant lapsed while the device slept (owner decision 803, QD-1427)
		"SidecarSockets.ListenExpires", "SidecarSocketListener.GetGrantExpiresMillis", "Sidecar.CheckClock",
		// a paired device's service (DESIGN §9.9's Pairing, CO-48)
		"SidecarSockets.DialPaired",
		// the authorization features' prompt (CACL-M11-03) and a desktop app's discovery (owner decision 778)
		"Sidecar.GetAuthFeatures", "Sidecar.TurnOnAuthFeature", "Sidecar.GetDiscovery", "SidecarDiscovery.List",
		"SidecarDiscovery.Share", "SidecarDiscovery.Set",
		// DESIGN-COMPUTE §15.3's surface (CSURF-M11-01): its disclosures, its wrappers and their methods so far
		"Sidecar.Disclosures", "Sidecar.AckDisclosure", "Sidecar.AckNetworkDisclosure", "Sidecar.NewHarness",
		"Sidecar.Compute", "Sidecar.Models", "Sidecar.Enclaves", "Sidecar.OpenSsh", "Sidecar.Agents", "Sidecar.Calendar",
		"Sidecar.Connections", "Sidecar.Listeners", "Sidecar.AutoApprovals", "Sidecar.Support",
		"SidecarCompute.Balance", "SidecarCompute.Tiers", "SidecarCompute.Charges", "SidecarCompute.Checkout",
		"SidecarCompute.StorePurchase", "SidecarCompute.Redeem", "SidecarCompute.Subscribe", "SidecarCompute.RaiseBudget",
		"SidecarCompute.Spend", "SidecarCompute.BuyCredits", "SidecarCompute.Paygo", "SidecarCompute.Reserve",
		"SidecarCompute.Request", "SidecarCompute.Upsell", "SidecarCompute.NotNow", "SidecarCompute.StorageEstimate",
		"SidecarCompute.Suggestions", "SidecarCompute.ChargeMismatches",
		"Sidecar.Plans", "Sidecar.ModelEgresses", "SidecarPlans.Connect", "SidecarPlans.CancelSignIn", "SidecarPlans.AddListener",
		// a plan belongs to the device it was signed in on (DESIGN-UI A6), so there is no machine to set up from another one
		"SidecarPlans.List", "SidecarPlans.ConnectAnother", "SidecarPlans.Disconnect", "SidecarPlans.TryAgain",
		"SidecarPlans.SetBackground", "SidecarPlans.SetGateway", "SidecarPlans.SetLimitWait",
		"SidecarHarness.Work",
		"SidecarSupport.Conversation", "SidecarSupport.Send", "SidecarSupport.Delete", "SidecarSupport.Logs",
		"SidecarSupport.Settings", "SidecarSupport.SetSettings", "SidecarSupport.AddListener",
	} {
		if _, ok := exported[identifier]; !ok {
			t.Errorf("%s is not exported", identifier)
		}
	}
	// the committed report holds every handle method the sdk declares, exported or skipped by name
	g := testingPreferenceGenerator(t)
	for _, name := range sidecarHandleTypes {
		methods := types.NewMethodSet(types.NewPointer(testingPreferenceType(t, g, name).Type()))
		for i := 0; i < methods.Len(); i += 1 {
			method := methods.At(i).Obj()
			qualified := name + "." + method.Name()
			if !method.Exported() || skipMethods[qualified] != "" {
				continue
			}
			if _, ok := exported[qualified]; !ok {
				t.Errorf("%s is not exported", qualified)
			}
		}
	}
	for _, identifier := range slices.Concat(sidecarGoOnlyMethods, sidecarAppHostMethods, sidecarAppHostTypes,
		sidecarStorageHostMethods, sidecarStorageHostTypes, []string{"NewSidecarAuthFeatures"}) {
		if !accounted[identifier] {
			t.Errorf("%s is not in the report", identifier)
		}
		if _, ok := exported[identifier]; ok {
			t.Errorf("%s is exported", identifier)
		}
	}
	for _, name := range slices.Concat(sidecarAppHostTypes, sidecarStorageHostTypes) {
		if !strings.Contains(report, "\n"+name+": skipped: ") {
			t.Errorf("the report does not skip %s by name", name)
		}
	}
}

// A local recovery callback can hand the consumer a secret. Unlike the
// shared result callbacks, its generated trampoline must not echo exceptions.
func TestRecoveryCodeCppCallbackDoesNotLogExceptionContents(t *testing.T) {
	hpp := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.hpp")
	_, trampoline, found := strings.Cut(hpp, "URNETWORK_SDK_INLINE void private_oneshot_sidecar_result(")
	trampoline, _, closed := strings.Cut(trampoline, "\n}\n")
	if !found || !closed || !strings.Contains(trampoline, "delete f;") ||
		!strings.Contains(trampoline, "urnet callback failed") || strings.Contains(trampoline, "e.what()") {
		t.Fatal("the private one-shot trampoline must release the callback without echoing the exception")
	}
	_, method, found := strings.Cut(hpp, "URNETWORK_SDK_INLINE void SidecarApprovals::createRecoveryCode(")
	method, _, closed = strings.Cut(method, "\n}\n")
	if !found || !closed || !strings.Contains(method, "&detail::private_oneshot_sidecar_result") ||
		!strings.Contains(method, "nullptr") {
		t.Fatal("the recovery method must use the private trampoline only for a non-null callback")
	}
}

// The approval notice can be omitted on a legacy device. A waiting listener therefore needs
// the same lifetime as the single terminal answer, even if the caller drops the mail handle.
func TestSidecarMailApprovalBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "SidecarMail"))
	for _, name := range []string{"SendOnApproval", "CreateAddressOnApproval", "UnsubscribeOnApproval"} {
		method := testingPreferenceExport(t, g, "SidecarMail", name)
		var output strings.Builder
		g.hppCallable(&output, method, "SidecarMail")
		wrapper := output.String()
		guard := strings.Index(wrapper, "if (!handle() || !callback)")
		listener := strings.Index(wrapper, "std::make_shared<SidecarMailApprovalListener>")
		terminal := strings.Index(wrapper, "[listener_fn, result = std::move(callback)]")
		dispatch := strings.Index(wrapper, method.cName+"(handle()")
		if guard < 0 || listener <= guard || terminal <= listener || dispatch <= terminal ||
			strings.Contains(wrapper, "retain(listener_fn)") || !strings.Contains(wrapper, "&detail::private_oneshot_sidecar_result") {
			t.Fatalf("unsafe listener lifetime or private callback in %s", wrapper)
		}
	}
	_ = testingPreferenceExport(t, g, "SidecarMail", "WithdrawApproval")
}

// Device ownership and all editor actions must survive regeneration.
// Only the native picker overload is a platform-specific host entry, and what
// is drawn from bytes crosses by hand, since the generator maps no []byte result.
func TestFileEditorViewCrossesWithEveryMethod(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	_ = testingPreferenceExport(t, g, "Sidecar", "OpenFileEditorViewController")
	for _, name := range []string{"DeviceLocal", "DeviceRemote", "FileEditorViewController"} {
		object := testingPreferenceType(t, g, name)
		g.emitType(object)
		if name != "FileEditorViewController" {
			for _, method := range []string{"OpenFileEditorViewController", "CloseFileEditorViewController"} {
				_ = testingPreferenceExport(t, g, name, method)
			}
			continue
		}
		if info := g.classify(types.NewPointer(object.Type())); info.kind != kindHandle {
			t.Fatal("editor crossed without its native handle")
		}
		bytesByHand := map[string]string{
			"GetFile":    "urnet_file_editor_view_controller_get_file",
			"GetPicture": "urnet_file_editor_view_controller_get_picture",
		}
		symbols := testingManualExportSymbols(t, filepath.Dir(testingGenDir(t)))
		header := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.h")
		wrappers := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.hpp")
		methods := types.NewMethodSet(types.NewPointer(object.Type()))
		for i := 0; i < methods.Len(); i++ {
			method := methods.At(i).Obj()
			if !method.Exported() {
				continue
			}
			symbol, byHand := bytesByHand[method.Name()]
			if !byHand {
				_ = testingPreferenceExport(t, g, name, method.Name())
				continue
			}
			delete(bytesByHand, method.Name())
			if reason := skipMethods[name+"."+method.Name()]; reason != "manual export "+symbol {
				t.Errorf("%s.%s is skipped as %q, not for its export by hand", name, method.Name(), reason)
			}
			if !slices.Contains(symbols, symbol) {
				t.Errorf("no file exports %s", symbol)
			}
			if !strings.Contains(header, "\nbool "+symbol+"(uint64_t self, ") {
				t.Errorf("the C header does not declare %s", symbol)
			}
			wrapper := "URNETWORK_SDK_INLINE std::vector<uint8_t> " + name + "::g" + method.Name()[1:] + "("
			_, body, _ := strings.Cut(wrappers, wrapper)
			body, _, _ = strings.Cut(body, "\n}\n")
			if !strings.Contains(body, "return "+symbol+"(h, ") {
				t.Errorf("the C++ header's %s.%s does not call %s", name, method.Name(), symbol)
			}
		}
		for method := range bytesByHand {
			t.Errorf("the editor has no %s", method)
		}
	}
}

// The attached-session getter must not replace the older session storage reader.
func TestSidecarHarnessRunsDistinctAbi(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{"Sidecar", "SidecarHarness", "SidecarHarnessRuns"} {
		g.emitType(testingPreferenceType(t, g, name))
	}
	for _, test := range []struct {
		receiver    string
		method      string
		declaration string
	}{
		{receiver: "SidecarHarness", method: "Runs", declaration: "char* urnet_sidecar_harness_runs(uint64_t self, const char* filter_json, char** out_error);"},
		{receiver: "Sidecar", method: "HarnessRuns", declaration: "uint64_t urnet_sidecar_get_harness_runs(uint64_t self);"},
		{receiver: "SidecarHarnessRuns", method: "List", declaration: "char* urnet_sidecar_harness_runs_list(uint64_t self, char** out_error);"},
	} {
		if actual := testingPreferenceExport(t, g, test.receiver, test.method); actual.unixOnly || actual.cDecl != test.declaration {
			t.Errorf("got %q, want %q on every native leg", actual.cDecl, test.declaration)
		}
	}
}
