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
			"setLocalInferenceHost": "the engine for local models", "setSafetyClassifierHost": "",
			"setGivenFolderHost": "", "setPhoneTimeZone": "",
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
			"setLocale": "", "setPersonUnlock": "", "setConnect": "", "setFill": "", "setCloudKey": "the system's cloud key",
			"setGoAppsHidden": "a build without Go apps", "setGoAppEngine": "the web view", "setLocalInference": "the engine for local models",
			"setSafetyClassifier": "",
			"setOffline":          "the network's path", "setMetered": "the network's path",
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
		from: "void SdkHost::StartDesktopLocked() {", to: "desktop_ = std::move(host);",
		setting: regexp.MustCompile(`(?m)^\s+settings\.([\w>-]+) = (.*);$`),
		call:    regexp.MustCompile(`\bhost->(set\w+)\(`),
		// the folder of a packaged app's helpers, none in a build tree, and the build for debugging
		settings: map[string]string{"daemon->in_app": "true", "daemon->helper_directory": "helpers", "developer_switch_allowed": "true"},
		calls:    map[string]string{"setPageOpener": "", "setLocale": "", "setNetworkSpace": ""},
	},
	{
		name: "linux signs out", path: "linux/app/src/SdkHost.cpp",
		from: "void SdkHost::LogoutNow() {", to: "\n}\n",
		call:  regexp.MustCompile(`\b(?:desktop_->|localState_->|api_->)(\w+)\(`),
		calls: map[string]string{"logout": "", "setByJwt": "", "signedOut": ""},
	},
	{
		name: "linux is asked to sign out", path: "linux/app/src/MainWindow.cpp",
		from: "std::exchange(signOutAsked_, said.signOut) != said.signOut) {", to: "\n  }\n",
		call:  regexp.MustCompile(`\bhost_\.(\w+)\(\)`),
		calls: map[string]string{"Logout": ""},
	},

	{
		name: "windows' sign-in pages", path: "windows/app/src/App/Sidecar/Host/SidecarHost.cpp",
		from: "urnet::Sidecar sidecar = daemon_->getSidecar();", to: "generation_ = view.generation;",
		call:  regexp.MustCompile(`\bsidecar\.(set\w+)\(`),
		calls: map[string]string{"setPageOpener": ""},
	},

	{
		name: "android's shell", path: "android/app/app/src/main/java/com/bringyour/network/sidecar/SdkSidecarShell.kt",
		from: "    init {", to: "\n    }\n",
		setting:  regexp.MustCompile(`(?m)\bcontroller\.(\w+)\((.*)\)$`),
		settings: map[string]string{"setBuild": "developerSwitchAllowed", "start": ""},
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
			"setBuild": "SidecarShellBuild.hasDeveloperSwitch", "setDeveloperShell": "SidecarShellBuild.isDeveloperShellOn",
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
		name: "linux in front", path: "linux/app/src/sidecar/Host.cpp",
		from: "void Host::SetForeground(bool on) {", to: "\n}\n",
		call:  regexp.MustCompile(`\bdesktop\(\)->(\w+)\(`),
		calls: map[string]string{"setForeground": ""},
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

	// what an app sets for its process and its api before anything else: begin and openSpace in app/starts.go
	{
		name: "android's process", path: "android/app/app/src/main/java/com/bringyour/network/MainApplication.kt",
		from: "// Publish the applied limit so DeviceLocal", to: "// The mobile network's country, before the network space manager",
		setting: regexp.MustCompile(`(?m)^\s+Sdk\.(setMemoryLimit|setDnsPresetsHideAdBlocking)\((.*)\)$`),
		settings: map[string]string{
			"setMemoryLimit": "sdkMemoryMib * 1024 * 1024", "setDnsPresetsHideAdBlocking": "BuildConfig.BRINGYOUR_BUNDLE_DNS_PRESETS_HIDE_AD_BLOCKING",
		},
	},
	{
		// a phone in a mobile network says its country, one in Wi-Fi none (NetworkCountryReporter.kt); a journey's is at home
		name: "android's country", path: "android/app/app/src/main/java/com/bringyour/network/MainApplication.kt",
		from: "private val networkCountryReporter = NetworkCountryReporter(", to: "private val networkCountryHandler",
		setting:  regexp.MustCompile(`(?m)^\s+Sdk\.(setNetworkCountryCode)\((.*)\)$`),
		settings: map[string]string{"setNetworkCountryCode": "countryCode"},
	},
	{
		// three quarters of what the system gives an app are more than that on any phone since 2015
		name: "android's memory", path: "android/app/app/src/main/java/com/bringyour/network/MainApplication.kt",
		from: "internal fun processMemoryLimitMib(profile: String): Long =", to: "internal fun effectiveProcessMemoryLimitMib(",
		setting:  regexp.MustCompile(`(?m)^\s+(if) (.*)$`),
		settings: map[string]string{"if": "(profile in IOS_MEMORY_AUDIT_PROFILES) 32L else 64L"},
	},
	{
		name: "android's api", path: "android/app/app/src/main/java/com/bringyour/network/MainApplication.kt",
		from: "networkSpaceManagerProvider.setNetworkSpace(networkSpace)", to: "\n    }\n",
		setting: regexp.MustCompile(`(?m)^\s+networkSpace\.api\?\.(set\w+)\((.*)\)$`),
		settings: map[string]string{
			"setClientInfo": "Sdk.newClientInfoWithDistribution(CLIENT_INFO_DEVICE_TYPE, BuildConfig.VERSION_NAME, BuildConfig.BRINGYOUR_BUNDLE_DISTRIBUTION)",
			"setMailLocale": "java.util.TimeZone.getDefault().id, deviceLanguages()",
		},
	},
	{
		name: "android's build for its store", path: "android/app/app/build.gradle",
		from: "versionNameSuffix '-play'", to: "\n        solana_dapp {\n",
		setting: regexp.MustCompile(`(?m)"(BRINGYOUR_BUNDLE_DISTRIBUTION|BRINGYOUR_BUNDLE_STORE|BRINGYOUR_BUNDLE_SSO_GOOGLE|BRINGYOUR_BUNDLE_WALLET|BRINGYOUR_BUNDLE_DNS_PRESETS_HIDE_AD_BLOCKING)", (.*)$`),
		settings: map[string]string{
			"BRINGYOUR_BUNDLE_DISTRIBUTION": `'"play"'`, "BRINGYOUR_BUNDLE_STORE": `'"play"'`, "BRINGYOUR_BUNDLE_SSO_GOOGLE": "'true'",
			"BRINGYOUR_BUNDLE_WALLET": `'"solana"'`, "BRINGYOUR_BUNDLE_DNS_PRESETS_HIDE_AD_BLOCKING": "'false'",
		},
	},
	{
		name: "android's build from our site", path: "android/app/app/build.gradle",
		from: "dimension = 'version'", to: "\n        play {\n",
		setting: regexp.MustCompile(`(?m)"(BRINGYOUR_BUNDLE_STORE|BRINGYOUR_BUNDLE_SSO_GOOGLE|BRINGYOUR_BUNDLE_WALLET|BRINGYOUR_BUNDLE_DNS_PRESETS_HIDE_AD_BLOCKING)", (.*)$`),
		settings: map[string]string{
			"BRINGYOUR_BUNDLE_STORE": "'null'", "BRINGYOUR_BUNDLE_SSO_GOOGLE": "'true'",
			"BRINGYOUR_BUNDLE_WALLET": `'"solana"'`, "BRINGYOUR_BUNDLE_DNS_PRESETS_HIDE_AD_BLOCKING": "'false'",
		},
	},
	{
		name: "android's device", path: "android/app/app/src/main/java/com/bringyour/network/DeviceManager.kt",
		from: "Sdk.defaultDeviceLocalSettingsWithMemoryTarget(DEVICE_MEMORY_TARGET_BYTE_COUNT)", to: "return Sdk.newDeviceLocalWithForwardKeyStore(",
		setting:  regexp.MustCompile(`(?m)^\s+(\w+) = (.*)$`),
		settings: map[string]string{"enableRpc": "false", "keyMaterial": "retainedKeyMaterial", "forwardStateDir": "forwarding.stateDirectoryPath"},
	},
	{
		name: "ios' process", path: "apple/app/network/AppDelegate.swift",
		from: "class AppDelegate: UIResponder, UIApplicationDelegate {", to: "\n    }\n",
		setting:  regexp.MustCompile(`(?m)^\s+Sdk(Set\w+)\((.*)\)$`),
		settings: map[string]string{"SetMemoryLimit": "48 * 1024 * 1024", "SetCountryNamer": "LocationListCountryNamer()"},
	},
	{
		name: "mac's process", path: "apple/app/network/AppDelegate.swift",
		from: "class AppDelegate: NSObject, NSApplicationDelegate {", to: "\n    }\n",
		setting: regexp.MustCompile(`(?m)^\s+Sdk(Set\w+)\((.*)\)$`),
		settings: map[string]string{
			"SetMemoryLimit": "64 * 1024 * 1024 + SidecarAppConnection.memoryByteCount", "SetCountryNamer": "LocationListCountryNamer()",
		},
	},
	{
		name: "mac's sidecar's memory", path: "apple/app/network/Shared/Sidecar/Core/SidecarAppConnection.swift",
		from: "nonisolated static let ", to: "\n\n",
		setting:  regexp.MustCompile(`(?m)^(memoryByteCount): Int64 = (.*)$`),
		settings: map[string]string{"memoryByteCount": "128 * 1024 * 1024"},
	},
	{
		name: "ios' and mac's extenders", path: "apple/app/network/Shared/ViewModels/DeviceManager.swift",
		from: "    func run() -> Prepared {", to: "SdkStorageBackup.exclude(",
		setting:  regexp.MustCompile(`(?m)\bSdk(Set\w+)\((.*)\)$`),
		settings: map[string]string{"SetExtenderStoreReadOnly": "true"},
	},
	{
		name: "ios' and mac's api", path: "apple/app/network/Shared/Config/AppClientInfo.swift",
		from: "static func apply(to api: SdkApi?) {", to: "\n    }\n",
		setting: regexp.MustCompile(`(?m)\b(setClientInfo|applyMailLocale)\((.*)\)$`),
		settings: map[string]string{
			"setClientInfo": "SdkNewClientInfoWithDistribution(deviceType, bundleAppVersion, buildDistribution)", "applyMailLocale": "to: api",
		},
	},
	{
		name: "ios' and mac's kind", path: "apple/app/network/Shared/Config/AppClientInfo.swift",
		from: "static var deviceType: String {", to: "/// This build's distribution.",
		setting:  regexp.MustCompile(`(?m)^\s+(return) (.*)$`),
		settings: map[string]string{"return": `"macos"|"ios"|SdkClientDistributionAppStore|SdkClientDistributionMacDirect`},
	},
	{
		name: "windows' process", path: "windows/app/src/App/App.xaml.cpp",
		from: "void App::OnLaunched(", to: "} catch (",
		setting:  regexp.MustCompile(`(?m)\burnw::(SdkInit)\((.*)\);$`),
		settings: map[string]string{"SdkInit": "/*isService=*/false, 64ll * 1024 * 1024"},
	},
	{
		name: "windows' memory", path: "windows/app/src/Common/Sdk.cpp",
		from: "void SdkInit(bool isService, int64_t memoryLimitBytes) {", to: "\n}\n",
		setting:  regexp.MustCompile(`(?m)\burnet::(set\w+)\((.*)\);$`),
		settings: map[string]string{"setLogDir": "logDir", "setMemoryLimit": "memoryLimitBytes"},
	},
	{
		name: "windows' api", path: "windows/app/src/App/SdkHost.cpp",
		from: "void SdkHost::BindApiLocked() {", to: "\n}\n",
		setting: regexp.MustCompile(`(?m)\bapi_->(set\w+)\((.*)\);$`),
		settings: map[string]string{
			"setClientInfo": "urnet::newClientInfoWithDistribution(kClientDeviceType, appVersion_, kClientDistribution)",
			"setMailLocale": "LocalTimeZoneId(), DeviceLanguages()",
		},
	},
	{
		name: "windows' kind", path: "windows/app/src/App/SdkHost.cpp",
		from: "constexpr const char* kClientDeviceType", to: "}  // namespace",
		setting:  regexp.MustCompile(`(?m)(kClientDistribution|^) = (.*);$`),
		settings: map[string]string{"": `"windows"`, "kClientDistribution": "urnet::ClientDistributionWindows"},
	},
	{
		name: "linux's process", path: "linux/app/src/SdkHost.cpp",
		from: "signOut_.Load();", to: "urnet::newNetworkSpaceManager(",
		setting:  regexp.MustCompile(`(?m)\burnet::(set\w+)\((.*)\);$`),
		settings: map[string]string{"setLogDir": "logDir", "setMemoryLimit": "kMemoryLimit"},
	},
	{
		name: "linux's memory", path: "linux/app/src/SdkHost.cpp",
		from: "constexpr int64_t ", to: "\n\n",
		setting:  regexp.MustCompile(`(?m)^(?:constexpr int64_t )?(kMemoryLimit) = (.*);$`),
		settings: map[string]string{"kMemoryLimit": "64ll * 1024 * 1024"},
	},
	{
		name: "linux's api", path: "linux/app/src/SdkHost.cpp",
		from: "void SdkHost::AdoptSpaceApiLocked() {", to: "\n}\n",
		setting:  regexp.MustCompile(`(?m)^\s+(ReportClientInfo|api_->set\w+)\((.*)\);$`),
		settings: map[string]string{"ReportClientInfo": "*api_, kAppVersion", "api_->setMailLocale": "LocalTimeZoneId(), DeviceLanguages()"},
	},
	{
		name: "linux's kind", path: "linux/app/src/NetworkSpaceConfig.hpp",
		from: "inline constexpr const char* ", to: "inline void ReportClientInfo(",
		setting:  regexp.MustCompile(`(?m)(kClientInfoDeviceType = |#define UR_DISTRIBUTION )(.*)$`),
		settings: map[string]string{"kClientInfoDeviceType = ": `"linux";`, "#define UR_DISTRIBUTION ": `"linux"`},
	},
}

