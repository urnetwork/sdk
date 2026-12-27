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
			"setLocale": "", "setConnectHost": "", "setCloudKeyHost": "the system's cloud key", "setGoAppEngineHost": "the web view",
			"setLocalInferenceHost": "the engine for local models", "setGivenFolderHost": "", "setPhoneTimeZone": "",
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
			"setLocale": "", "setPersonUnlock": "", "setConnect": "", "setCloudKey": "the system's cloud key",
			"setGoAppsHidden": "a build without Go apps", "setGoAppEngine": "the web view", "setLocalInference": "the engine for local models",
			"setOffline": "the network's path", "setMetered": "the network's path",
		},
	},
	{
		name: "android's wake", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarHost.kt",
		from: "internal val wakeCore = object : SidecarWakeCore {", to: "\n    }\n",
		call:  regexp.MustCompile(`\b(?:opener\.|host\?\.)(\w+)\(`),
		calls: map[string]string{"setNotificationsAllowed": "", "setPhoneTimeZone": "", "wake": "", "mayShowNotice": "", "noticeShown": ""},
	},
	{
		name: "android behind another app", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarHost.kt",
		from: "internal val workWindow = SidecarWorkWindow(", to: "\n    )\n",
		call:  regexp.MustCompile(`\b(\w+Work)\(`),
		calls: map[string]string{"beginWork": "", "endWork": "a system that gives no time"},
	},
	{
		name: "ios' folders", path: "apple/app/network/Shared/Sidecar/Core/SidecarAppConnection.swift",
		from: "use = SidecarUse { host.used() }", to: "wakes = SidecarWakes(",
		call:  regexp.MustCompile(`\bhost\.(set\w+)\(`),
		calls: map[string]string{"setGivenFolder": ""},
	},
	{
		name: "ios behind another app", path: "apple/app/network/Shared/Sidecar/Core/SidecarWorkTime.swift",
		from: "func left() {", to: "\n    }\n",
		call:  regexp.MustCompile(`\bhost\.(\w+)\(`),
		calls: map[string]string{"setPower": "", "getSnapshot": "", "beginWork": "", "endWork": "a system that gives no time"},
	},
	{
		name: "ios' wake", path: "apple/app/network/Shared/Sidecar/Core/SidecarWakes.swift",
		from: "final class SidecarAppHostWakes: SidecarWakeCore {", to: "\n}\n",
		call:  regexp.MustCompile(`\bhost\.(\w+)\(`),
		calls: map[string]string{"setNotificationsAllowed": "", "setTimeZone": "", "wake": "", "mayShowNotice": "", "noticeShown": ""},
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
	{
		name: "windows' sign-in pages", path: "windows/app/src/App/Sidecar/Host/SidecarHost.cpp",
		from: "urnet::Sidecar sidecar = daemon_->getSidecar();", to: "generation_ = view.generation;",
		call:  regexp.MustCompile(`\bsidecar\.(set\w+)\(`),
		calls: map[string]string{"setPageOpener": ""},
	},
	{
		name: "linux's sign-in pages", path: "linux/app/src/sidecar/Host.cpp",
		from: "void OpenSignInPagesOf(const urnet::Sidecar& sidecar) {", to: "\n}\n",
		call:  regexp.MustCompile(`\b(urnet_sidecar_set_\w+)\(`),
		calls: map[string]string{"urnet_sidecar_set_page_opener": ""},
	},
	{
		name: "android's shell", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarShell.kt",
		from: "    init {", to: "\n    }\n",
		setting:  regexp.MustCompile(`(?m)\bcontroller\.(\w+)\((.*)\)$`),
		settings: map[string]string{"setBuild": "developerSwitchAllowed, testChannel", "start": ""},
	},
	{
		name: "android's build", path: "android/app/app/build.gradle",
		from: "dimension = 'version'", to: "\n        play {\n",
		setting:  regexp.MustCompile(`(?m)"(BRINGYOUR_BUNDLE_DISTRIBUTION|URNETWORK_BETA_TEST_CHANNEL)", (.*)$`),
		settings: map[string]string{"BRINGYOUR_BUNDLE_DISTRIBUTION": `'"android_direct"'`, "URNETWORK_BETA_TEST_CHANNEL": "'false'"},
	},
	{
		name: "android in front", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SidecarAppGate.kt",
		from: "internal fun follow() {", to: "\n    }\n",
		call:  regexp.MustCompile(`\bheld\.(\w+)\(\)`),
		calls: map[string]string{"refreshAvailability": ""},
	},
	{
		name: "ios' and mac's shell", path: "apple/app/network/Shared/Sidecar/Shell/SidecarShellController.swift",
		from: "init?(api: SdkApi) {", to: "\n    }\n",
		setting: regexp.MustCompile(`(?m)\bshell\.(\w+)\((.*)\)$`),
		settings: map[string]string{
			"setBuild": "SidecarShellBuild.hasDeveloperSwitch, testChannel: BetaChannel.testChannelBuild", "setDeveloperShell": "SidecarShellBuild.isDeveloperShellOn",
		},
	},
	{
		name: "ios and mac in front", path: "apple/app/network/Shared/Sidecar/Shell/SidecarShell.swift",
		from: "func setForeground(_ foreground: Bool) {", to: "\n    }\n",
		call:  regexp.MustCompile(`\bcontroller\?\.(\w+)\(\)`),
		calls: map[string]string{"refreshAvailability": ""},
	},
	{
		name: "windows' shell", path: "windows/app/src/App/SdkHost.cpp",
		from: "SdkHost::OpenSidecarShell(std::uint64_t epoch) {", to: "\n}\n",
		setting: regexp.MustCompile(`(?m)^\s+shell\.(\w+)\((.*)\);$`),
		// the build for debugging, and the one that people have
		settings: map[string]string{
			"setBuild":          "/*developer_switch_allowed=*/true, /*test_channel=*/false|/*developer_switch_allowed=*/false, /*test_channel=*/false",
			"setDeveloperShell": "length == 1 && developer[0] == L'1'",
		},
	},
	{
		name: "windows in front", path: "windows/app/src/App/Sidecar/Core/Gate.h",
		from: "void SetForeground(bool foreground) {", to: "\n  }\n",
		call:  regexp.MustCompile(`\bshell\.(\w+)\(\)`),
		calls: map[string]string{"refreshAvailability": ""},
	},
	{
		name: "linux's shell", path: "linux/app/src/sidecar/Host.cpp",
		from: "  bool Ready() {", to: "\n  }\n",
		setting: regexp.MustCompile(`(?m)^\s+controller_\.(\w+)\((.*)\);$`),
		settings: map[string]string{
			"setBuild": "/*developer_switch_allowed=*/true, /*test_channel=*/false|false, false", "setDeveloperShell": "developer_",
			"setForeground": "shown_", "start": "",
		},
	},
	{
		name: "linux in front", path: "linux/app/src/MainWindow.cpp",
		from: "    sidecar_->SetShown(windowVisible_);\n", to: "\n    // ...records",
		call:  regexp.MustCompile(`\bsidecar_->(\w+)\(\)`),
		calls: map[string]string{"Retry": ""},
	},
	{
		name: "android's space", path: "android/app/app/src/main/java/com/bringyour/network/ui/login/NetworkServerSelector.kt",
		from: "managerLocal.updateNetworkSpace(key) { values ->", to: "\n                }\n",
		setting: regexp.MustCompile(`(?m)^\s+values\.(\w+) = (.*)$`),
		settings: map[string]string{
			"envSecret": "BuildConfig.BRINGYOUR_BUNDLE_ENV_SECRET", "bundled": "isOfficial && !hasExplicitUrls",
			"netExposeServerIps":       "BuildConfig.BRINGYOUR_BUNDLE_NET_EXPOSE_SERVER_IPS",
			"netExposeServerHostNames": "BuildConfig.BRINGYOUR_BUNDLE_NET_EXPOSE_SERVER_HOST_NAMES",
			"linkHostName":             "if (isOfficial) {", "migrationHostName": "if (isOfficial) {",
			"store": "BuildConfig.BRINGYOUR_BUNDLE_STORE", "wallet": "BuildConfig.BRINGYOUR_BUNDLE_WALLET",
			"ssoGoogle": "BuildConfig.BRINGYOUR_BUNDLE_SSO_GOOGLE", "apiUrl": "normalizedApiUrl", "platformUrl": "normalizedConnectUrl",
		},
	},
	{
		name: "ios' and mac's space", path: "apple/app/network/Shared/ViewModels/DeviceManager.swift",
		from: "let updated = networkSpaceManager.updateNetworkSpace(key", to: "guard let updated else {",
		setting: regexp.MustCompile(`(?m)^\s+values\.(\w+) = (.*)$`),
		settings: map[string]string{
			"envSecret": "NetworkConfig.envSecret", "bundled": "isOfficial && !hasExplicitUrls",
			"netExposeServerIps": "NetworkConfig.netExposeServerIps", "netExposeServerHostNames": "NetworkConfig.netExposeServerHostNames",
			"linkHostName": "isOfficial ? NetworkConfig.officialLinkHostName : hostName", "migrationHostName": `""`,
			"store": "NetworkConfig.store", "wallet": "NetworkConfig.wallet", "ssoGoogle": "NetworkConfig.ssoGoogle",
			"apiUrl": "apiUrl", "platformUrl": "connectUrl",
		},
	},
	{
		name: "windows' space", path: "windows/app/src/Common/NetworkSpaceStartup.h",
		from: "Values ServerSpaceValuesOver(", to: "return values;",
		setting: regexp.MustCompile(`(?m)^\s+values\.(\w+) = (.*);$`),
		settings: map[string]string{
			"bundled": "official && !explicitUrls", "net_expose_server_ips": "true", "net_expose_server_host_names": "true",
			"link_host_name": "official ? std::string(kOfficialLinkHostName) : hostName", "session_only_network_credential": "true",
			"store": `""`, "wallet": `"circle"`, "sso_google": "true", "env_secret": `""`, "api_url": "apiUrl", "platform_url": "connectUrl",
		},
	},
	{
		name: "linux's space", path: "linux/app/src/NetworkSpaceBootstrap.hpp",
		from: "inline Values UrNetworkSpaceValuesOver(", to: "return values;",
		setting: regexp.MustCompile(`(?m)^\s+values\.(\w+) = (.*);$`),
		settings: map[string]string{
			"bundled": "official", "net_expose_server_ips": "true", "net_expose_server_host_names": "true",
			"link_host_name": "official ? std::string(kUrLinkHostName) : hostName", "migration_host_name": "std::string()",
			"wallet": `"circle"`, "sso_google": "false", "session_only_network_credential": "true",
		},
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
	"LocalStateSealKey", "LocalStateSealKeyAbsent", "LocalStateSealKeyFailed", "LocalStateSealKeyPresent", "LocalStateSealerFailed",
	"LocalStateSealerOk", "NewNetworkSpaceManagerWithLocalStateSealer",
	"Api", "AuthLoginArgs", "AuthLoginResult", "AuthLoginWithPasswordArgs", "AuthLoginWithPasswordResult", "AuthNetworkClientArgs",
	"AuthNetworkClientResult", "AuthVerifyArgs", "AuthVerifyResult", "Device", "LocalState", "NetworkCreateArgs",
	"NetworkCreateResult", "NetworkSpace", "NetworkSpaceValues", "NewDeviceLocalWithMemoryTarget", "NewDeviceRemoteWithDefaults",
	"NewNetworkSpaceKey", "NewNetworkSpaceManager", "SessionSignOutResult", "Sub",
	// the account's sign-in after a start: linux SdkHost.cpp, windows SdkHost.cpp
	"AccountSignInKept",
	// the Sidecar, as the app opens it
	"CloseSidecarInApp", "DefaultSidecarAppHostSettings", "DefaultSidecarDaemonSettings", "NewSidecarAppHost", "Sidecar", "SidecarAppHost",
	"SidecarDaemon", "SidecarHostClassAndroid", "SidecarHostClassDesktop", "SidecarHostClassIos", "SidecarInAppCloseMillis", "SidecarResult",
	"SidecarResultCallback", "SidecarShellViewController",
	// the log's folder, the feedback form and its logs, and the account's end (rest.go names each app's file)
	"DeviceLocal", "FeedbackLogUploadOutcomeFor", "FeedbackSendArgsForForm", "FeedbackSendResult", "NetworkDeleteResult",
	"NewDeviceLocalWithDefaults", "SetLogDir", "SetLogDirForProcess", "UploadLogsResult",
	// the menu beside a desktop's clock (desktop.go)
	"NetworkMenuViewController",
	// what a page answers with, where it isn't a value: a file of a message
	"SidecarMailFileCallback", "SidecarMailFileCopy",
	// the platform's key store and prompt
	"NewSidecarPresenceKeyAnswer", "NewSidecarPresenceKeySigners", "SidecarKeyStoreFailed", "SidecarKeyStoreOk", "SidecarPersonUnlockAnswer",
	"SidecarPersonUnlockPrompt", "SidecarPresenceKeyAnswer", "SidecarPresenceKeyFailed", "SidecarPresenceKeyLost", "SidecarPresenceKeyOk",
	"SidecarPresenceKeyRefused", "SidecarSecret", "SidecarSecretAbsent", "SidecarSecretFailed", "SidecarSecretPresent",
	// the feedback form with its logs, and the account's end
	"DeviceLocal", "FeedbackLogUploadOutcomeFor", "FeedbackSendArgsForForm", "FeedbackSendResult", "NetworkDeleteResult", "SetLogDir",
	"SetLogDirForProcess", "UploadLogsResult",
	// a phone's wake (wake.go)
	"SidecarWakeResult",
	// a phone's notices, its folders for agents and its sessions behind another app (phone.go)
	"NewSidecarAppPower", "NewSidecarGivenFolderCheck", "NewSidecarGivenFolderFile", "NewSidecarGivenFolderFiles", "SidecarAppHeatNormal",
	"SidecarAppWorkNone", "SidecarGivenFolderCheck", "SidecarGivenFolderErrorExists", "SidecarGivenFolderErrorFailed", "SidecarGivenFolderErrorGone",
	"SidecarGivenFolderErrorNoFile", "SidecarGivenFolderErrorRight", "SidecarGivenFolderFile", "SidecarGivenFolderFiles", "SidecarNotificationsAllowed",
	// the page Support, whose row for this device's logs asks the app first (rest.go)
	"SidecarSupportViewController",
	// a private value that the person types for an agent (connect.go)
	"NewSidecarPrivateInputs", "SidecarHumanInputViewController",
	// a folder that the person picks, the network's name, and the build that a Team's page is told of
	"ChangeNetworkNameArgs", "ChangeNetworkNameResult", "ClientDistributionAndroidDirect", "ClientDistributionAppStore",
	"ClientDistributionPlay", "ClientDistributionLinux", "ClientDistributionMacDirect", "ClientDistributionWindows", "GetNetworkUserResult", "NewStringList",
	"SidecarComputeGuestNo", "SidecarTeamPlanViewController", "StringList",
	// the end of a Team, and the API keys (account.go names each app's file)
	"CreateApiKeyArgs", "CreateApiKeyResult", "DeleteApiKeyArgs", "DeleteApiKeyResult", "Id", "ListApiKeysResult",
	"SidecarTeamDeletedListener", "SidecarTeamLeftListener",
	// the beta's card, and what the shell is told of it
	"EarlyAccessArgs", "EarlyAccessProgramSidecar", "EarlyAccessResult", "EarlyAccessSnapshot", "EarlyAccessViewHidden",
	"NewEarlyAccessSnapshot", "SidecarShellBetaMember", "SidecarShellBetaNone", "SidecarShellBetaOffered", "SubscriptionBalanceResult",
	// UR Pro and the compute plans, as each app sells them (buy.go names each app's file)
	"BuildInlineCheckoutBridgeUrl", "BuildPaySheetUrl", "NewSubscriptionBalanceViewController", "PlanMonthly", "SidecarComputePlansViewController", "SidecarComputeViewController",
	"StripeCreateCheckoutSessionArgs", "StripeCreateCheckoutSessionResult", "StripeCreateCustomerPortalArgs", "StripeCreateCustomerPortalResult",
	"StripePaymentSheetArgs", "StripePaymentSheetResult", "StripeRedirectOnCompletionNever", "StripeUiModeEmbedded",
	"SubscriptionBalanceViewController", "SubscriptionDetailsResult", "VerifyAppleTransactionArgs", "VerifyStorePurchaseResult", "VerifyStripeCheckoutArgs",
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
