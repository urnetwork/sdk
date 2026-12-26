//go:build sidecar_alone

package alone

// starts_test.go -- that a journey proves something about the released apps: each start in app/starts.go is the app's own,
// read from the app's code beside this repo, and nothing here gives an app what it doesn't install itself.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The folder that holds the apps' repos, "" for the one that holds this repo.
const sourcesEnv = "URNETWORK_ALONE_SOURCES"

// What one app's code says between two of its lines, and what is known of it here.
type appStart struct {
	name string
	path string
	from string
	to   string
	// finds the name and value of each setting, and the name of each later call
	setting *regexp.Regexp
	call    *regexp.Regexp
	// each setting with its value, as app/starts.go has it too
	settings map[string]string
	// each later call: "" where app/starts.go makes it too, else the part of the platform that it gives
	calls map[string]string
}

var appStarts = []*appStart{
	{
		name: "android", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarHost.kt",
		from: "private fun openHost(): SidecarAppHost", to: "AndroidSidecarKeyStore(",
		setting: regexp.MustCompile(`(?m)^\s+(\w+) = (.*)$`),
		settings: map[string]string{
			"stateRoot": "File(context.noBackupFilesDir, SIDECAR_STATE_DIRECTORY_NAME).absolutePath",
			"hostClass": "Sdk.SidecarHostClassAndroid",
		},
	},
	{
		name: "android's calls", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarHost.kt",
		from: "host = openHost().also {", to: "\n        }\n",
		call: regexp.MustCompile(`\b(?:it\.|it::)(set\w+)`),
		calls: map[string]string{
			"setLocale": "", "setConnectHost": "the browser", "setCloudKeyHost": "the system's cloud key", "setGoAppEngineHost": "the web view",
			"setLocalInferenceHost": "the engine for local models",
		},
	},
	{
		name: "ios and mac", path: "apple/app/network/Shared/Sidecar/Core/SidecarAppConnection.swift",
		from: "private func open() -> SdkSidecarAppHost? {", to: "pathMonitor.start(queue: queue)",
		setting: regexp.MustCompile(`(?m)^\s+settings\.(\w+) = (.*)$`),
		call:    regexp.MustCompile(`\bhost\.(set\w+)\(`),
		settings: map[string]string{
			"stateRoot": "root.path", "hostClass": "SdkSidecarHostClassIos|SdkSidecarHostClassDesktop", "keepRunning": "true",
		},
		calls: map[string]string{
			"setLocale": "", "setPersonUnlock": "", "setConnect": "the browser", "setCloudKey": "the system's cloud key",
			"setGoAppsHidden": "a build without Go apps", "setGoAppEngine": "the web view", "setLocalInference": "the engine for local models",
			"setOffline": "the network's path", "setMetered": "the network's path",
		},
	},
	{
		name: "windows", path: "windows/app/src/App/SdkHost.cpp",
		from: "SdkHost::OpenSidecarDaemon(std::uint64_t epoch) {", to: "return {std::move(daemon), std::move(api)};",
		setting:  regexp.MustCompile(`(?m)^\s+settings\.(\w+) = (.*);$`),
		settings: map[string]string{"in_app": "true"},
	},
	{
		name: "linux", path: "linux/app/src/SdkHost.cpp",
		from: "urnet::SidecarDaemon OpenDaemon(", to: "return api.openSidecarDaemon(local, {}, settings);",
		setting: regexp.MustCompile(`(?m)^\s+settings\.(\w+) = (.*);$`),
		// the folder of a packaged app's helpers, none in a build tree
		settings: map[string]string{"in_app": "true", "helper_directory": "helpers"},
	},
}

func TestEveryStartIsTheAppsOwn(t *testing.T) {
	sources := os.Getenv(sourcesEnv)
	if sources == "" {
		sources = "../../.."
	}
	for _, app := range appStarts {
		t.Run(app.name, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join(sources, app.path))
			if err != nil {
				t.Fatal(err)
			}
			_, start, found := strings.Cut(string(content), app.from)
			if !found {
				t.Fatalf("%s has no %q: read its start again, and app/starts.go with it", app.path, app.from)
			}
			start, _, found = strings.Cut(start, app.to)
			if !found {
				t.Fatalf("%s has no %q after its start", app.path, app.to)
			}
			settings, calls := map[string]string{}, map[string]string{}
			if app.setting != nil {
				for _, match := range app.setting.FindAllStringSubmatch(start, -1) {
					value := strings.TrimSpace(match[2])
					if earlier, ok := settings[match[1]]; ok {
						value = earlier + "|" + value
					}
					settings[match[1]] = value
				}
			}
			if !maps.Equal(settings, app.settings) {
				t.Errorf("the app starts with %v, the journeys with %v", settings, app.settings)
			}
			if app.call != nil {
				for _, match := range app.call.FindAllStringSubmatch(start, -1) {
					calls[match[1]] = app.calls[match[1]]
				}
			}
			for name := range calls {
				if _, known := app.calls[name]; !known {
					t.Errorf("the app calls %s at its start, and app/starts.go doesn't", name)
				}
			}
			for name := range app.calls {
				if _, made := calls[name]; !made {
					t.Errorf("app/starts.go counts on %s, which the app doesn't call", name)
				}
			}
		})
	}
}