// Every setting for its whole process that an app's code makes anywhere: "" where app/starts.go makes it too,
// else why a journey has none. One that isn't here may change what the app does, so a journey would prove another app.
var processSettings = map[string]string{
	"setMemoryLimit": "", "setCountryNamer": "", "setDnsPresetsHideAdBlocking": "", "setExtenderStoreReadOnly": "", "setLogDir": "",
	"setLogDirForProcess": "",
	// Windows' is said by its service, which is another process than the app
	"setNetworkCountryCode":          "",
	"setControlIpFamilyPolicy":       "a developer's switch, off until somebody turns it, as every process says (process_test.go)",
	"setIosMemoryPolicyForTesting":   "a debug build's",
	"setMemoryProfileRate":           "a debug build's",
	"setLogVerbosity":                "a developer's switch",
	"setEgressInterfaceIndex":        "the VPN's own way around itself, and no VPN is on here",
	"setSidecarInAppPromptWindow":    "the window that Windows shows its prompt over",
	"setExtensionStartupTraceHost":   "Apple's tunnel, another process than the app",
	"setExtensionMemoryReportDevice": "Apple's tunnel, another process than the app",
}

func TestEveryProcessSettingIsAStarts(t *testing.T) {
	calls := map[string]*regexp.Regexp{
		"android": regexp.MustCompile(`\bSdk\.([sS]et[A-Z]\w+)\b`),
		// the settings of a type (SdkSetPointsLeaderboardPublicResult) are no calls
		"apple":   regexp.MustCompile(`\bSdk([sS]et[A-Z]\w+)\(`),
		"windows": regexp.MustCompile(`\burnet::([sS]et[A-Z]\w+)\(`),
		"linux":   regexp.MustCompile(`\burnet::([sS]et[A-Z]\w+)\(`),
	}
	made := map[string]bool{}
	for repo, call := range calls {
		eachFile(t, repo, func(path string, test bool, content string) {
			if test {
				return
			}
			for _, match := range call.FindAllStringSubmatch(content, -1) {
				name := "s" + match[1][1:]
				// an argument of a call to our server
				if strings.HasSuffix(name, "Args") {
					continue
				}
				made[name] = true
				if _, known := processSettings[name]; !known {
					t.Errorf("%s: %s sets %s for its whole process, and app/starts.go doesn't", repo, path, name)
				}
			}
		})
	}
	for name := range processSettings {
		if !made[name] {
			t.Errorf("no app makes the setting %s any more", name)
		}
	}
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
	"NewNetworkSpaceKey", "NewNetworkSpaceManager", "SessionSignOutResult",
	// what a person left on this device: android LeftData.kt, apple LeftData.swift, windows LeftDataPane.cpp, linux account/LeftData.cpp
	"SidecarLeftDataAsked", "SidecarLeftDataErased", "SidecarLeftDataFailed", "SidecarLeftDataOffer", "SidecarLeftDataOffersUrLogout",
	"SidecarLeftDataSnapshot", "SidecarLeftDataViewController",
	// what an app sets for its process and its api, and Android's device with its own store of keys for what it forwards
	"DefaultDeviceLocalSettingsWithMemoryTarget", "NewClientInfoWithDistribution", "NewDeviceLocalWithForwardKeyStore", "SetCountryNamer",
	"SetDnsPresetsHideAdBlocking", "SetExtenderStoreReadOnly", "SetMemoryLimit", "SetNetworkCountryCode",
	// and what of it holds (process.go)
	"GetControlIpFamilyPolicy", "GetExtenderStoreReadOnly",
	"SidecarForwardKeyStoreFailed", "SidecarForwardKeyStoreOk",
	"SidecarForwardSecret", "SidecarForwardSecretAbsent", "SidecarForwardSecretFailed", "SidecarForwardSecretPresent",
	// the account's sign-in after a start: linux SdkHost.cpp, windows SdkHost.cpp
	"AccountSignInKept",
	// the Sidecar, as the app opens it
	"CloseSidecarInApp", "NewSidecarSafetyChecker", "DefaultSidecarAppHostSettings", "DefaultSidecarDesktopHostSettings", "NewSidecarAppHost", "NewSidecarDesktopHost",
	"Sidecar", "SidecarAppHost", "SidecarAppWindowBudgetMillis", "SidecarAppWindowSend", "SidecarDesktopHost", "SidecarSignOutNoticeNone",
	"SidecarHostClassAndroid", "SidecarHostClassDesktop", "SidecarHostClassIos", "SidecarInAppCloseMillis", "SidecarResult",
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
	"SubscriptionBalanceResult",
	// UR Pro and the compute plans, as each app sells them (buy.go names each app's file)
	"BuildInlineCheckoutBridgeUrl", "BuildPaySheetUrl", "NewSubscriptionBalanceViewController", "PlanMonthly", "SidecarComputePlansViewController", "SidecarComputeViewController",
	"StripeCreateCheckoutSessionArgs", "StripeCreateCheckoutSessionResult", "StripeCreateCustomerPortalArgs", "StripeCreateCustomerPortalResult",
	"StripePaymentSheetArgs", "StripePaymentSheetResult", "StripeRedirectOnCompletionNever", "StripeUiModeEmbedded",
	"SubscriptionBalanceViewController", "SubscriptionDetailsResult", "VerifyAppleTransactionArgs", "VerifyPlayPurchaseArgs", "VerifyStorePurchaseResult", "VerifyStripeCheckoutArgs",
}

// What a journey may import: it reaches an app through this package alone, never the sdk, the core or the server.
var journeyImports = []string{"bytes", "encoding/json", "fmt", "os", "path/filepath", "slices", "strings", "testing", "time"}

// Journeys share a server beside each other, all apps at once. One that changes something there for everybody has a server
// of its own, and says what it changes.
func TestEveryJourneySharesItsServerOrSaysWhyNot(t *testing.T) {
	journeys, err := filepath.Glob("journey_*_test.go")
	if err != nil || len(journeys) == 0 {
		t.Fatalf("no journey is here: %v", err)
	}
	found := 0
	for _, path := range journeys {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, journey := range strings.Split(string(source), "\nfunc TestJourney")[1:] {
			found += 1
			name, body, _ := strings.Cut(journey, "(t *testing.T) {\n")
			body, _, _ = strings.Cut(body, "\n}\n")
			shares, own := strings.HasPrefix(body, "\tt.Parallel()\n"), strings.HasPrefix(body, "\t// Alone on its server: ")
			if !shares && !own {
				t.Errorf("%s: TestJourney%s neither shares its server nor says why it can't", path, name)
			}
			if days := strings.Contains(body, "AfterDays("); days && !own {
				t.Errorf("%s: TestJourney%s lets days pass for everybody", path, name)
			}
		}
	}
	if found < 100 {
		t.Fatalf("found %d journeys", found)
	}
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		for _, use := range sharedNames(parseFile(t, path)) {
			t.Errorf("%s: %s, which Android's two builds share, and the Mac's two: take app.kind", path, use)
		}
	}
}