// Every name of the sdk's that app/ uses. One more is a decision: does the app itself use it so?
var sdkNames = []string{
	// the space, the sign-up and the device
	"Api", "AuthLoginArgs", "AuthLoginResult", "AuthLoginWithPasswordArgs", "AuthLoginWithPasswordResult", "AuthNetworkClientArgs",
	"AuthNetworkClientResult", "AuthVerifyArgs", "AuthVerifyResult", "Device", "LocalState", "NetworkCreateArgs",
	"NetworkCreateResult", "NetworkSpace", "NetworkSpaceValues", "NewDeviceLocalWithMemoryTarget", "NewDeviceRemoteWithDefaults",
	"NewNetworkSpaceKey", "NewNetworkSpaceManager", "SessionSignOutResult", "Sub",
	// the Sidecar, as the app opens it
	"CloseSidecarInApp", "DefaultSidecarAppHostSettings", "DefaultSidecarDaemonSettings", "NewSidecarAppHost", "Sidecar", "SidecarAppHost",
	"SidecarDaemon", "SidecarHostClassAndroid", "SidecarHostClassDesktop", "SidecarHostClassIos", "SidecarInAppCloseMillis", "SidecarResult",
	"SidecarResultCallback", "SidecarShellViewController",
	// what a page answers with, where it isn't a value: a file of a message
	"SidecarMailFileCallback", "SidecarMailFileCopy",
	// the platform's key store and prompt
	"NewSidecarPresenceKeyAnswer", "NewSidecarPresenceKeySigners", "SidecarKeyStoreFailed", "SidecarKeyStoreOk", "SidecarPersonUnlockAnswer",
	"SidecarPersonUnlockPrompt", "SidecarPresenceKeyAnswer", "SidecarPresenceKeyFailed", "SidecarPresenceKeyLost", "SidecarPresenceKeyOk",
	"SidecarPresenceKeyRefused", "SidecarSecret", "SidecarSecretAbsent", "SidecarSecretFailed", "SidecarSecretPresent",
	// a folder that the person picks, the network's name, and the build that a Team's page is told of
	"ChangeNetworkNameArgs", "ChangeNetworkNameResult", "ClientDistributionAndroidDirect", "ClientDistributionAppStore",
	"ClientDistributionLinux", "ClientDistributionMacDirect", "ClientDistributionWindows", "GetNetworkUserResult", "NewStringList",
	"SidecarComputeGuestNo", "SidecarTeamPlanViewController", "StringList",
}

// What a journey may import: it reaches an app through this package alone, never the sdk, the core or the server.
var journeyImports = []string{"bytes", "encoding/json", "fmt", "os", "path/filepath", "slices", "strings", "testing", "time"}

func TestJourneysInstallNothing(t *testing.T) {
	journeys, err := filepath.Glob("journey_*_test.go")
	if err != nil || len(journeys) == 0 {
		t.Fatalf("no journey is here: %v", err)
	}
	for _, path := range journeys {
		for _, name := range importsOf(t, parseFile(t, path)) {
			if !slices.Contains(journeyImports, name) {
				t.Errorf("%s imports %s", path, name)
			}
		}
	}
	programs, err := filepath.Glob("app/*.go")
	if err != nil || len(programs) == 0 {
		t.Fatalf("no app is here: %v", err)
	}
	for _, path := range programs {
		file := parseFile(t, path)
		for _, name := range importsOf(t, file) {
			allowed := []string{"github.com/urnetwork/sdk", "github.com/urnetwork/connect"}
			switch filepath.Base(path) {
			case "in_app.go":
				allowed = []string{"github.com/urnetwork/sidecar/cli"}
			case "passed_days.go":
				// the machine's clock, for the server and every app alike
				allowed = []string{"github.com/urnetwork/sidecar/sidecartest/passeddays"}
			}
			if strings.Contains(name, ".") && !slices.Contains(allowed, name) {
				t.Errorf("%s imports %s", path, name)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok {
				if of, ok := selector.X.(*ast.Ident); ok && of.Name == "sdk" && !slices.Contains(sdkNames, selector.Sel.Name) {
					t.Errorf("%s uses sdk.%s", path, selector.Sel.Name)
				}
			}
			return true
		})
	}
}

func parseFile(t *testing.T, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func importsOf(t *testing.T, file *ast.File) []string {
	t.Helper()
	names := []string{}
	for _, spec := range file.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}