// Where a file makes a name out of App.Name, or opens a second device by it. Both builds of a phone or computer walk a journey
// at once on one server, so a domain, a calendar or a list named like that would be two people's, and the second device
// another build than the first.
func sharedNames(file *ast.File) (uses []string) {
	for _, declared := range file.Decls {
		function, ok := declared.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		// what stands for an app here: a receiver, a parameter, also of a function within, or another app that it opened
		apps := map[string]bool{}
		ast.Inspect(function, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.Field:
				if pointer, ok := node.Type.(*ast.StarExpr); ok {
					if of, ok := pointer.X.(*ast.Ident); ok && of.Name == "App" {
						for _, name := range node.Names {
							apps[name.Name] = true
						}
					}
				}
			case *ast.AssignStmt:
				for i, value := range node.Rhs {
					call, ok := value.(*ast.CallExpr)
					if !ok || len(node.Lhs) != len(node.Rhs) {
						continue
					}
					called, isMethod := call.Fun.(*ast.SelectorExpr)
					if name, ok := node.Lhs[i].(*ast.Ident); ok && isMethod && called.Sel.Name == "Beside" {
						apps[name.Name] = true
					}
				}
			}
			return true
		})
		namesApp := func(node ast.Node) (found bool) {
			ast.Inspect(node, func(node ast.Node) bool {
				if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "Name" {
					switch of := selector.X.(type) {
					case *ast.Ident:
						found = found || apps[of.Name]
					case *ast.SelectorExpr:
						found = found || of.Sel.Name == "app"
					}
				}
				return !found
			})
			return found
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.BinaryExpr:
				if node.Op == token.ADD && namesApp(node) {
					uses = append(uses, function.Name.Name+" puts a name together with App.Name")
					return false
				}
			case *ast.CallExpr:
				if called, ok := node.Fun.(*ast.SelectorExpr); ok && called.Sel.Name == "Beside" && slices.ContainsFunc(node.Args, func(value ast.Expr) bool { return namesApp(value) }) {
					uses = append(uses, function.Name.Name+" opens a second device by App.Name")
				}
			}
			return true
		})
	}
	return uses
}

func TestANameThatTwoBuildsShareIsFound(t *testing.T) {
	const source = `package alone
func (self *App) list(name string) string { return self.Name + "-" + name }
func domain(app *App) string { return "dana-" + strings.ToLower(app.Name) + ".example" }
func again(app *App) *App { return app.Beside(app.Name) }
func calendar(t *testing.T) { forEachApp(t, func(t *testing.T, app *App) { add("dana-" + app.Name) }) }
func (self *Bot) path() string { return self.app.Name + "/notes" }
func other(app *App) string { other := app.Beside("linux"); return other.Name + "-news" }
func fine(app *App, entry os.DirEntry, file File) string {
	if app.Name == "ur" { t.Fatalf("%s fails", app.Name) }
	return app.kind + entry.Name() + file.Name
}`
	file, err := parser.ParseFile(token.NewFileSet(), "source.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	if uses := sharedNames(file); len(uses) != 6 || strings.Contains(strings.Join(uses, "\n"), "fine") {
		t.Fatalf("found %q", uses)
	}
}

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
			case "fill.go":
				// the AutoFill extension's own library, which never has the sdk in it
				allowed = append(allowed, "github.com/urnetwork/sdk/fillkit")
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
