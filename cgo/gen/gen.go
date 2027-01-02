// Generates the c abi for the full sdk surface.
//
// Usage: go run ./gen (from the cgo module root)
//
// Emits:
//
//	exports_gen.go, exports_gen_unix.go  - cgo export wrappers
//	callbacks.h, callbacks.c             - c callback typedefs and invoke shims
//	include/urnetwork_sdk.h              - the public c header
//	include/urnetwork_sdk.def            - windows module definition (for import libs)
//	coverage_report.txt                  - what is exported, what is skipped and why
//
// Mapping model (hybrid):
//   - behavioral objects cross as opaque uint64_t handles (release with urnet_release)
//   - data structs, slices, and maps cross as json strings
//   - sdk.Id crosses as a uuid string; sdk.Time as unix epoch milliseconds (0 = none)
//   - listener/callback interfaces cross as c function pointers + user_data
//   - []byte parameters cross as (const uint8_t*, int32_t)
//   - a lone string result named errorId is an error id, "" on success: when
//     the call cannot run the export answers errorIdInternal, never NULL
//     (see errorIdResult)
package main

import (
	"fmt"
	"go/build/constraint"
	"go/constant"
	"go/format"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/tools/go/packages"
)

const sdkPath = "github.com/urnetwork/sdk"

const snTopStandingAddListenerCName = "urnet_sn_top_standing_view_controller_add_standing_listener"
const sidecarConnectedAppsAddListenerCName = "urnet_sidecar_connected_apps_add_listener"
const sidecarTlsSignInAddListenerCName = "urnet_sidecar_tls_sign_in_add_listener"
const sidecarHarnessWorkSubscribeCName = "urnet_sidecar_harness_work_subscribe"
const sidecarHarnessWorkListenerName = "SidecarHarnessWorkListener"
const sidecarHarnessWorkReleaseCallback = "urnet_sidecar_harness_work_release_cb"
const sidecarHarnessWorkReleaseTypedef = "typedef void (*" + sidecarHarnessWorkReleaseCallback + ")(void* user_data);"

// The end of a listener, the same for every subscription (cgo/listener_calls.go).
const subDoneTypedef = "typedef void (*urnet_sub_done_cb)(void* user_data);"

const subCloseThenHeader = `/* ----- the end of a listener (hand-written) ----- */

/* closes a subscription as urnet_sub_close does, and calls done once with
 * user_data after the last call of its listener has returned: before this
 * returns where no call is running, else on the thread of that call. no call
 * of the listener starts after this. it never waits, so a listener can end its
 * own subscription. done is called for a handle that is no subscription too.
 * free what a listener captured in done, never right after urnet_sub_close,
 * which a call can outlive. the handle is still the caller's to release. */
` + subDoneTypedef + `
void urnet_sub_close_then(uint64_t self, urnet_sub_done_cb done, void* user_data);

`

const retainedListenerHeaderDoc = `/* Passing release_user_data transfers ownership on entry, even if registration fails.
 * It receives listener_user_data once after retirement and all admitted calls finish.
 * Without it, the caller keeps the callback data alive through admitted calls. */`

// behavioral types cross the abi as opaque handles
var behavioralTypes = map[string]bool{
	"SessionLastUsed":         true,
	"NetworkSessionInfo":      true,
	"NetworkSessionsRevision": true,
	"NetworkSessionsResult":   true,
	"SessionSignOutResult":    true,
	"SessionOperationResult":  true,
	"ClientSessionError":      true,
	"ClientSessionAction":     true,
	"ClientSessionSnapshot":   true,
	"NetworkSessionInfoList":  true,
	"ClientSessionActionList": true,
	"ClientSessionGroup":      true,
	"ClientSessionGroupList":  true,

	"Socket": true,
	// These immutable observations expose private state through getters.
	// JSON would erase both their values and their ownership identity.
	"LocalAuthStateSnapshot":          true,
	"LocalStateResetResult":           true,
	"DeviceLocalLoadResult":           true,
	"DeviceLocalSaveResult":           true,
	"LocalStateLocationReadResult":    true,
	"LocalStateKeyMaterialReadResult": true,
	// Its guarded action must retain the private API owner and generation.
	"ClientRefreshIntegrityNotice": true,
	// A device's teardown observation (QD-1423): its own goroutine samples until it is finished, aborted or its
	// lifetime ends, and only its methods read what it holds. As json it crossed as "{}", starting an observer the
	// C side could not finish; as a handle desktop instrumentation finishes it as the mobile apps do.
	"MemoryTeardownObservation": true,

	"NetworkSpaceManager":        true,
	"NetworkSpace":               true,
	"Api":                        true,
	"AsyncLocalState":            true,
	"LocalState":                 true,
	"Device":                     true,
	"DeviceLocal":                true,
	"DeviceRemote":               true,
	"DeviceStats":                true,
	"ProxyDevice":                true,
	"Sub":                        true,
	"IoLoop":                     true,
	"PacketBatch":                true,
	"Tunnel":                     true,
	"ConnectGrid":                true,
	"DeviceLocalKeyMaterial":     true,
	"DeviceRpcKeyMaterial":       true,
	"WebsocketDeviceRpcDialer":   true,
	"WebsocketDeviceRpcListener": true,
	// the app-wide client event batcher: a background goroutine and persisted
	// state, so it must cross as a handle with its methods, not as json
	"ClientEventQueue": true,
	// one wallet-connect proof: lock-guarded session state and methods
	"BittensorWalletSession": true,
	"BittensorLocalKeyFlow":  true,
	// one Microsoft or X browser sign-in: its private state, nonce and clock
	"MicrosoftSignInAttempt": true,
	"XSignInAttempt":         true,
	// the Top 200 claim, both halves: lock-guarded, with their stores behind them
	"SnFleetClaim":  true,
	"SnFleetDevice": true,
	// the client limit notice's episode state: private fields and methods
	"ClientLimitNoticeTracker": true,
	// the Pro features notice's episode state: private fields and methods
	"ProFeaturesNoticeTracker": true,
	// the out of data notice's quiet time: lock-guarded private state and methods
	"InsufficientBalanceNoticeQuietTime": true,
	// the network space's start gate: lock-guarded private state, a balance
	// read in flight, and listeners
	"ConnectStartGate": true,
	// the balance's Pro and jwt refresh decision: lock-guarded private state
	"SubscriptionProTracker": true,
	// the subscription notices and the trial reminder: lock-guarded private
	// state, a details read in flight, and listeners
	"SubscriptionStateTracker": true,
	// the in-app re-engagement rules: lock-guarded state persisted in the
	// space's local state dir, with methods
	"ReengageInApp": true,
	// one purchase attempt's events: lock-guarded state (started, ended) and
	// methods that build each event once
	"PurchaseAttempt": true,
	// the tunnel and service restart pace: lock-guarded private run state and
	// methods (tunnel_start_backoff.go)
	"TunnelStartBackoff": true,
	// the system stop the app keeps: lock-guarded private state and methods
	// (vpn_system_stop.go)
	"VpnSystemStop": true,

	"AccountDeletionViewController":       true,
	"AccountPointsViewController":         true,
	"AccountPreferencesViewController":    true,
	"AccountViewController":               true,
	"FileEditorViewController":            true,
	"AdvancedSettingsViewController":      true,
	"AppSplitViewController":              true,
	"BittensorConvertViewController":      true,
	"BlockActionViewController":           true,
	"BlockedLocationsViewController":      true,
	"DnsLookupViewController":             true,
	"ConnectViewController":               true,
	"ConnectPillStackViewController":      true,
	"ContractViewController":              true,
	"CryptoInvoiceViewController":         true,
	"PlanChangeViewController":            true,
	"TrialQuestionViewController":         true,
	"SnFleetClaimViewController":          true,
	"SplitRulesViewController":            true,
	"SplitTunnelEnforcement":              true,
	"SubscriptionBalanceViewController":   true,
	"ContractDetailsViewController":       true,
	"ClientSessionViewController":         true,
	"DataLeaderboardViewController":       true,
	"DevicesViewController":               true,
	"ManageDevicesViewController":         true,
	"NetworkMenuViewController":           true,
	"ExtenderViewController":              true,
	"FeedbackViewController":              true,
	"LocationsViewController":             true,
	"LoginViewController":                 true,
	"NetworkNameValidationViewController": true,
	"NetworkUserViewController":           true,
	"OptimizeViewController":              true,
	"PeerViewController":                  true,
	"PostQuantumIdentityViewController":   true,
	"ProvideViewController":               true,
	"ProviderLocationsViewController":     true,
	"ProviderSpeedCheckViewController":    true,
	"ReferralCodeViewController":          true,
	"ReferralCodeEntry":                   true,
	"PointsLeaderboardViewController":     true,
	"SnTopStandingViewController":         true,
	"ProviderStatusViewController":        true,
	"ProFeaturesViewController":           true,
	"ProxyViewController":                 true,
	"WalletViewController":                true,
	// a sign-in through a Team's own provider, and an Owner's repair of it
	"TeamLoginViewController":  true,
	"TeamRepairViewController": true,

	// sdk.Sidecar's handles (sidecar §18.5's Gate table, SDK-M8-06): each holds a lock-guarded core or a daemon
	// session and its listeners, so it crosses as a handle with its methods. SidecarSearch and SidecarSearchHandle
	// joined with M10's search API (SDK-M10-01).
	"Sidecar": true,
	// A desktop app's hold on ur daemon (sidecar_daemon.go): its looks, its listeners and the Sidecar it hands out.
	"SidecarDaemon": true,
	// A desktop app's host of its Sidecar (sidecar_desktop_host.go): the daemon's hold, the shell and one snapshot.
	"SidecarDesktopHost":    true,
	"SidecarEvs":            true,
	"SidecarMail":           true,
	"SidecarSockets":        true,
	"SidecarSocketListener": true,
	"SidecarApprovals":      true,
	"SidecarDirectory":      true,
	"SidecarSearch":         true,
	"SidecarFiles":          true,
	"SidecarSearchHandle":   true,
	// A desktop app's view of service discovery (sidecar §18.5, §17.7.1): the Sidecar's ctx and its daemon session.
	"SidecarDiscovery": true,
	// The compute surface's wrappers (DESIGN-COMPUTE §15.3; CSURF-M11-01), each over the Sidecar's ctx and backends,
	// and the support conversation's (§28.4). Several are shells whose methods their areas add in their own files; as
	// handles those methods bind when they land, where as json each accessor would answer "{}" and changing it to a
	// handle would then break the abi.
	"SidecarAgents":                   true,
	"SidecarAutoApprovals":            true,
	"SidecarCalendar":                 true,
	"SidecarCompute":                  true,
	"SidecarConnections":              true,
	"SidecarEnclaves":                 true,
	"SidecarHarness":                  true,
	"SidecarHarnessRuns":              true,
	"SidecarHarnessWork":              true,
	"SidecarListeners":                true,
	"SidecarModels":                   true,
	"SidecarPlans":                    true,
	"SidecarRedactions":               true,
	"SidecarHumanInputViewController": true,
	"SidecarPrivateInputs":            true,
	"SidecarPrivacyViewController":    true,
	"SidecarMemoryViewController":     true,
	"SidecarSshSession":               true,
	"SidecarSupport":                  true,
	// Erasing a session, a message or an entry from the record.
	"SidecarRecordEraseViewController": true,
	// Saving a private value in the app.
	"SidecarSecretSaveViewController": true,
	// Account's list
	"SidecarAccountRowsViewController": true,
	// A run's text, whose snapshot crosses as json from the version the app holds.
	"SidecarSessionThreadViewController": true,
	// Account's list, Team, Bridge and Connected apps
	"SidecarTeamViewController":           true,
	"SidecarTeamPeopleViewController":     true,
	"SidecarTeamWaitingViewController":    true,
	"SidecarTeamAddViewController":        true,
	"SidecarTeamSignInViewController":     true,
	"SidecarTeamDomainsViewController":    true,
	"SidecarTeamAuditViewController":      true,
	"SidecarTeamJoinViewController":       true,
	"SidecarTeamPlanViewController":       true,
	"SidecarTeamAskViewController":        true,
	"SidecarTeamRolesViewController":      true,
	"SidecarTeamRulesViewController":      true,
	"SidecarTeamGroupViewController":      true,
	"SidecarTeamRoleEditViewController":   true,
	"SidecarTeamBillingViewController":    true,
	"SidecarSetUpViewController":          true,
	"SidecarWaitingDevicesViewController": true,
	"SidecarWaitingViewController":        true,
	"SidecarLostKeysViewController":       true,
	"SidecarTakeBackViewController":       true,
	"SidecarBridgeViewController":         true,
	"SidecarBridgeSignInViewController":   true,
	"SidecarConnectedAppsViewController":  true,
	"SidecarDeletedNetworkViewController": true,
	"SidecarSignOutViewController":        true,
	"SidecarKeptStorageViewController":    true,
	// Settings, Approvals: what a person approved that lasts
	"SidecarStandingApprovalsViewController": true,
	// Outside assistants: this computer's switch, its address and who is let in.
	"SidecarAssistantsViewController": true,
	// Team, Projects: what somebody shows to their team, asking for access, and who has it
	"SidecarTeamProjectsViewController": true,
	// Team, Shared sessions: what somebody shows to their team, asking for one, using it, and the answers that wait
	"SidecarTeamAgentsViewController": true,
	// The Bot's programs and what is reviewed there: the list, a program, a run's plan, a schedule, what leaves and
	// arrives as a file, templates, skills, the reviewer, the mentor and the deliveries that wait.
	"SidecarProgramsViewController":        true,
	"SidecarProgramViewController":         true,
	"SidecarPlanViewController":            true,
	"SidecarProgramScheduleViewController": true,
	"SidecarProgramArchiveViewController":  true,
	"SidecarProgramImportViewController":   true,
	"SidecarTemplatesViewController":       true,
	"SidecarTemplateResultsViewController": true,
	"SidecarSkillsViewController":          true,
	"SidecarSkillGetViewController":        true,
	"SidecarSkillImportViewController":     true,
	"SidecarSkillLibraryViewController":    true,
	"SidecarReviewerViewController":        true,
	"SidecarMentorViewController":          true,
	"SidecarDeliveriesViewController":      true,
	// Go apps: the group on the Programs page, one Go app and its log.
	"SidecarGoAppsViewController":     true,
	"SidecarGoAppViewController":      true,
	"SidecarGoAppLogViewController":   true,
	"SidecarGoCompilerViewController": true,
	// The Bot's run and all around it: its sessions, harnesses, deadline, questions, requests and approvals, the agents,
	// the runs in open harnesses and what the Bot left open.
	"SidecarSessionsViewController":          true,
	"SidecarHarnessesViewController":         true,
	"SidecarRunDeadlineViewController":       true,
	"SidecarRunQuestionsViewController":      true,
	"SidecarRunRequestsViewController":       true,
	"SidecarSettingsToConfirmViewController": true,
	"SidecarAgentsFeedViewController":        true,
	"SidecarAgentViewController":             true,
	"SidecarLeftOpenViewController":          true,
	"SidecarAttachedRunsViewController":      true,
	"SidecarAgentInstructionsViewController": true,
	"SidecarAgentApprovalsViewController":    true,
	"SidecarBotRunViewController":            true,
	// the models, the providers, and what is paid (DESIGN-UI T4, T7, T47 to T49, T60 to T68, T72 and A6)
	"SidecarAgentSettingsViewController":  true,
	"SidecarComputePlansViewController":   true,
	"SidecarComputeViewController":        true,
	"SidecarModelPickerViewController":    true,
	"SidecarModelProvidersViewController": true,
	"SidecarModelSettingsViewController":  true,
	"SidecarModelTiersViewController":     true,
	"SidecarModelTuningViewController":    true,
	"SidecarPersonalPlansViewController":  true,
	"SidecarProviderKeysViewController":   true,
	"SidecarTuningViewController":         true,
	// what the Bot's programs tell the person
	"SidecarProgramNoticesViewController": true,
	// Local settings access survives a closed foreground Harness.
	"SidecarHarnessPreferences": true,
	// A support message the app builds a piece at a time, its files named by their place in the app's own storage
	// (AN-39): its pieces live in the handle until its Send, which json would drop.
	"SidecarSupportMessage": true,
	// The remote harness controller keeps its identity even while discovery is unavailable.
	"SidecarRemoteHarnesses": true,
	// Burner's view controllers (UI-HANDOFF.md section 5.4): the book (sdk-mail-wiring) and the inbox
	// (sdk-mail-read), each over its SidecarMail's backend with its listeners and its refresh.
	"SidecarMailBook":  true,
	"SidecarMailInbox": true,
	// Burner's screens' controllers: each holds its state, its reads and its listeners.
	"SidecarBurnerHomeViewController":    true,
	"SidecarMailAllowedViewController":   true,
	"SidecarMailBlockedViewController":   true,
	"SidecarMailCategoryViewController":  true,
	"SidecarMailInboxEditViewController": true,
	"SidecarMailCleanupViewController":   true,
	"SidecarMailComposeViewController":   true,
	"SidecarMailGroupViewController":     true,
	"SidecarMailIndexerViewController":   true,
	"SidecarMailListViewController":      true,
	"SidecarMailMessageViewController":   true,
	"SidecarMailOutboxViewController":    true,
	"SidecarMailRecordsViewController":   true,
	"SidecarMailRulesViewController":     true,
	"SidecarMailSearchViewController":    true,
	"SidecarMailSpamViewController":      true,
	"SidecarMailToolsViewController":     true,
	"SidecarNewCategoryViewController":   true,
	"SidecarNewGroupViewController":      true,
	// Where a person's mail goes on to: its reads and its listeners.
	"SidecarMailForwardingViewController": true,
	// The email address of one of the person's agents: its reads and its listeners.
	"SidecarAgentMailAddressViewController": true,
	// What removed devices had deleted (DESIGN-UI D-UI-102), which the person answers: its reads and its listeners.
	"SidecarRemovedDeletionsViewController": true,
	// The Account and Team screens' view controller (UI-HANDOFF.md section 5.4's sdk-team-surface): the person's Api,
	// the team's state, its listeners and its reader.
	"SidecarTeam": true,
	// The other-device review's actor-bound reader and the inventory and preview it answers (ANDROID-UI L18): each
	// holds one opening's native member scope, so it crosses as a handle with its methods.
	"SidecarOtherDeviceReader":    true,
	"SidecarOtherDeviceInventory": true,
	"SidecarOtherDeviceReview":    true,
	// One opening of a member's review: its sign-in, its consent and the exact values it shows stay with the sdk.
	"SidecarPendingApprovalsReview":     true,
	"SidecarNetworkDisclosureReview":    true,
	"SidecarPersonalDisclosureReview":   true,
	"SidecarAutoApprovalSettingsReview": true,
	// A held delivery with the evidence of what was shown, which its json never carries.
	"SidecarDeliveryDecision": true,
	// The native Connected apps controller holds the Sidecar's selected API and its subscriptions.
	"SidecarConnectedApps": true,
	// The public names' sign-in controller (DESIGN-UI BR5) holds the Sidecar's core or daemon and its subscriptions.
	"SidecarTlsSignIn": true,
	// Windows' own question for a passkey
	"SidecarWindowsPasskeys":       true,
	"SidecarWindowsPasskeyRequest": true,
	"SidecarWindowsPasskeyReply":   true,
	// The person's programs (DESIGN-COMPUTE §29.6; PROG-M13-06) hold the Sidecar's core or daemon and their listeners'
	// watches; later tasks add their pairs to it, which bind as its methods when they land.
	"SidecarPrograms": true,
	// Left open (§36.11) keeps each watch and approval on the selected Sidecar.
	"SidecarThreads": true,
	// Storage() (sidecar §18.5; owner decision 816; storage-sdk): the storage view controller holds the Sidecar's core
	// or daemon, its state, its listeners and a running export; its migrations and pairings act through it.
	"SidecarStorage":    true,
	"SidecarMigrations": true,
	"SidecarPairings":   true,
	// The cloud setup wizard's calls (sidecar §18.5's CloudSetup(), D-SDK-38; STORAGE-814 T73) hold the Sidecar's core
	// or daemon, the plans Plan answered and each running create's end.
	"SidecarCloudSetup": true,
	// The shell's own controller, and those of the storage, cloud, support and settings screens: each holds its state,
	// its reads and its listeners.
	"SidecarApprovalsViewController":        true,
	"SidecarAutoApprovalsViewController":    true,
	"SidecarCalendarsViewController":        true,
	"SidecarCloudMachinesViewController":    true,
	"SidecarCloudSetupViewController":       true,
	"SidecarCloudUnfinishedViewController":  true,
	"SidecarConnectionsViewController":      true,
	"SidecarDisclosuresViewController":      true,
	"SidecarFileLinksViewController":        true,
	"SidecarGitViewController":              true,
	"SidecarKeptViewController":             true,
	"SidecarOldVersionsViewController":      true,
	"SidecarOtherDevicesViewController":     true,
	"SidecarPresenceKeyViewController":      true,
	"SidecarShellViewController":            true,
	"SidecarStorageConflictsViewController": true,
	"SidecarStorageMoveViewController":      true,
	"SidecarStoragePairingViewController":   true,
	"SidecarStorageViewController":          true,
	"SidecarSupportFormViewController":      true,
	"SidecarSupportViewController":          true,
	"SidecarUpdateViewController":           true,
	// the Linux app's system service (linux_service_view_controller.go)
	"LinuxServiceViewController": true,

	// the sign-in screen's buttons (sign_in_methods_view_controller.go)
	"SignInMethodsViewController": true,
	// the crash report prompt and its store (crash_reports.go)
	"CrashReportViewController": true,
	"CrashReportStore":          true,
}

// skipped types are not exported. mirror the gomobile validate exclusions
// (see build/Makefile): rpc gob internals, testing and platform constructors.
var skipTypes = map[string]string{
	"SidecarFileHost":           "an app platform picker, see Sidecar.SetFileHost",
	"IoLoopDiagnosticSession":   "private acceptance diagnostic (native mobile only)",
	"Dialer":                    "native Go socket interface; manual C socket exports",
	"TLSDialer":                 "native Go TLS interface; manual C socket exports",
	"Conn":                      "net.Conn alias; manual C socket exports",
	"DeviceSocketRequest":       "socket RPC internal",
	"DeviceSocketResponse":      "socket RPC internal",
	"DeviceSubprotocolRequest":  "subprotocol RPC internal",
	"DeviceSubprotocolResponse": "subprotocol RPC internal",
	"RemoteSubprotocol":         "Go/JS RPC session; native bindings use DeviceLocal subprotocol methods",
	"DeviceLocalRpc":            "rpc gob internal (macOS parity: ignored)",
	"DeviceRemoteRpc":           "rpc gob internal (macOS parity: ignored)",
	// the app's compute hosts, whose setters skipMethods names with the reason
	"SidecarConnectHost":            "an app's compute host; see Sidecar.SetConnectHost",
	"SidecarLocalInferenceHost":     "an app's compute host; see Sidecar.SetLocalInferenceHost",
	"SidecarLocalEngineArgs":        "what an app's own engine takes; see SidecarLocalInferenceHost",
	"SidecarLocalInferenceListener": "the local inference host's listener; see Sidecar.SetLocalInferenceHost",
	"SidecarSafetyClassifierHost":   "an app's compute host; see Sidecar.SetSafetyClassifierHost",
	// the app's web engines for Go apps, whose setter skipMethods names with the reason
	"GoAppEngineHost":     "an app's web engines; see Sidecar.SetGoAppEngineHost",
	"GoAppEngine":         "one of an app's web engines; see Sidecar.SetGoAppEngineHost",
	"GoAppEngineListener": "a web engine's listener; see Sidecar.SetGoAppEngineHost",
	// the storage hosts' seams, whose setters skipMethods names with the reason
	"SidecarStorageFolders":    "a phone's storage host; see Sidecar.SetStorageFolders",
	"SidecarStorageBackupHost": "a phone's storage host; see SidecarStorage.SetBackupHost",
	// the apps' hardware key for a cloud stack, whose setter skipMethods names with the reason
	"SidecarCloudKeyHost": "an app's hardware key host; see SidecarCloudSetup.SetCloudKeyHost",
	// a sandboxed macOS app's way to start ur, whose setter skipMethods names with the reason
	"SidecarDaemonStarter": "a sandboxed app's own start; see SidecarDaemon.SetStarter",
	// the macOS app's provider and its handoff with the packet tunnel
	// (docs/MACOS-APP-PROVIDER.md): windows and linux run one provider
	// process, their service, so there is nothing to hand off
	"AppProvider":                             "macOS app provider handoff (gomobile only)",
	"AppProviderStatusChangeListener":         "macOS app provider handoff (gomobile only)",
	"AppProviderClientIdentityChangeListener": "macOS app provider handoff (gomobile only)",
	"ClientLease":                             "macOS app provider handoff (gomobile only)",
	"ClientLeaseHold":                         "macOS app provider handoff (gomobile only)",
	"ClientLeaseReleaseRequestListener":       "macOS app provider handoff (gomobile only)",
	// the apple apps' once per connect decision over the system's VPN status
	// notifications (tunnel_connect_once.go): windows and linux read the
	// tunnel state from their own service
	"TunnelConnectOnce": "apple VPN status notifications (gomobile only)",
	// the phone apps' and the Mac apps' host of their own Sidecar
	// (sidecar_app_host.go): a Windows or Linux app's runs in ur's daemon, in
	// its own process (sidecar_in_app.go)
	"SidecarAppHost":              "a phone app's host of its Sidecar (gomobile only)",
	"SidecarAppHostListener":      "a phone app's host of its Sidecar (gomobile only)",
	"SidecarAppHostSettings":      "a phone app's host of its Sidecar (gomobile only)",
	"SidecarAppHostSnapshot":      "a phone app's host of its Sidecar (gomobile only)",
	"SidecarPresenceSignerSource": "a phone app's host of its Sidecar (gomobile only)",
	"SidecarWakeCallback":         "a phone app's host of its Sidecar (gomobile only)",
	"SidecarWakeResult":           "a phone app's host of its Sidecar (gomobile only)",
	"SidecarWakeNotice":           "a phone app's host of its Sidecar (gomobile only)",
	"SidecarWakeNoticeList":       "a phone app's host of its Sidecar (gomobile only)",
	// its sessions behind the screen, and its Settings > Notifications
	"SidecarAppPower":                     "a phone app's host of its Sidecar (gomobile only)",
	"SidecarAppWork":                      "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNotificationsAllowed":         "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNoticeSettingsViewController": "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNoticeSettingsSnapshot":       "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNoticeSettingsListener":       "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNoticeRow":                    "a phone app's host of its Sidecar (gomobile only)",
	"SidecarNoticeRowList":                "a phone app's host of its Sidecar (gomobile only)",
	"SidecarLeftStorage":                  "what other people left on a phone (gomobile only)",
	"SidecarLeftStorageList":              "what other people left on a phone (gomobile only)",
	"SidecarLeftStorageCallback":          "what other people left on a phone (gomobile only)",
	// the folders of a phone that its person gives to their agents (sidecar_given_folders.go), whose setter skipMethods
	// names with the reason
	"SidecarGivenFolderHost":            "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFolderCheck":           "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFolderFiles":           "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFolderFile":            "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFoldersViewController": "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFoldersSnapshot":       "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFoldersListener":       "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFolderRow":             "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarGivenFolderRowList":         "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	// a phone's own presence key in its security chip (sidecar_presence_key.go): on a desktop the daemon asks, with the
	// computer's own authenticator, and the key's page is over the daemon's
	"SidecarPresenceKeyHost":   "a phone's own presence key (gomobile only)",
	"SidecarPresenceKeyAnswer": "a phone's own presence key (gomobile only)",
	// a Mac app's prompt for the computer's own unlock (sidecar_person_unlock.go), which SidecarAppHost takes: on Windows
	// and Linux ur's daemon asks
	"SidecarPersonUnlock":       "a Mac app's prompt for the computer's unlock (gomobile only)",
	"SidecarPersonUnlockAnswer": "a Mac app's prompt for the computer's unlock (gomobile only)",
	"SidecarPersonUnlockPrompt": "a Mac app's prompt for the computer's unlock (gomobile only)",
	// what Apple's AutoFill extension fills from (sidecar_app_host_fill.go), and the settings page over it. On Windows and
	// Linux browsers ask the app or ur itself
	"SidecarFillHost":                   "Apple's AutoFill extension (gomobile only)",
	"SidecarFillIdentity":               "Apple's AutoFill extension (gomobile only)",
	"SidecarFillIdentityList":           "Apple's AutoFill extension (gomobile only)",
	"SidecarFillSettingsViewController": "Apple's AutoFill extension (gomobile only)",
	"SidecarFillSettingsViewListener":   "Apple's AutoFill extension (gomobile only)",
	"SidecarFillSettingsSnapshot":       "Apple's AutoFill extension (gomobile only)",
}

var skipTypePatterns = []*regexp.Regexp{
	// gob rpc payload types, e.g. DeviceRemoteSyncRpc, BlockActionOverrideRpc
	regexp.MustCompile(`Rpc$`),
	regexp.MustCompile(`^Rpc`),
}

// explicitly not skipped even though they match skipTypePatterns
var keepTypes = map[string]bool{}

// json arguments decoded over their type's defaults rather than over a zero
// value, by the type's defaults function: a field the json omits keeps its
// default, and a NULL json is the defaults. A zero DeviceLocalSettings is no
// device configuration at all (its client settings never cross as json), and
// the type is built from DefaultDeviceLocalSettings everywhere else.
var jsonParamDefaults = map[string]string{
	"DeviceLocalSettings": "DefaultDeviceLocalSettings",
	// a zero SidecarSettings names no instance; NewSidecarLocal and NewSidecarRemote take it over its defaults
	"SidecarSettings":       "DefaultSidecarSettings",
	"SidecarDaemonSettings": "DefaultSidecarDaemonSettings",
}

var skipFuncs = map[string]string{
	"NewIoLoopDiagnosticSession": "private acceptance diagnostic (native mobile only)",
	"NewPlatformNetworkSpace":    "platform constructor (macOS parity: ignored)",
	"NewPlatformDeviceLocal":     "platform constructor (macOS parity: ignored)",
	"RequireIdFromBytes":         "panics on bad input; use urnet_parse_id",
	"MessagePoolGet":             "pool buffers must not cross the abi; use urnet_device_local_send_packet",
	"MessagePoolGetRaw":          "pool buffers must not cross the abi",
	"MessagePoolReturn":          "pool buffers must not cross the abi",
	"MessagePoolCheck":           "pool internal",
	"DecodeBase58":               "byte buffer result; manual export in exports_manual.go",
	"DecryptData":                "byte buffer result; manual export in exports_manual.go",
	"GenerateSharedSecret":       "byte buffer result; manual export in exports_manual.go",
	// Android's own sign-in with Google (sign_in_secret.go): windows and linux
	// sign in through the browser, whose attempt has its nonce
	"NewGoogleSignInNonce": "Android's own sign-in with Google (gomobile only)",
	// The result must keep the client settings derived from the memory target.
	"DefaultDeviceLocalSettingsWithMemoryTarget": "gomobile only because settings JSON omits the derived client profile",
	// a list whose name lacks the List suffix the pattern below matches
	"NewSidecarAuthFeatures": "list constructor: lists cross the abi as json arrays",
	// the apple apps' MetricKit payloads (exit_diagnostics_metrickit.go)
	"LogMetricKitDiagnosticPayload": "apple MetricKit payloads (gomobile only): no MetricKit on windows or linux",
	"LogMetricKitMetricPayload":     "apple MetricKit payloads (gomobile only): no MetricKit on windows or linux",
	// the macOS app provider handoff, see skipTypes
	"NewAppProvider":                     "macOS app provider handoff (gomobile only)",
	"NewClientLease":                     "macOS app provider handoff (gomobile only)",
	"AppProviderShouldRegisterLoginItem": "macOS app provider handoff (gomobile only)",
	"ImportClientIdentityJson":           "macOS app provider handoff (gomobile only)",
	"ExportClientIdentityJson":           "macOS app provider handoff (gomobile only)",
	// the apple apps' once per connect decision, see skipTypes
	"NewTunnelConnectOnce": "apple VPN status notifications (gomobile only)",
	// the phone apps' host of their own Sidecar, see skipTypes
	"NewSidecarAppHost":              "a phone app's host of its Sidecar (gomobile only)",
	"DefaultSidecarAppHostSettings":  "a phone app's host of its Sidecar (gomobile only)",
	"NewSidecarWakeNoticeList":       "a phone app's host of its Sidecar (gomobile only)",
	"NewSidecarAppPower":             "a phone app's host of its Sidecar (gomobile only)",
	"NewSidecarNotificationsAllowed": "a phone app's host of its Sidecar (gomobile only)",
	"NewSidecarGivenFolderCheck":     "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"NewSidecarGivenFolderFiles":     "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"NewSidecarGivenFolderFile":      "a folder of a phone that the person gives to their agents; see Sidecar.SetGivenFolderHost",
	"SidecarAppWindowBudgetMillis":   "a phone app's host of its Sidecar (gomobile only)",
	// a phone's own presence key, see skipTypes
	"NewSidecarPresenceKeyAnswer":              "a phone's own presence key (gomobile only)",
	"NewSidecarPresenceKeySigners":             "a phone's own presence key (gomobile only)",
	"NewSidecarPresenceKeySignersWithPasskeys": "a phone's own presence key or its passkey (gomobile only)",
	"PresenceAndroidOrigins":                   "the Android app's signing certificates (gomobile only)",
	// the api's own credential rejection rule, kept from the apps
	// (gomobile:noexport): an error parameter maps since ApiErrorKindFor
	"ConfirmedClientRefreshRejection": "the api's credential rejection rule (gomobile:noexport)",
	// for the tests that run a phone in a process of its own, never for an app
	"SetPhoneRuntimeForTesting": "test only (left out of the apps by its build tag)",
}

var skipFuncPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^Testing_`),
	// list constructors: lists cross the abi as json arrays
	regexp.MustCompile(`^New[A-Za-z0-9]*List$`),
}

var skipMethods = map[string]string{
	"SidecarFiles.AttachEditorWithHost": "DESIGN-COMPUTE §39.19 platform picker, installed by native apps",
	"Sidecar.SetFileHost":               "DESIGN-COMPUTE §39.19 platform picker, installed by native apps",
	"SidecarDaemon.SetStarter":          "the sandboxed macOS app's start of ur (gomobile only): windows and linux apps start it themselves",
	// A JSON copy cannot carry the SDK's private comparison evidence.
	"SidecarApprovals.DecideDelivery": "private approval evidence stays on the issued SDK item; use urnet_sidecar_approvals_review_delivery",
	// the apple apps' MetricKit payloads (crash_reports.go): the store's
	// other methods and its prompt are in the c abi for the other apps
	"CrashReportStore.AddMetricKitDiagnosticPayload": "apple MetricKit payloads (gomobile only): no MetricKit on windows or linux",
	"Device.Dial":                                    "manual export urnet_device_dial",
	"Device.DialContext":                             "manual export urnet_device_dial",
	"Device.DialTls":                                 "manual export urnet_device_dial_tls",
	"Device.DialTlsContext":                          "manual export urnet_device_dial_tls",
	"DeviceLocal.Ctx":                                "go context does not cross the abi",
	"DeviceRemote.Ctx":                               "go context does not cross the abi",
	"DeviceRemote.OpenSubprotocolContext":            "Go/JS RPC session; native bindings use DeviceLocal subprotocol methods",
	"DeviceLocal.SetUpgradeMuxSettings":              "connect internal type (macOS parity: ignored)",
	"DeviceLocal.SetClientSecurityPolicyGenerator":   "func param (macOS parity: ignored)",
	"DeviceLocal.SetProviderSecurityPolicyGenerator": "func param (macOS parity: ignored)",
	"DeviceLocal.AddReceivePacketCallback":           "func param (macOS parity: ignored); use urnet_device_local_add_receive_packet",
	"DeviceLocal.SendPacketNoCopy":                   "pool ownership does not cross the abi; use urnet_device_local_send_packet",
	"DeviceLocal.SendPacketsNoCopy":                  "pool ownership does not cross the abi; use urnet_device_local_send_packet_batch",
	"DeviceLocal.SendNativePacketsNoCopy":            "pool ownership does not cross the abi; use urnet_device_local_send_packet_batch",
	"DeviceLocal.NoteUserActivity":                   "Go-only host activity signal (the proxy service's hosted devices)",
	"DeviceLocal.MapTunnelNatAddresses":              "Go-only host tun mapping for the tunnel nat (the proxy service's hosted devices)",
	"PacketBatch.Get":                                "manual export urnet_packet_batch_get",
	"WebsocketDeviceRpcDialer.Dial":                  "net.Conn internal; used by DeviceRemote internally",
	"WebsocketDeviceRpcListener.Accept":              "net.Conn internal; used by DeviceLocal internally",
	// sdk.Sidecar's Go-only members (sidecar §18.5): a Go embedder's, as gomobile's mobileSidecarGoOnlyIds names them
	"Sidecar.Core":                 "Go only: the sidecar package's own Sidecar (sidecar §18.5)",
	"Sidecar.CloseAndWait":         "go context does not cross the abi; use urnet_sidecar_close",
	"SidecarSockets.ListenContext": "Go only: a net.Listener for a Go embedder's own server (sidecar §18.5)",
	"DeviceLocal.NewBridgeLink":    "Go only: §17.10's BridgeHost, which the device's own bridge calls in process",
	// The app's compute hosts (DESIGN-COMPUTE §15.3), which the iOS, macOS and Android apps (gomobile) and the js leg
	// implement. The desktop apps this abi serves run local inference and the classifier in ur daemon's engine
	// process (§6.5, §27.5), and take connect's callback on a loopback port, the daemon's or the sdk's own (§25.5),
	// so they set no host; a local Sidecar here sees none and refuses, as sidecar_compute_host.go says. Each host
	// has methods that answer a result and an error, which no c callback here carries.
	"Sidecar.SetConnectHost":          "the iOS and Android apps' browser seam; desktops take connect's callback on a loopback port (DESIGN-COMPUTE §25.5)",
	"Sidecar.SetLocalInferenceHost":   "the iOS, macOS and Android apps' LiteRT-LM; desktops run ur daemon's engine process (DESIGN-COMPUTE §6.5)",
	"Sidecar.SetSafetyClassifierHost": "the iOS, macOS and Android apps' ONNX Runtime; desktops run ur daemon's engine process (DESIGN-COMPUTE §27.5)",
	// a phone's folders have no path: on a computer an agent has the folders of its session by theirs
	"Sidecar.SetGivenFolderHost":             "a phone's folder picker for the agents' folders; a computer's are named by path (DESIGN-COMPUTE §16.3)",
	"Sidecar.OpenGivenFoldersViewController": "a phone's Settings > Agents > Folders on this phone, see Sidecar.SetGivenFolderHost",
	// a Go app's engine: the phones', the Macs' and ur.io's is a web engine of the app's, and a desktop's is ur's own
	"Sidecar.SetGoAppEngineHost":             "the iOS, macOS and Android apps' web engines; Windows and Linux run Go apps in the core's own engine (DESIGN-COMPUTE §58.4)",
	"Sidecar.SetGoAppEngineHostWithDownload": "the Android app's from F-Droid and our own page, which downloads the Go compiler; Windows and Linux carry it (DESIGN-COMPUTE §58.3)",
	"Sidecar.GoToolchainPackPath":            "where the Android app's web engine reads the downloaded Go compiler; Windows and Linux carry it (DESIGN-COMPUTE §58.3)",
	// The storage hosts' seams (sidecar §18.7's storage hosts): a phone's folder picker and its island's OS backup,
	// whose answers no c callback carries; a desktop app reaches its daemon's folders by path and holds no island.
	"Sidecar.SetStorageFolders":    "a phone's folder picker, before its store is open too; desktops name a folder by path (sidecar §18.7's storage hosts)",
	"SidecarStorage.SetFolders":    "a phone's folder picker; desktops name a folder by path (sidecar §18.7's storage hosts)",
	"SidecarStorage.SetBackupHost": "a phone's OS backup of its island; desktops hold no island in an app's backup (sidecar §18.7's storage hosts)",
	// the cloud wizard's hardware key (D-SDK-39): a desktop's ur daemon keeps each stack's key in its own keychain
	"SidecarCloudSetup.SetCloudKeyHost": "the iOS and Android apps' Secure Enclave or StrongBox key; desktops keep each stack's key in ur daemon's keychain (DESIGN-COMPUTE §11.3)",

	// byte results cross via the buffer-out pattern, see exports_manual.go
	"DeviceLocal.GetClientKeySeed":                           "manual export urnet_device_local_get_client_key_seed",
	"DeviceLocal.GetProvideTlsCertificatePem":                "manual export urnet_device_local_get_provide_tls_certificate_pem",
	"DeviceLocal.GetProvideTlsPrivateKeyPem":                 "manual export urnet_device_local_get_provide_tls_private_key_pem",
	"DeviceLocal.GetExtenderKeySeed":                         "manual export urnet_device_local_get_extender_key_seed",
	"DeviceLocalKeyMaterial.GetClientKeySeed":                "manual export urnet_device_local_key_material_get_client_key_seed",
	"DeviceLocalKeyMaterial.GetProvideTlsCertificatePem":     "manual export urnet_device_local_key_material_get_provide_tls_certificate_pem",
	"DeviceLocalKeyMaterial.GetProvideTlsPrivateKeyPem":      "manual export urnet_device_local_key_material_get_provide_tls_private_key_pem",
	"DeviceLocalKeyMaterial.GetExtenderKeySeed":              "manual export urnet_device_local_key_material_get_extender_key_seed",
	"RenderIdenticonPng":                                     "manual export urnet_render_identicon_png",
	"Device.GetPublicIdentityKey":                            "manual export urnet_device_get_public_identity_key",
	"PostQuantumIdentityViewController.GetPublicIdentityKey": "device-level key; manual export urnet_device_get_public_identity_key",
	"FileEditorViewController.GetFile":                       "manual export urnet_file_editor_view_controller_get_file",
	"FileEditorViewController.GetPicture":                    "manual export urnet_file_editor_view_controller_get_picture",
	"PostQuantumIdentityViewController.GetIdenticonPng":      "manual export urnet_post_quantum_identity_view_controller_get_identicon_png",

	// the hotspot package attaches its proxy in go; a desktop device process
	// starts one with the manual export
	"DeviceLocal.SetHotspotProxy":    "the hotspot package attaches its proxy; manual export urnet_device_local_start_hotspot_proxy",
	"DeviceLocal.RemoveHotspotProxy": "the hotspot package detaches its proxy as it closes",
}

// symbols that only exist on unix-like targets (see device_local_ioloop.go)
var unixOnlySymbols = map[string]bool{
	"IoLoop":             true,
	"NewIoLoop":          true,
	"IoLoopDoneCallback": true,
}

// What an export whose result is an error id answers when the call could not
// run: an unknown handle, json that does not decode, or a recovered panic.
// NULL would be wrong there: the c++ wrapper takes it as "", which every
// caller reads as success. It is one id for every family of ids, so an app
// maps it like any id it does not know, to a generic message.
const errorIdInternal = "internal_error"

// c names reserved by hand-written exports in the cgo package
var reservedCNames = map[string]bool{
	"urnet_version":                 true,
	"urnet_abi_version":             true,
	"urnet_free_string":             true,
	"urnet_copy_string":             true,
	"urnet_release":                 true,
	"urnet_live_handle_count":       true,
	"urnet_unreadable_answer_error": true,
}

func main() {
	g, err := load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load: %v\n", err)
		os.Exit(1)
	}
	if err := g.run(); err != nil {
		fmt.Fprintf(os.Stderr, "generate: %v\n", err)
		os.Exit(1)
	}
}

type gen struct {
	pkg   *types.Package
	scope *types.Scope
	// Hand-written //export directives are inputs beside the generated files.
	// Tests can emit into a temporary working directory while retaining this
	// production source directory.
	sourceDirectory string

	errorType  types.Type
	deviceType *types.Named

	// callback interfaces referenced by emitted functions
	callbacks map[string]*types.Named
	// the interface each callback typedef is made for: a second of one name would be a header that doesn't compile
	callbackTypedefs map[string]string
	// data types referenced by emitted functions (for the header reference docs)
	dataTypes map[string]*types.Named
	// tags per data type struct
	// c function name -> description, for collision checks and the def file
	cNames map[string]string

	exports   []*export
	skipped   []skipRecord
	constants []constRecord
	usedUnix  bool
	// concrete behavioral types that implement the Device interface
	deviceDerived map[string]bool
}

type export struct {
	cName    string
	unixOnly bool
	goCode   string
	cDecl    string
	group    string
	sig      *exportSig
}

// exportSig is the structured form of an emitted function, for the hpp emitter
type exportSig struct {
	recvName string // behavioral type name, or "" for package functions
	goName   string
	params   []paramInfo
	result   *typeInfo
	hasError bool
	// the string result is an error id (see errorIdResult)
	errorId bool
}

type paramInfo struct {
	name string
	info typeInfo
	cb   *callbackInfo // set when info.kind == kindCallback
}

type skipRecord struct {
	symbol string
	reason string
}

type constRecord struct {
	goName  string
	cName   string
	literal string // c literal (also valid c++)
}

// Load the exported sdk types used by classification and emission.
func load() (*gen, error) {
	return loadWithConfig(packages.Config{})
}

// Resolve current export files with module replacements and build settings.
// The toolchain importer decodes its own format without source-checking the
// dependency graph or relying on the x/tools export-format version ceiling.
func loadWithConfig(config packages.Config) (*gen, error) {
	config.Mode = packages.NeedName | packages.NeedImports | packages.NeedDeps | packages.NeedExportFile
	pkgs, err := packages.Load(&config, sdkPath)
	if err != nil {
		return nil, err
	}
	if packages.PrintErrors(pkgs) > 0 {
		return nil, fmt.Errorf("package load errors")
	}
	if len(pkgs) != 1 {
		return nil, fmt.Errorf("expected one package, got %d", len(pkgs))
	}
	pkg, err := importGeneratorPackage(pkgs[0], config.Fset)
	if err != nil {
		return nil, err
	}
	g := &gen{
		pkg:              pkg,
		scope:            pkg.Scope(),
		sourceDirectory:  ".",
		errorType:        types.Universe.Lookup("error").Type(),
		callbacks:        map[string]*types.Named{},
		callbackTypedefs: map[string]string{},
		dataTypes:        map[string]*types.Named{},
		cNames:           map[string]string{},
		deviceDerived:    map[string]bool{},
	}
	if obj := g.scope.Lookup("Device"); obj != nil {
		if named, ok := types.Unalias(obj.Type()).(*types.Named); ok {
			g.deviceType = named
		}
	}
	g.controllersAreHandles()
	return g, nil
}

// Every exported struct named …ViewController with exported methods is a handle, also one that behavioralTypes doesn't
// name: as data it would be an empty record in the C interface, and a page that no app can open.
func (g *gen) controllersAreHandles() {
	for _, name := range g.scope.Names() {
		object, ok := g.scope.Lookup(name).(*types.TypeName)
		if !ok || !object.Exported() || !strings.HasSuffix(name, "ViewController") {
			continue
		}
		if _, ok := object.Type().Underlying().(*types.Struct); !ok {
			continue
		}
		methods := types.NewMethodSet(types.NewPointer(object.Type()))
		for i := range methods.Len() {
			if methods.At(i).Obj().Exported() {
				behavioralTypes[name] = true
				break
			}
		}
	}
}

// One importer preserves canonical type identity across the export graph.
// Missing, ambiguous or incompatible data fails closed; there is no source
// fallback. A decoder panic is an import error, never a partial type package.
func importGeneratorPackage(root *packages.Package, fileSet *token.FileSet) (pkg *types.Package, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			pkg = nil
			err = fmt.Errorf("import %q export data with %s: %v", root.PkgPath, runtime.Version(), failure)
		}
	}()

	exportFiles := map[string]string{}
	var metadataError error
	packages.Visit([]*packages.Package{root}, func(dependency *packages.Package) bool {
		if previous, ok := exportFiles[dependency.PkgPath]; ok && previous != dependency.ExportFile {
			metadataError = fmt.Errorf("conflicting export files for %q", dependency.PkgPath)
			return false
		}
		exportFiles[dependency.PkgPath] = dependency.ExportFile
		return true
	}, nil)
	if metadataError != nil {
		return nil, metadataError
	}
	if fileSet == nil {
		fileSet = token.NewFileSet()
	}
	typeImporter := importer.ForCompiler(fileSet, runtime.Compiler, func(importPath string) (io.ReadCloser, error) {
		exportFile := exportFiles[importPath]
		if exportFile == "" {
			return nil, fmt.Errorf("no export file for %q", importPath)
		}
		return os.Open(exportFile)
	})
	if typeImporter == nil {
		return nil, fmt.Errorf("unsupported export-data compiler %q", runtime.Compiler)
	}
	pkg, err = typeImporter.Import(root.PkgPath)
	if err != nil {
		return nil, fmt.Errorf("import %q export data with %s: %w", root.PkgPath, runtime.Version(), err)
	}
	return pkg, nil
}

func (g *gen) run() error {
	names := g.scope.Names()
	sort.Strings(names)

	for _, name := range names {
		obj := g.scope.Lookup(name)
		if !obj.Exported() {
			continue
		}
		switch obj := obj.(type) {
		case *types.Func:
			g.emitFunc(obj)
		case *types.TypeName:
			g.emitType(obj)
		case *types.Const:
			g.emitConst(obj)
		}
	}

	if err := g.write(); err != nil {
		return err
	}

	unmappable := 0
	for _, s := range g.skipped {
		if strings.HasPrefix(s.reason, "unmappable") {
			unmappable += 1
		}
	}
	fmt.Printf("✅ generated %d c functions, %d callback types, %d constants; skipped %d (%d unmappable) — see coverage_report.txt\n",
		len(g.exports), len(g.callbacks), len(g.constants), len(g.skipped), unmappable)
	return nil
}

// ---------------------------------------------------------------------------
// classification

type kind int

const (
	kindVoid kind = iota
	kindBool
	kindInt
	kindFloat64
	kindFloat32
	kindString
	kindId
	kindTime
	kindHandle
	kindJson
	kindBytes
	kindCallback
	kindError
	kindBad
)

type typeInfo struct {
	kind    kind
	t       types.Type
	named   *types.Named
	pointer bool
	reason  string
}

func bad(reason string) typeInfo {
	return typeInfo{kind: kindBad, reason: reason}
}

func (g *gen) classify(t types.Type) typeInfo {
	t = types.Unalias(t)

	if types.Identical(t, g.errorType) {
		return typeInfo{kind: kindError, t: t}
	}

	switch t := t.(type) {
	case *types.Basic:
		return g.classifyBasic(t, t)
	case *types.Pointer:
		elem := types.Unalias(t.Elem())
		named, ok := elem.(*types.Named)
		if !ok {
			return bad(fmt.Sprintf("pointer to %s", elem.String()))
		}
		return g.classifyNamed(named, t, true)
	case *types.Named:
		return g.classifyNamed(t, t, false)
	case *types.Slice:
		elem := types.Unalias(t.Elem())
		if basic, ok := elem.(*types.Basic); ok && basic.Kind() == types.Uint8 {
			return typeInfo{kind: kindBytes, t: t}
		}
		if info := g.jsonable(elem); info.kind == kindBad {
			return bad(fmt.Sprintf("slice of %s: %s", elem.String(), info.reason))
		}
		return typeInfo{kind: kindJson, t: t}
	case *types.Map:
		return typeInfo{kind: kindJson, t: t}
	case *types.Signature:
		return bad("func type")
	case *types.Interface:
		return bad("anonymous interface")
	}
	return bad(t.String())
}

func (g *gen) classifyBasic(basic *types.Basic, original types.Type) typeInfo {
	switch basic.Kind() {
	case types.Bool:
		return typeInfo{kind: kindBool, t: original}
	case types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
		types.Uint, types.Uint16, types.Uint32, types.Uint64:
		return typeInfo{kind: kindInt, t: original}
	case types.Float64:
		return typeInfo{kind: kindFloat64, t: original}
	case types.Float32:
		return typeInfo{kind: kindFloat32, t: original}
	case types.String:
		return typeInfo{kind: kindString, t: original}
	}
	return bad(fmt.Sprintf("basic %s", basic.String()))
}

func (g *gen) classifyNamed(named *types.Named, original types.Type, pointer bool) typeInfo {
	name := named.Obj().Name()
	if named.Obj().Pkg() == nil {
		return bad(fmt.Sprintf("universe type %s", name))
	}
	if named.Obj().Pkg().Path() != sdkPath {
		return bad(fmt.Sprintf("external type %s", types.TypeString(named, nil)))
	}
	if !named.Obj().Exported() {
		return bad(fmt.Sprintf("unexported type %s", name))
	}

	if name == "Id" && pointer {
		return typeInfo{kind: kindId, t: original, named: named, pointer: pointer}
	}
	if name == "Time" && pointer {
		return typeInfo{kind: kindTime, t: original, named: named, pointer: pointer}
	}
	if reason, ok := g.typeSkipReason(name); ok {
		return bad(fmt.Sprintf("skipped type %s (%s)", name, reason))
	}
	if behavioralTypes[name] {
		return typeInfo{kind: kindHandle, t: original, named: named, pointer: pointer}
	}
	if _, ok := named.Underlying().(*types.Interface); ok {
		// non-behavioral sdk interface: implemented by the app, crosses as c callbacks
		return typeInfo{kind: kindCallback, t: original, named: named, pointer: pointer}
	}
	if basic, ok := named.Underlying().(*types.Basic); ok {
		return g.classifyBasic(basic, original)
	}
	if _, ok := named.Underlying().(*types.Struct); ok {
		return typeInfo{kind: kindJson, t: original, named: named, pointer: pointer}
	}
	if info := g.classify(named.Underlying()); info.kind != kindBad {
		return info
	}
	return bad(fmt.Sprintf("type %s (%s)", name, named.Underlying().String()))
}

// jsonable reports whether a type can round trip as json
func (g *gen) jsonable(t types.Type) typeInfo {
	info := g.classify(t)
	switch info.kind {
	case kindHandle, kindCallback, kindBytes, kindError, kindBad:
		if info.kind != kindBad {
			return bad(info.t.String())
		}
		return info
	}
	return info
}

func (g *gen) typeSkipReason(name string) (string, bool) {
	if reason, ok := skipTypes[name]; ok {
		return reason, true
	}
	if keepTypes[name] {
		return "", false
	}
	for _, p := range skipTypePatterns {
		if p.MatchString(name) {
			return "rpc gob internal (macOS parity: ignored)", true
		}
	}
	return "", false
}

// ---------------------------------------------------------------------------
// emission

func (g *gen) emitConst(obj *types.Const) {
	if obj.Name() == "Version" {
		// crosses via urnet_version(), which returns the linker-set value
		g.skip("Version", "crosses via urnet_version()")
		return
	}
	if _, ok := obj.Type().(*types.Basic); !ok {
		// typed constants (aliases to basic) are fine; others are not expected
		if _, ok := types.Unalias(obj.Type()).(*types.Basic); !ok {
			basicUnderlying := false
			if named, ok := types.Unalias(obj.Type()).(*types.Named); ok {
				_, basicUnderlying = named.Underlying().(*types.Basic)
			}
			if !basicUnderlying {
				g.skip(obj.Name(), "unmappable: non-basic constant")
				return
			}
		}
	}
	name := "URNET_" + strings.ToUpper(snake(obj.Name()))
	if name == "URNET_ERROR_ID_INTERNAL" {
		fmt.Fprintf(os.Stderr, "c name collision with core define: %s\n", name)
		os.Exit(1)
	}
	val := obj.Val()
	switch val.Kind() {
	case constant.Int:
		g.constants = append(g.constants, constRecord{obj.Name(), name, val.ExactString()})
	case constant.String:
		g.constants = append(g.constants, constRecord{obj.Name(), name, val.ExactString()})
	case constant.Float:
		f, _ := constant.Float64Val(val)
		g.constants = append(g.constants, constRecord{obj.Name(), name, fmt.Sprintf("%g", f)})
	default:
		g.skip(obj.Name(), "unmappable: constant kind")
	}
}

func (g *gen) emitFunc(obj *types.Func) {
	name := obj.Name()
	if reason, ok := skipFuncs[name]; ok {
		g.skip(name, "skipped: "+reason)
		return
	}
	for _, p := range skipFuncPatterns {
		if p.MatchString(name) {
			g.skip(name, "skipped: pattern "+p.String())
			return
		}
	}
	cName := "urnet_" + snake(name)
	g.emitCallable(cName, name, nil, "", obj, "functions")
}

func (g *gen) emitType(obj *types.TypeName) {
	name := obj.Name()
	if reason, ok := g.typeSkipReason(name); ok {
		g.skip(name, "skipped: "+reason)
		return
	}
	named, ok := types.Unalias(obj.Type()).(*types.Named)
	if !ok {
		// plain aliases (ByteCount, LocationType, ...) need no exports
		g.skip(name, "alias: crosses as its underlying c type")
		return
	}
	if !behavioralTypes[name] {
		// data and callback types generate no direct exports;
		// they are emitted on demand from function signatures
		info := g.classifyNamed(named, named, true)
		switch info.kind {
		case kindJson:
			g.skip(name, "data: crosses as json")
		case kindCallback:
			g.skip(name, "callback interface: crosses as c function pointer")
		case kindId:
			g.skip(name, "crosses as uuid string")
		case kindTime:
			g.skip(name, "crosses as unix epoch milliseconds")
		default:
			g.skip(name, "no exports")
		}
		return
	}

	// behavioral: export the exported method set of *T (or the interface method set)
	var methodSet *types.MethodSet
	var recvInfo typeInfo
	if _, isInterface := named.Underlying().(*types.Interface); isInterface {
		methodSet = types.NewMethodSet(named)
		recvInfo = typeInfo{kind: kindHandle, t: named, named: named}
	} else {
		ptr := types.NewPointer(named)
		methodSet = types.NewMethodSet(ptr)
		recvInfo = typeInfo{kind: kindHandle, t: ptr, named: named, pointer: true}
	}

	// methods identical to the Device interface are only emitted once, on Device
	var deviceIface *types.Interface
	if g.deviceType != nil && name != "Device" {
		if iface, ok := g.deviceType.Underlying().(*types.Interface); ok {
			var target types.Type = named
			if _, isIface := named.Underlying().(*types.Interface); !isIface {
				target = types.NewPointer(named)
			}
			if types.Implements(target, iface) {
				deviceIface = iface
				g.deviceDerived[name] = true
			}
		}
	}

	for i := 0; i < methodSet.Len(); i += 1 {
		sel := methodSet.At(i)
		m := sel.Obj().(*types.Func)
		if !m.Exported() {
			continue
		}
		qualified := name + "." + m.Name()
		if reason, ok := skipMethods[qualified]; ok {
			g.skip(qualified, "skipped: "+reason)
			continue
		}
		if deviceIface != nil {
			if dm := lookupIfaceMethod(deviceIface, m.Name()); dm != nil {
				if types.Identical(dm.Type(), sel.Type()) {
					if reason, ok := skipMethods["Device."+m.Name()]; ok {
						g.skip(qualified, "device interface method: "+reason)
					} else {
						g.skip(qualified, "device interface method: use urnet_device_"+snake(m.Name()))
					}
					continue
				}
			}
		}
		cName := "urnet_" + snake(name) + "_" + snake(m.Name())
		// The existing urnet_sidecar_harness_runs is SidecarHarness.Runs(filterJson),
		// the storage view. Preserve its signature when adding the session handle.
		if qualified == "Sidecar.HarnessRuns" {
			cName = "urnet_sidecar_get_harness_runs"
		}
		g.emitCallable(cName, qualified, &recvInfo, name, m, name)
	}
}

func lookupIfaceMethod(iface *types.Interface, name string) *types.Func {
	for i := 0; i < iface.NumMethods(); i += 1 {
		if iface.Method(i).Name() == name {
			return iface.Method(i)
		}
	}
	return nil
}

// emitCallable generates one c function wrapping a package func or method
func (g *gen) emitCallable(cName string, symbol string, recv *typeInfo, recvName string, fn *types.Func, group string) {
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		g.skip(symbol, "unmappable: not a signature")
		return
	}
	if recv == nil {
		// for methods the receiver comes from the method set (sig.Recv is set); for
		// package funcs there is none
		sig = fn.Type().(*types.Signature)
	}
	if sig.Variadic() {
		g.skip(symbol, "unmappable: variadic")
		return
	}
	if sig.TypeParams() != nil && sig.TypeParams().Len() > 0 {
		g.skip(symbol, "unmappable: generic")
		return
	}

	unixOnly := unixOnlySymbols[strings.Split(symbol, ".")[0]] || unixOnlySymbols[recvName]

	var goParams []string // go wrapper parameter declarations
	var cParams []string  // c declaration parameters
	var convert []string  // conversion statements
	var callArgs []string // arguments to the sdk call
	var sigParams []paramInfo
	// whether a listener's calls are counted, so its subscription can say when the last one returned
	tracked := false

	fail := func(reason string) {
		g.skip(symbol, "unmappable: "+reason)
	}

	// results first, to know the zero return for early exits
	results := sig.Results()
	var resultInfo *typeInfo
	hasError := false
	if results.Len() > 0 {
		last := g.classify(results.At(results.Len() - 1).Type())
		if last.kind == kindError {
			hasError = true
		}
		nonError := results.Len()
		if hasError {
			nonError -= 1
		}
		if nonError > 1 {
			fail("multiple results")
			return
		}
		for i := 0; i < nonError; i += 1 {
			info := g.classify(results.At(i).Type())
			if info.kind == kindBad {
				fail("result: " + info.reason)
				return
			}
			if info.kind == kindError || info.kind == kindCallback || info.kind == kindBytes {
				fail("result: " + info.t.String())
				return
			}
			resultInfo = &info
		}
	}

	cRet, goRet, zeroRet := g.returnForms(resultInfo, hasError)
	// an error id is "" on success, so every exit where the call cannot run
	// answers errorIdInternal, and the result is named for the panic guard
	errorId := errorIdResult(sig)
	if errorId {
		goRet = " (errorId *C.char)"
		zeroRet = " cString(errorIdInternal)"
	}

	if recv != nil {
		goParams = append(goParams, "self C.uint64_t")
		cParams = append(cParams, "uint64_t self")
		convert = append(convert,
			fmt.Sprintf("\tself_, ok := resolveHandle[%s](uint64(self), %q)", g.goType(recv.t), cName),
			"\tif !ok {",
			"\t\treturn"+zeroRet,
			"\t}",
		)
	}

	params := sig.Params()
	for i := 0; i < params.Len(); i += 1 {
		p := params.At(i)
		pName := paramName(p, i)
		info := g.classify(p.Type())
		var cbForParam *callbackInfo
		switch info.kind {
		case kindBad:
			fail(fmt.Sprintf("param %s: %s", pName, info.reason))
			return
		case kindError:
			// an error crosses as the text the abi handed it out with (a
			// callback's error or an out_error), which goError resolves back
			// to the Go error it was, so the sdk reads its type (errors.go)
			goParams = append(goParams, pName+" *C.char")
			cParams = append(cParams, "const char* "+snake(pName))
			callArgs = append(callArgs, "goError("+pName+")")
		case kindBool:
			goParams = append(goParams, pName+" C.bool")
			cParams = append(cParams, "bool "+snake(pName))
			callArgs = append(callArgs, g.convertPrimitive(p.Type(), "bool("+pName+")"))
		case kindInt:
			goParams = append(goParams, pName+" C.int64_t")
			cParams = append(cParams, "int64_t "+snake(pName))
			callArgs = append(callArgs, g.convertPrimitive(p.Type(), "int64("+pName+")"))
		case kindFloat64:
			goParams = append(goParams, pName+" C.double")
			cParams = append(cParams, "double "+snake(pName))
			callArgs = append(callArgs, g.convertPrimitive(p.Type(), "float64("+pName+")"))
		case kindFloat32:
			goParams = append(goParams, pName+" C.float")
			cParams = append(cParams, "float "+snake(pName))
			callArgs = append(callArgs, g.convertPrimitive(p.Type(), "float32("+pName+")"))
		case kindString:
			goParams = append(goParams, pName+" *C.char")
			cParams = append(cParams, "const char* "+snake(pName))
			callArgs = append(callArgs, g.convertPrimitive(p.Type(), "goString("+pName+")"))
		case kindId:
			goParams = append(goParams, pName+" *C.char")
			cParams = append(cParams, "const char* "+snake(pName))
			callArgs = append(callArgs, fmt.Sprintf("goId(%s, %q)", pName, cName))
		case kindTime:
			goParams = append(goParams, pName+" C.int64_t")
			cParams = append(cParams, "int64_t "+snake(pName))
			callArgs = append(callArgs, "goTime("+pName+")")
		case kindHandle:
			goParams = append(goParams, pName+" C.uint64_t")
			cParams = append(cParams, "uint64_t "+snake(pName))
			// a zero handle at an argument position is the abi's "no object"
			// and becomes a nil Go argument, mirroring how null json and null
			// callback params pass through as nil. Only a nonzero id goes
			// through resolveHandle (which now answers ok=false for zero, see
			// handles.go), so a stale id is a clean no-op return while
			// nil-object argument semantics keep working — e.g.
			// SetActiveNetworkSpace(nil) clears the active space and
			// LocalState.SetDeviceLocalKeyMaterial(nil) removes the stored
			// key material.
			convert = append(convert,
				fmt.Sprintf("\tvar %s_ %s", pName, g.goType(info.t)),
				fmt.Sprintf("\tif %s != 0 {", pName),
				"\t\tvar ok bool",
				fmt.Sprintf("\t\t%s_, ok = resolveHandle[%s](uint64(%s), %q)", pName, g.goType(info.t), pName, cName),
				"\t\tif !ok {",
				"\t\t\treturn"+zeroRet,
				"\t\t}",
				"\t}",
			)
			callArgs = append(callArgs, pName+"_")
		case kindJson:
			goParams = append(goParams, pName+" *C.char")
			cParams = append(cParams, "const char* "+snake(pName)+"_json")
			defaultsFunc := ""
			if info.named != nil {
				defaultsFunc = jsonParamDefaults[info.named.Obj().Name()]
			}
			if info.pointer && defaultsFunc != "" {
				convert = append(convert,
					fmt.Sprintf("\t%s_ := sdk.%s()", pName, defaultsFunc),
					fmt.Sprintf("\tif !goJson(%s, %s_, %q) {", pName, pName, cName),
					"\t\treturn"+zeroRet,
					"\t}",
				)
			} else if info.pointer {
				convert = append(convert,
					fmt.Sprintf("\tvar %s_ %s", pName, g.goType(info.t)),
					fmt.Sprintf("\tif %s != nil {", pName),
					fmt.Sprintf("\t\t%s_ = &%s{}", pName, g.goType(info.named)),
					fmt.Sprintf("\t\tif !goJson(%s, %s_, %q) {", pName, pName, cName),
					"\t\t\treturn"+zeroRet,
					"\t\t}",
					"\t}",
				)
			} else {
				convert = append(convert,
					fmt.Sprintf("\tvar %s_ %s", pName, g.goType(info.t)),
					fmt.Sprintf("\tif !goJson(%s, &%s_, %q) {", pName, pName, cName),
					"\t\treturn"+zeroRet,
					"\t}",
				)
			}
			callArgs = append(callArgs, pName+"_")
			g.recordDataType(info.t)
		case kindBytes:
			goParams = append(goParams, pName+" *C.uint8_t", pName+"_len C.int32_t")
			cParams = append(cParams, "const uint8_t* "+snake(pName), "int32_t "+snake(pName)+"_len")
			callArgs = append(callArgs, fmt.Sprintf("goBytes(%s, %s_len)", pName, pName))
		case kindCallback:
			cbInfo, err := g.callback(info.named)
			if err != nil {
				fail(fmt.Sprintf("param %s: %v", pName, err))
				return
			}
			cbForParam = cbInfo
			var fields []string
			for _, m := range cbInfo.methods {
				goParams = append(goParams, fmt.Sprintf("%s_%s C.%s", pName, snake(m.name), m.typedefName))
				cParams = append(cParams, fmt.Sprintf("%s %s_%s", m.typedefName, snake(pName), snake(m.name)))
				fields = append(fields, fmt.Sprintf("%s: %s_%s", m.fieldName, pName, snake(m.name)))
			}
			goParams = append(goParams, pName+"_user_data unsafe.Pointer")
			cParams = append(cParams, "void* "+snake(pName)+"_user_data")
			fields = append(fields, "userData: "+pName+"_user_data")
			if returnsSub(sig) {
				if !tracked {
					convert = append(convert, "\tcalls := &listenerCalls{}")
				}
				tracked = true
				fields = append(fields, "calls: calls")
			}
			primary := cbInfo.methods[0]
			convert = append(convert,
				fmt.Sprintf("\tvar %s_ %s", pName, g.goType(info.named)),
				fmt.Sprintf("\tif %s_%s != nil {", pName, snake(primary.name)),
				fmt.Sprintf("\t\t%s_ = &%s{%s}", pName, cbInfo.adapterName, strings.Join(fields, ", ")),
				"\t}",
			)
			callArgs = append(callArgs, pName+"_")
		default:
			fail(fmt.Sprintf("param %s: unhandled kind", pName))
			return
		}
		sigParams = append(sigParams, paramInfo{name: pName, info: info, cb: cbForParam})
	}

	if hasError {
		goParams = append(goParams, "outError **C.char")
		cParams = append(cParams, "char** out_error")
	}

	// build the call
	var call string
	if recv != nil {
		call = fmt.Sprintf("self_.%s(%s)", fn.Name(), strings.Join(callArgs, ", "))
	} else {
		call = fmt.Sprintf("sdk.%s(%s)", fn.Name(), strings.Join(callArgs, ", "))
	}

	var body []string
	if errorId {
		// cgoGuard, answering errorIdInternal rather than the zero result
		body = append(body,
			"\tdefer func() {",
			"\t\tif r := recover(); r != nil {",
			fmt.Sprintf("\t\t\tcgoPanicked(%q, r)", cName),
			"\t\t\terrorId = cString(errorIdInternal)",
			"\t\t}",
			"\t}()",
		)
	} else {
		body = append(body, fmt.Sprintf("\tdefer cgoGuard(%q)", cName))
	}
	body = append(body, convert...)

	switch {
	case resultInfo == nil && !hasError:
		body = append(body, "\t"+call)
	case resultInfo == nil && hasError:
		body = append(body,
			"\terr := "+call,
			"\tif err != nil {",
			"\t\tsetErrorOut(outError, err)",
			"\t\treturn C.bool(false)",
			"\t}",
			"\treturn C.bool(true)",
		)
	default:
		if hasError {
			body = append(body,
				"\tr0, err := "+call,
				"\tif err != nil {",
				"\t\tsetErrorOut(outError, err)",
				"\t\treturn"+zeroRet,
				"\t}",
			)
		} else {
			body = append(body, "\tr0 := "+call)
		}
		if tracked {
			body = append(body, "\treturn C.uint64_t(newListenerHandle(r0, calls))")
		} else {
			body = append(body, g.resultReturn(*resultInfo, cName)...)
		}
	}

	// These subscriptions own native user data until admitted callbacks return.
	switch cName {
	case snTopStandingAddListenerCName:
		goParams = append(goParams, "release_user_data C.urnet_sn_top_standing_cb")
		cParams = append(cParams, "urnet_sn_top_standing_cb release_user_data")
		body = []string{
			fmt.Sprintf("\tdefer cgoGuard(%q)", cName),
			"\treturn cAddSnTopStandingListener(self, listener_standing_changed, listener_user_data, release_user_data)",
		}
	case sidecarConnectedAppsAddListenerCName:
		goParams = append(goParams, "release_user_data C.urnet_sidecar_connected_apps_cb")
		cParams = append(cParams, "urnet_sidecar_connected_apps_cb release_user_data")
		body = []string{
			fmt.Sprintf("\tdefer cgoGuard(%q)", cName),
			"\treturn cAddSidecarConnectedAppsListener(self, listener_on_connected_apps_changed, listener_user_data, release_user_data)",
		}
	case sidecarTlsSignInAddListenerCName:
		goParams = append(goParams, "release_user_data C.urnet_sidecar_tls_sign_in_cb")
		cParams = append(cParams, "urnet_sidecar_tls_sign_in_cb release_user_data")
		body = []string{
			fmt.Sprintf("\tdefer cgoGuard(%q)", cName),
			"\treturn cAddSidecarTlsSignInListener(self, listener_on_tls_sign_in_changed, listener_user_data, release_user_data)",
		}
	case sidecarHarnessWorkSubscribeCName:
		goParams = slices.Insert(goParams, len(goParams)-1, "release_user_data C."+sidecarHarnessWorkReleaseCallback)
		cParams = slices.Insert(cParams, len(cParams)-1, sidecarHarnessWorkReleaseCallback+" release_user_data")
		body = []string{
			fmt.Sprintf("\tdefer cgoGuard(%q)", cName),
			"\treturn cSubscribeSidecarHarnessWork(self, listener_on_work_state, listener_user_data, release_user_data, outError)",
		}
	}

	goCode := fmt.Sprintf("//export %s\nfunc %s(%s)%s {\n%s\n}\n",
		cName, cName, strings.Join(goParams, ", "), goRet, strings.Join(body, "\n"))
	cDecl := fmt.Sprintf("%s %s(%s);", cRet, cName, strings.Join(cParams, ", "))
	if len(cParams) == 0 {
		cDecl = fmt.Sprintf("%s %s(void);", cRet, cName)
	}

	if prev, exists := g.cNames[cName]; exists {
		fmt.Fprintf(os.Stderr, "c name collision: %s (%s and %s)\n", cName, prev, symbol)
		os.Exit(1)
	}
	if reservedCNames[cName] {
		fmt.Fprintf(os.Stderr, "c name collision with core export: %s\n", cName)
		os.Exit(1)
	}
	g.cNames[cName] = symbol
	if unixOnly {
		g.usedUnix = true
	}
	g.exports = append(g.exports, &export{
		cName:    cName,
		unixOnly: unixOnly,
		goCode:   goCode,
		cDecl:    cDecl,
		group:    group,
		sig: &exportSig{
			recvName: recvName,
			goName:   fn.Name(),
			params:   sigParams,
			result:   resultInfo,
			hasError: hasError,
			errorId:  errorId,
		},
	})
}

// Whether a function answers a subscription, which owns the listener it was given.
func returnsSub(sig *types.Signature) bool {
	if sig.Results().Len() == 0 {
		return false
	}
	named, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == sdkPath && named.Obj().Name() == "Sub"
}

// Reports whether a function's result is an error id: a lone string result
// named errorId, "" when the call succeeded and otherwise the id of the
// refusal (the sdk's VlessError* and ControlDohError* setters and checks).
// The name is the marker, declared where the function is, so a new function
// of the kind is mapped like its siblings without a list here.
func errorIdResult(sig *types.Signature) bool {
	results := sig.Results()
	if results.Len() != 1 || results.At(0).Name() != "errorId" {
		return false
	}
	basic, ok := types.Unalias(results.At(0).Type()).(*types.Basic)
	return ok && basic.Kind() == types.String
}

// the c and c++ header comment on a function whose result is an error id
const errorIdHeaderDoc = `/* error id: "" on success, else the refusal's id or URNET_ERROR_ID_INTERNAL */`

// returnForms computes the c return type, go return type, and the go zero return
func (g *gen) returnForms(resultInfo *typeInfo, hasError bool) (cRet string, goRet string, zeroRet string) {
	if resultInfo == nil {
		if hasError {
			return "bool", " C.bool", " C.bool(false)"
		}
		return "void", "", ""
	}
	switch resultInfo.kind {
	case kindBool:
		return "bool", " C.bool", " C.bool(false)"
	case kindInt:
		return "int64_t", " C.int64_t", " 0"
	case kindFloat64:
		return "double", " C.double", " 0"
	case kindFloat32:
		return "float", " C.float", " 0"
	case kindString, kindId, kindJson:
		return "char*", " *C.char", " nil"
	case kindTime:
		return "int64_t", " C.int64_t", " 0"
	case kindHandle:
		return "uint64_t", " C.uint64_t", " 0"
	}
	return "void", "", ""
}

func (g *gen) resultReturn(info typeInfo, cName string) []string {
	switch info.kind {
	case kindBool:
		return []string{"\treturn C.bool(r0)"}
	case kindInt:
		return []string{"\treturn C.int64_t(r0)"}
	case kindFloat64:
		return []string{"\treturn C.double(r0)"}
	case kindFloat32:
		return []string{"\treturn C.float(r0)"}
	case kindString:
		return []string{"\treturn cString(string(r0))"}
	case kindId:
		return []string{"\treturn cId(r0)"}
	case kindTime:
		return []string{"\treturn cTime(r0)"}
	case kindHandle:
		if info.pointer {
			return []string{
				"\tif r0 == nil {",
				"\t\treturn 0",
				"\t}",
				"\treturn C.uint64_t(newHandle(r0))",
			}
		}
		return []string{"\treturn C.uint64_t(newHandle(r0))"}
	case kindJson:
		g.recordDataType(info.t)
		if info.pointer {
			return []string{
				"\tif r0 == nil {",
				"\t\treturn nil",
				"\t}",
				fmt.Sprintf("\treturn cJson(r0, %q)", cName),
			}
		}
		return []string{fmt.Sprintf("\treturn cJson(r0, %q)", cName)}
	}
	return []string{"\treturn"}
}

func (g *gen) convertPrimitive(t types.Type, inner string) string {
	// named types with basic underlying need an explicit conversion
	unaliased := types.Unalias(t)
	if named, ok := unaliased.(*types.Named); ok {
		return fmt.Sprintf("%s(%s)", g.goType(named), inner)
	}
	if basic, ok := unaliased.(*types.Basic); ok {
		switch basic.Kind() {
		case types.Int64, types.Bool, types.Float64, types.Float32, types.String:
			return inner
		default:
			return fmt.Sprintf("%s(%s)", basic.String(), inner)
		}
	}
	return inner
}

func (g *gen) goType(t types.Type) string {
	return types.TypeString(t, func(p *types.Package) string {
		if p.Path() == sdkPath {
			return "sdk"
		}
		return p.Name()
	})
}

// ---------------------------------------------------------------------------
// callback interfaces

type callbackMethod struct {
	name        string
	fieldName   string
	typedefName string
	// c typedef and shim source
	typedef  string
	shimDecl string
	shimDef  string
	// go adapter method source
	adapter string
	// structured form for the hpp emitter
	params  []paramInfo
	result  *typeInfo
	cParams []string
}

type callbackInfo struct {
	ifaceName   string
	adapterName string
	unixOnly    bool
	methods     []*callbackMethod
}

var callbackCache = map[string]*callbackInfo{}

// The name a callback interface's c function pointers are made from: its own without the
// suffix. A listener beside a callback of the same name keeps its suffix, or both would be
// one c name with two signatures.
func (g *gen) callbackBase(name string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(name, "Listener"), "Callback")
	if base == "" || strings.HasSuffix(name, "Listener") && g.scope.Lookup(base+"Callback") != nil {
		return name
	}
	return base
}

func (g *gen) callback(named *types.Named) (*callbackInfo, error) {
	name := named.Obj().Name()
	if info, ok := callbackCache[name]; ok {
		return info, nil
	}
	iface, ok := named.Underlying().(*types.Interface)
	if !ok {
		return nil, fmt.Errorf("%s is not an interface", name)
	}

	base := g.callbackBase(name)

	info := &callbackInfo{
		ifaceName:   name,
		adapterName: "cAdapter" + name,
		unixOnly:    unixOnlySymbols[name],
	}

	for i := 0; i < iface.NumMethods(); i += 1 {
		m := iface.Method(i)
		if !m.Exported() {
			return nil, fmt.Errorf("%s has unexported method %s", name, m.Name())
		}
		sig := m.Type().(*types.Signature)
		if sig.Variadic() {
			return nil, fmt.Errorf("%s.%s is variadic", name, m.Name())
		}

		typedefName := "urnet_" + snake(base) + "_cb"
		if iface.NumMethods() > 1 {
			typedefName = "urnet_" + snake(base) + "_" + snake(m.Name()) + "_cb"
		}
		if other, ok := g.callbackTypedefs[typedefName]; ok && other != name {
			panic(fmt.Sprintf("%s and %s are both %s in C: rename one", other, name, typedefName))
		}
		g.callbackTypedefs[typedefName] = name

		cm := &callbackMethod{
			name:        m.Name(),
			fieldName:   "cb" + m.Name(),
			typedefName: typedefName,
		}

		var cParams []string       // typedef params after user_data
		var goShimArgs []string    // args passed to the shim from go
		var adapterParams []string // go adapter method params
		var pre []string           // adapter conversion statements
		var post []string          // adapter cleanup statements

		params := sig.Params()
		for j := 0; j < params.Len(); j += 1 {
			p := params.At(j)
			pName := paramName(p, j)
			pInfo := g.classify(p.Type())
			adapterParams = append(adapterParams, pName+" "+g.goType(p.Type()))
			cm.params = append(cm.params, paramInfo{name: pName, info: pInfo})
			switch pInfo.kind {
			case kindBool:
				cParams = append(cParams, "bool "+snake(pName))
				goShimArgs = append(goShimArgs, "C.bool(bool("+pName+"))")
			case kindInt:
				cParams = append(cParams, "int64_t "+snake(pName))
				goShimArgs = append(goShimArgs, "C.int64_t(int64("+pName+"))")
			case kindFloat64:
				cParams = append(cParams, "double "+snake(pName))
				goShimArgs = append(goShimArgs, "C.double(float64("+pName+"))")
			case kindFloat32:
				cParams = append(cParams, "float "+snake(pName))
				goShimArgs = append(goShimArgs, "C.float(float32("+pName+"))")
			case kindString:
				cParams = append(cParams, "const char* "+snake(pName))
				pre = append(pre, fmt.Sprintf("\t%s_ := cString(string(%s))", pName, pName))
				post = append(post, fmt.Sprintf("\tcStringFree(%s_)", pName))
				goShimArgs = append(goShimArgs, pName+"_")
			case kindId:
				cParams = append(cParams, "const char* "+snake(pName))
				pre = append(pre, fmt.Sprintf("\t%s_ := cId(%s)", pName, pName))
				post = append(post,
					fmt.Sprintf("\tif %s_ != nil {", pName),
					fmt.Sprintf("\t\tcStringFree(%s_)", pName),
					"\t}",
				)
				goShimArgs = append(goShimArgs, pName+"_")
			case kindTime:
				cParams = append(cParams, "int64_t "+snake(pName))
				goShimArgs = append(goShimArgs, "cTime("+pName+")")
			case kindHandle:
				// the c side owns the handle passed to the callback and must release it
				cParams = append(cParams, "uint64_t "+snake(pName))
				pre = append(pre, fmt.Sprintf("\t%s_ := C.uint64_t(newHandle(%s))", pName, pName))
				goShimArgs = append(goShimArgs, pName+"_")
			case kindJson:
				g.recordDataType(pInfo.t)
				cParams = append(cParams, "const char* "+snake(pName)+"_json")
				pre = append(pre, fmt.Sprintf("\t%s_ := cJson(%s, %q)", pName, pName, typedefName))
				post = append(post,
					fmt.Sprintf("\tif %s_ != nil {", pName),
					fmt.Sprintf("\t\tcStringFree(%s_)", pName),
					"\t}",
				)
				goShimArgs = append(goShimArgs, pName+"_")
			case kindBytes:
				cParams = append(cParams, "const uint8_t* "+snake(pName), "int32_t "+snake(pName)+"_len")
				pre = append(pre,
					fmt.Sprintf("\tvar %s_ *C.uint8_t", pName),
					fmt.Sprintf("\tif 0 < len(%s) {", pName),
					fmt.Sprintf("\t\t%s_ = (*C.uint8_t)(unsafe.Pointer(&%s[0]))", pName, pName),
					"\t}",
				)
				goShimArgs = append(goShimArgs, pName+"_", fmt.Sprintf("C.int32_t(len(%s))", pName))
			case kindError:
				cParams = append(cParams, "const char* "+snake(pName))
				// the text, kept with its error for an error parameter to
				// resolve (errors.go)
				pre = append(pre,
					fmt.Sprintf("\tvar %s_ *C.char", pName),
					fmt.Sprintf("\tif %s != nil {", pName),
					fmt.Sprintf("\t\t%s_ = cError(%s)", pName, pName),
					"\t}",
				)
				post = append(post,
					fmt.Sprintf("\tif %s_ != nil {", pName),
					fmt.Sprintf("\t\tcStringFree(%s_)", pName),
					"\t}",
				)
				goShimArgs = append(goShimArgs, pName+"_")
			default:
				return nil, fmt.Errorf("%s.%s param %s: %s", name, m.Name(), pName, pInfo.reason)
			}
		}

		// callback return value
		results := sig.Results()
		cRet := "void"
		adapterRet := ""
		invoke := fmt.Sprintf("C.urnet_invoke_%s(self.%s, self.userData%s)",
			strings.TrimSuffix(strings.TrimPrefix(typedefName, "urnet_"), "_cb"),
			cm.fieldName,
			prefixJoin(goShimArgs))
		var ret []string
		if results.Len() > 1 {
			return nil, fmt.Errorf("%s.%s: multiple results", name, m.Name())
		}
		if results.Len() == 1 {
			rInfo := g.classify(results.At(0).Type())
			cm.result = &rInfo
			switch rInfo.kind {
			case kindBool:
				cRet = "bool"
				adapterRet = " " + g.goType(results.At(0).Type())
				pre = append(pre, "\tr0_ := "+invoke)
				ret = append(ret, fmt.Sprintf("\treturn %s", g.convertPrimitive(results.At(0).Type(), "bool(r0_)")))
			case kindInt:
				cRet = "int64_t"
				adapterRet = " " + g.goType(results.At(0).Type())
				pre = append(pre, "\tr0_ := "+invoke)
				ret = append(ret, fmt.Sprintf("\treturn %s", g.convertPrimitive(results.At(0).Type(), "int64(r0_)")))
			case kindString:
				cRet = "char*"
				adapterRet = " " + g.goType(results.At(0).Type())
				pre = append(pre, "\tr0_ := "+invoke)
				ret = append(ret,
					"\tr0 := goString(r0_)",
					"\tif r0_ != nil {",
					"\t\turnet_free_string(r0_)",
					"\t}",
					fmt.Sprintf("\treturn %s", g.convertPrimitive(results.At(0).Type(), "r0")),
				)
			case kindJson:
				// an app's answer of a data type, such as a keystore's status
				// with its value (LocalStateSealer.GetSealKey): json in a
				// library-allocated copy, as a string result crosses, which go
				// decodes and frees. NULL, or json that does not decode, is
				// nil for a pointer and the zero value otherwise, which a
				// status-returning answer reads as its zero status, Failed.
				if rInfo.named == nil {
					return nil, fmt.Errorf("%s.%s: unsupported result %s", name, m.Name(), results.At(0).Type().String())
				}
				g.recordDataType(rInfo.t)
				cRet = "char*"
				adapterRet = " " + g.goType(results.At(0).Type())
				pre = append(pre, "\tr0_ := "+invoke)
				if rInfo.pointer {
					ret = append(ret,
						"\tif r0_ == nil {",
						"\t\treturn nil",
						"\t}",
						fmt.Sprintf("\tr0 := &%s{}", g.goType(rInfo.named)),
						fmt.Sprintf("\tok := goJson(r0_, r0, %q)", typedefName),
						"\turnet_free_string(r0_)",
						"\tif !ok {",
						"\t\treturn nil",
						"\t}",
						"\treturn r0",
					)
				} else {
					ret = append(ret,
						fmt.Sprintf("\tvar r0 %s", g.goType(rInfo.named)),
						"\tif r0_ == nil {",
						"\t\treturn r0",
						"\t}",
						fmt.Sprintf("\tok := goJson(r0_, &r0, %q)", typedefName),
						"\turnet_free_string(r0_)",
						"\tif !ok {",
						fmt.Sprintf("\t\treturn %s{}", g.goType(rInfo.named)),
						"\t}",
						"\treturn r0",
					)
				}
			default:
				return nil, fmt.Errorf("%s.%s: unsupported result %s", name, m.Name(), results.At(0).Type().String())
			}
		} else {
			pre = append(pre, "\t"+invoke)
		}

		shimName := strings.TrimSuffix(strings.TrimPrefix(typedefName, "urnet_"), "_cb")
		cParamsFull := append([]string{typedefName + " cb", "void* user_data"}, cParams...)
		cArgs := []string{"user_data"}
		for _, p := range cParams {
			parts := strings.Fields(p)
			cArgs = append(cArgs, parts[len(parts)-1])
		}

		cm.typedef = fmt.Sprintf("typedef %s (*%s)(void* user_data%s);", cRet, typedefName, prefixJoin(cParams))
		cm.shimDecl = fmt.Sprintf("%s urnet_invoke_%s(%s);", cRet, shimName, strings.Join(cParamsFull, ", "))
		returnKeyword := "return "
		// a host that gave no function for this method answers the zero value, which every adapter reads as no answer
		// (a nil string, a false, a 0 status: SidecarKeyStore's Failed), rather than the process ending in a call
		// through NULL, which no recover in the adapter can catch
		nullReturn := "return 0;"
		if cRet == "void" {
			returnKeyword = ""
			nullReturn = "return;"
		}
		cm.shimDef = fmt.Sprintf("%s urnet_invoke_%s(%s) {\n\tif (cb == 0) {\n\t\t%s\n\t}\n\t%scb(%s);\n}",
			cRet, shimName, strings.Join(cParamsFull, ", "), nullReturn, returnKeyword, strings.Join(cArgs, ", "))

		var adapterBody []string
		adapterBody = append(adapterBody, fmt.Sprintf("\tdefer cgoGuard(%q)", typedefName))
		if results.Len() == 0 {
			// a listener that ended gets no call, and its user data waits for this one
			adapterBody = append(adapterBody, "\tif !self.calls.enter() {", "\t\treturn", "\t}", "\tdefer self.calls.leave()")
		}
		adapterBody = append(adapterBody, pre...)
		adapterBody = append(adapterBody, post...)
		adapterBody = append(adapterBody, ret...)
		cm.adapter = fmt.Sprintf("func (self *%s) %s(%s)%s {\n%s\n}\n",
			info.adapterName, m.Name(), strings.Join(adapterParams, ", "), adapterRet, strings.Join(adapterBody, "\n"))

		cm.cParams = cParams
		info.methods = append(info.methods, cm)
	}

	callbackCache[name] = info
	g.callbacks[name] = named
	return info, nil
}

func prefixJoin(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return ", " + strings.Join(items, ", ")
}

// ---------------------------------------------------------------------------
// data type reference docs

var recordedData = map[string]bool{}

func (g *gen) recordDataType(t types.Type) {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Pointer:
		g.recordDataType(t.Elem())
	case *types.Slice:
		g.recordDataType(t.Elem())
	case *types.Map:
		g.recordDataType(t.Elem())
	case *types.Named:
		if t.Obj().Pkg() == nil || t.Obj().Pkg().Path() != sdkPath {
			return
		}
		name := t.Obj().Name()
		if recordedData[name] || behavioralTypes[name] {
			return
		}
		if _, ok := t.Underlying().(*types.Struct); !ok {
			return
		}
		recordedData[name] = true
		g.dataTypes[name] = t
		// record nested types
		st := t.Underlying().(*types.Struct)
		for i := 0; i < st.NumFields(); i += 1 {
			f := st.Field(i)
			if f.Embedded() {
				// list wrappers embed exportedList[T]; record the element type
				if n, ok := types.Unalias(f.Type()).(*types.Named); ok && n.TypeArgs() != nil {
					for j := 0; j < n.TypeArgs().Len(); j += 1 {
						g.recordDataType(n.TypeArgs().At(j))
					}
				}
				continue
			}
			if f.Exported() {
				g.recordDataType(f.Type())
			}
		}
	}
}

func (g *gen) dataDoc(name string, named *types.Named) string {
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return ""
	}
	if name == "ProvideSecretKey" {
		return `/* ProvideSecretKey (json):
 *   provide_mode: number (integer)
 *   provide_secret_key?: string (legacy literal UTF-8, never prefix-decoded)
 *   provide_secret_key_base64?: string (strict standard padded base64 of raw bytes)
 * Valid UTF-8 emits only the legacy key field; binary emits only the base64 key field.
 * Base64 rejects whitespace and noncanonical padding. A nonempty legacy key
 * conflicts with a present base64 key; malformed binary never falls back.
 */`
	}
	var b strings.Builder
	fmt.Fprintf(&b, "/* %s (json):\n", name)
	// embedded list types marshal as a raw json array, but for a keyed one
	for i := 0; i < st.NumFields(); i += 1 {
		f := st.Field(i)
		if f.Embedded() {
			if strings.Contains(f.Type().String(), "exportedList") {
				elem := "any"
				if named, ok := types.Unalias(f.Type()).(*types.Named); ok {
					if named.TypeArgs() != nil && named.TypeArgs().Len() == 1 {
						elem = g.jsonTypeLabel(named.TypeArgs().At(0))
					}
				}
				if keyedBy := ownJsonShapes[name].keyedBy; keyedBy != "" {
					fmt.Fprintf(&b, " *   = {[%s: string]: %s}\n", keyedBy, elem)
				} else {
					fmt.Fprintf(&b, " *   = %s[]\n", elem)
				}
			}
			continue
		}
		if !f.Exported() {
			continue
		}
		tag := reflectTagLookup(st.Tag(i), "json")
		jsonName := f.Name()
		optional := ""
		if tag != "" {
			parts := strings.Split(tag, ",")
			if parts[0] == "-" {
				continue
			}
			if parts[0] != "" {
				jsonName = parts[0]
			}
			if slices.Contains(parts[1:], "omitempty") {
				optional = "?"
			}
		}
		shape := ownJsonShapes[name]
		if shape.flattened == f.Name() {
			fmt.Fprintf(&b, " *   ...%s (its fields, beside these)\n", strings.TrimSuffix(g.jsonTypeLabel(f.Type()), " | null"))
			continue
		}
		if declaredName, ok := shape.jsonNames[f.Name()]; ok {
			jsonName = declaredName
		}
		fmt.Fprintf(&b, " *   %s%s: %s\n", jsonName, optional, g.jsonTypeLabel(f.Type()))
	}
	if defaultsFunc, ok := jsonParamDefaults[name]; ok {
		fmt.Fprintf(&b, " * A %s argument is decoded over\n", name)
		fmt.Fprintf(&b, " * urnet_%s(): a field it omits keeps its default,\n", snake(defaultsFunc))
		b.WriteString(" * and NULL is the defaults.\n")
	}
	b.WriteString(" */")
	return b.String()
}

func (g *gen) jsonTypeLabel(t types.Type) string {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Pointer:
		return g.jsonTypeLabel(t.Elem()) + " | null"
	case *types.Slice:
		if basic, ok := types.Unalias(t.Elem()).(*types.Basic); ok && basic.Kind() == types.Uint8 {
			return "string (base64)"
		}
		return g.jsonTypeLabel(t.Elem()) + "[]"
	case *types.Map:
		return fmt.Sprintf("{[key: %s]: %s}", g.jsonTypeLabel(t.Key()), g.jsonTypeLabel(t.Elem()))
	case *types.Basic:
		switch {
		case t.Info()&types.IsBoolean != 0:
			return "boolean"
		case t.Info()&types.IsNumeric != 0:
			return "number"
		case t.Info()&types.IsString != 0:
			return "string"
		}
	case *types.Named:
		name := t.Obj().Name()
		if t.Obj().Pkg() != nil && t.Obj().Pkg().Path() == sdkPath {
			switch name {
			case "Id":
				return "string (uuid)"
			case "Time":
				return "string (rfc3339)"
			}
			if _, ok := t.Underlying().(*types.Struct); ok {
				return name
			}
			return g.jsonTypeLabel(t.Underlying())
		}
		switch t.String() {
		case "time.Time":
			return "string (rfc3339)"
		case "time.Duration":
			return "number (ns)"
		}
		return g.jsonTypeLabel(t.Underlying())
	}
	return "any"
}

func reflectTagLookup(tag string, key string) string {
	// minimal struct tag parser (reflect.StructTag without reflect)
	for tag != "" {
		i := 0
		for i < len(tag) && tag[i] == ' ' {
			i += 1
		}
		tag = tag[i:]
		if tag == "" {
			break
		}
		i = 0
		for i < len(tag) && tag[i] > ' ' && tag[i] != ':' && tag[i] != '"' {
			i += 1
		}
		if i == 0 || i+1 >= len(tag) || tag[i] != ':' || tag[i+1] != '"' {
			break
		}
		name := tag[:i]
		tag = tag[i+1:]
		i = 1
		for i < len(tag) && tag[i] != '"' {
			if tag[i] == '\\' {
				i += 1
			}
			i += 1
		}
		if i >= len(tag) {
			break
		}
		value := tag[1:i]
		tag = tag[i+1:]
		if name == key {
			return value
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// output

func (g *gen) skip(symbol string, reason string) {
	g.skipped = append(g.skipped, skipRecord{symbol, reason})
}

func (g *gen) write() error {
	if err := os.MkdirAll("include", 0755); err != nil {
		return err
	}

	sortedCallbacks := make([]string, 0, len(g.callbacks))
	for name := range g.callbacks {
		sortedCallbacks = append(sortedCallbacks, name)
	}
	sort.Strings(sortedCallbacks)

	// ----- exports_gen.go / exports_gen_unix.go
	for _, unix := range []bool{false, true} {
		var b strings.Builder
		b.WriteString("// Code generated by gen/gen.go. DO NOT EDIT.\n\n")
		if unix {
			if !g.usedUnix {
				continue
			}
			b.WriteString("//go:build !windows\n\n")
		}
		b.WriteString("package main\n\n")
		b.WriteString("/*\n#include <stdint.h>\n#include <stdbool.h>\n#include \"callbacks.h\"\n*/\nimport \"C\"\n\n")
		b.WriteString("import (\n\t\"unsafe\"\n\n\t\"github.com/urnetwork/sdk\"\n)\n\n")
		b.WriteString("var _ = unsafe.Pointer(nil)\n\n")
		if !unix {
			b.WriteString("// what an export whose result is an error id answers when the call could not run\n")
			fmt.Fprintf(&b, "const errorIdInternal = %q\n\n", errorIdInternal)
		}

		// callback adapters
		for _, name := range sortedCallbacks {
			info := callbackCache[name]
			// The Work subscription has its own lifetime-aware adapter.
			if info.unixOnly != unix || name == sidecarHarnessWorkListenerName {
				continue
			}
			var fields []string
			for _, m := range info.methods {
				fields = append(fields, fmt.Sprintf("\t%s C.%s", m.fieldName, m.typedefName))
			}
			fields = append(fields, "\tuserData unsafe.Pointer", "\tcalls *listenerCalls")
			fmt.Fprintf(&b, "type %s struct {\n%s\n}\n\n", info.adapterName, strings.Join(fields, "\n"))
			for _, m := range info.methods {
				b.WriteString(m.adapter)
				b.WriteString("\n")
			}
		}

		for _, e := range g.exports {
			if e.unixOnly != unix {
				continue
			}
			b.WriteString(e.goCode)
			b.WriteString("\n")
		}

		path := "exports_gen.go"
		if unix {
			path = "exports_gen_unix.go"
		}
		formatted, err := format.Source([]byte(b.String()))
		if err != nil {
			// write the unformatted source so the compile error is inspectable
			os.WriteFile(path, []byte(b.String()), 0644)
			return fmt.Errorf("%s: format: %w", path, err)
		}
		if err := os.WriteFile(path, formatted, 0644); err != nil {
			return err
		}
	}

	// ----- callbacks.h / callbacks.c
	{
		var h strings.Builder
		h.WriteString("/* Code generated by gen/gen.go. DO NOT EDIT. */\n")
		h.WriteString("#ifndef URNETWORK_SDK_CALLBACKS_H\n#define URNETWORK_SDK_CALLBACKS_H\n\n")
		h.WriteString("#include <stdint.h>\n#include <stdbool.h>\n\n")
		h.WriteString(subDoneTypedef + "\n")
		var c strings.Builder
		c.WriteString("/* Code generated by gen/gen.go. DO NOT EDIT. */\n")
		c.WriteString("#include \"callbacks.h\"\n\n")
		for _, name := range sortedCallbacks {
			info := callbackCache[name]
			for _, m := range info.methods {
				h.WriteString(m.typedef)
				h.WriteString("\n")
				if name == sidecarHarnessWorkListenerName {
					continue
				}
				h.WriteString(m.shimDecl)
				h.WriteString("\n")
				c.WriteString(m.shimDef)
				c.WriteString("\n\n")
			}
			if name == sidecarHarnessWorkListenerName {
				h.WriteString(sidecarHarnessWorkReleaseTypedef + "\n")
			}
		}
		h.WriteString("\n#endif\n")
		if err := os.WriteFile("callbacks.h", []byte(h.String()), 0644); err != nil {
			return err
		}
		if err := os.WriteFile("callbacks.c", []byte(c.String()), 0644); err != nil {
			return err
		}
	}

	// ----- include/urnetwork_sdk.h
	{
		var b strings.Builder
		b.WriteString("/* Code generated by gen/gen.go. DO NOT EDIT.\n")
		b.WriteString(" *\n")
		b.WriteString(" * URnetwork SDK c abi.\n")
		b.WriteString(" *\n")
		b.WriteString(" * Contract:\n")
		b.WriteString(" * - objects are opaque uint64_t handles. release every returned handle with\n")
		b.WriteString(" *   urnet_release(h). releasing a handle does not close or stop the object;\n")
		b.WriteString(" *   call the object's close/stop function first where one exists.\n")
		b.WriteString(" * - returned char* strings are owned by the caller: free with urnet_free_string.\n")
		b.WriteString(" * - const char* parameters are borrowed; the sdk copies what it needs.\n")
		b.WriteString(" * - a callback that returns char* returns a string from urnet_copy_string; the\n")
		b.WriteString(" *   sdk frees it with urnet_free_string. never return the host's own malloc:\n")
		b.WriteString(" *   the host and this library may link different c runtimes and heaps.\n")
		b.WriteString(" * - structured data crosses as utf-8 json (see the data type reference below).\n")
		b.WriteString(" * - ids are uuid strings. times are unix epoch milliseconds, 0 = none.\n")
		b.WriteString(" * - callbacks fire on arbitrary threads; marshal to your ui thread. strings and\n")
		b.WriteString(" *   buffers passed to callbacks are only valid during the call; handles passed\n")
		b.WriteString(" *   to callbacks are owned by the receiver and must be released.\n")
		b.WriteString(" * - functions with a char** out_error parameter set a malloc'd error message on\n")
		b.WriteString(" *   failure (free with urnet_free_string). pass NULL to ignore the error text.\n")
		b.WriteString(" * - a const char* error parameter (urnet_api_error_kind_for) takes an error's\n")
		b.WriteString(" *   text as a callback or an out_error handed it out, copied as it is: the sdk\n")
		b.WriteString(" *   reads the error it handed out under that text. NULL is no error, and text\n")
		b.WriteString(" *   the sdk did not hand out, or no longer holds, is an error of no kind.\n")
		b.WriteString(" *   classify an error in its callback: the sdk keeps the 256 most recent errors\n")
		b.WriteString(" *   that have a kind or a wait (any other error is \"failed\" either way), per\n")
		b.WriteString(" *   process, so an error that crossed from another process has no kind.\n")
		b.WriteString(" * - an answer that arrives and does not decode in the host may have taken effect.\n")
		b.WriteString(" *   use urnet_unreadable_answer_error's text as the call's error: its kind is\n")
		b.WriteString(" *   URNET_API_ERROR_KIND_OUTCOME_UNKNOWN, so the call is re-checked, not repeated.\n")
		b.WriteString(" * - a char* result marked \"error id\" is \"\" on success, else the id of the\n")
		b.WriteString(" *   refusal (the URNET_*_ERROR_* defines), or URNET_ERROR_ID_INTERNAL when the\n")
		b.WriteString(" *   call could not run (an unknown handle, json that does not decode, a\n")
		b.WriteString(" *   recovered panic). never NULL.\n")
		b.WriteString(" */\n")
		b.WriteString("#ifndef URNETWORK_SDK_H\n#define URNETWORK_SDK_H\n\n")
		b.WriteString("#include <stdint.h>\n#include <stdbool.h>\n\n")
		b.WriteString("#ifdef __cplusplus\nextern \"C\" {\n#endif\n\n")

		b.WriteString("/* ----- core ----- */\n\n")
		b.WriteString("/* the sdk version this library was built from */\n")
		b.WriteString("char* urnet_version(void);\n")
		b.WriteString("/* incompatible C ABI revision; additive exports retain this value */\nint32_t urnet_abi_version(void);\n")
		b.WriteString("void urnet_free_string(char* s);\n")
		b.WriteString("/* a copy of s allocated by this library (NULL for NULL), for a callback's char* result */\n")
		b.WriteString("char* urnet_copy_string(const char* s);\n")
		b.WriteString("/* the error of an answer the host could not decode, with the decoder's words */\n")
		b.WriteString("char* urnet_unreadable_answer_error(const char* detail);\n")
		b.WriteString("/* release a handle. returns false if the handle was unknown. */\n")
		b.WriteString("bool urnet_release(uint64_t handle);\n")
		b.WriteString("/* number of live handles, for leak checks */\n")
		b.WriteString("int64_t urnet_live_handle_count(void);\n\n")
		b.WriteString("/* what a function whose result is an error id answers when the call could not run */\n")
		fmt.Fprintf(&b, "#define URNET_ERROR_ID_INTERNAL %q\n\n", errorIdInternal)
		b.WriteString(manualHeaderSection)
		b.WriteString(subCloseThenHeader)

		if 0 < len(g.constants) {
			b.WriteString("/* ----- constants ----- */\n\n")
			sorted := slices.Clone(g.constants)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i].cName < sorted[j].cName })
			for _, c := range sorted {
				fmt.Fprintf(&b, "#define %s %s\n", c.cName, c.literal)
			}
			b.WriteString("\n")
		}

		if 0 < len(sortedCallbacks) {
			b.WriteString("/* ----- callback types ----- */\n\n")
			for _, name := range sortedCallbacks {
				info := callbackCache[name]
				if info.unixOnly {
					continue
				}
				fmt.Fprintf(&b, "/* %s */\n", name)
				for _, m := range info.methods {
					b.WriteString(m.typedef)
					b.WriteString("\n")
				}
				if name == sidecarHarnessWorkListenerName {
					b.WriteString(sidecarHarnessWorkReleaseTypedef + "\n")
				}
			}
			b.WriteString("\n")
		}

		// functions grouped
		groups := map[string][]*export{}
		var groupNames []string
		for _, e := range g.exports {
			if e.unixOnly {
				continue
			}
			if _, ok := groups[e.group]; !ok {
				groupNames = append(groupNames, e.group)
			}
			groups[e.group] = append(groups[e.group], e)
		}
		sort.Strings(groupNames)
		for _, group := range groupNames {
			fmt.Fprintf(&b, "/* ----- %s ----- */\n\n", group)
			for _, e := range groups[group] {
				if e.sig.errorId {
					b.WriteString(errorIdHeaderDoc)
					b.WriteString("\n")
				}
				switch e.cName {
				case snTopStandingAddListenerCName, sidecarConnectedAppsAddListenerCName, sidecarTlsSignInAddListenerCName,
					sidecarHarnessWorkSubscribeCName:
					b.WriteString(retainedListenerHeaderDoc)
					b.WriteString("\n")
				}
				b.WriteString(e.cDecl)
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}

		// unix only section
		if g.usedUnix {
			b.WriteString("/* ----- linux/unix only ----- */\n\n")
			b.WriteString("#if !defined(_WIN32)\n\n")
			for _, name := range sortedCallbacks {
				info := callbackCache[name]
				if !info.unixOnly {
					continue
				}
				fmt.Fprintf(&b, "/* %s */\n", name)
				for _, m := range info.methods {
					b.WriteString(m.typedef)
					b.WriteString("\n")
				}
			}
			b.WriteString("\n")
			for _, e := range g.exports {
				if !e.unixOnly {
					continue
				}
				if e.sig.errorId {
					b.WriteString(errorIdHeaderDoc)
					b.WriteString("\n")
				}
				b.WriteString(e.cDecl)
				b.WriteString("\n")
			}
			b.WriteString("\n#endif /* !_WIN32 */\n\n")
		}

		// data type reference
		names := make([]string, 0, len(g.dataTypes))
		for name := range g.dataTypes {
			names = append(names, name)
		}
		sort.Strings(names)
		// a data type with fields but an empty json shape is almost always a
		// behavioral type misclassified as data (fieldless structs are
		// legitimate empty markers)
		for _, name := range names {
			st, ok := g.dataTypes[name].Underlying().(*types.Struct)
			if !ok || st.NumFields() == 0 {
				continue
			}
			shaped := false
			for i := 0; i < st.NumFields(); i += 1 {
				if st.Field(i).Exported() || st.Field(i).Embedded() {
					shaped = true
					break
				}
			}
			if !shaped {
				fmt.Fprintf(os.Stderr, "warning: data type %s has an empty json shape; should it be behavioral?\n", name)
				g.skip(name, "(!) data type with empty json shape")
			}
		}
		if 0 < len(names) {
			b.WriteString("/* ----- data type reference (json shapes) ----- */\n\n")
			for _, name := range names {
				doc := g.dataDoc(name, g.dataTypes[name])
				if doc != "" {
					b.WriteString(doc)
					b.WriteString("\n\n")
				}
			}
		}

		b.WriteString("#ifdef __cplusplus\n}\n#endif\n\n#endif /* URNETWORK_SDK_H */\n")
		if err := os.WriteFile("include/urnetwork_sdk.h", []byte(b.String()), 0644); err != nil {
			return err
		}
	}

	// ----- include/urnetwork_sdk.def
	{
		names := []string{"urnet_version", "urnet_abi_version", "urnet_free_string", "urnet_copy_string", "urnet_release", "urnet_live_handle_count"}
		for _, e := range g.exports {
			if !e.unixOnly {
				names = append(names, e.cName)
			}
		}
		names = append(names, manualExports(g.sourceDirectory)...)
		sort.Strings(names)
		names = slices.Compact(names)
		var b strings.Builder
		b.WriteString("; Code generated by gen/gen.go. DO NOT EDIT.\n")
		b.WriteString("LIBRARY URnetworkSdk\nEXPORTS\n")
		for _, name := range names {
			b.WriteString("\t")
			b.WriteString(name)
			b.WriteString("\n")
		}
		if err := os.WriteFile("include/urnetwork_sdk.def", []byte(b.String()), 0644); err != nil {
			return err
		}
	}

	// ----- coverage_report.txt
	{
		var b strings.Builder
		b.WriteString("Code generated by gen/gen.go. DO NOT EDIT.\n")
		b.WriteString("The exported c surface, and every exported sdk symbol that is not exported with the reason.\n\n")
		fmt.Fprintf(&b, "== exported (%d) ==\n", len(g.exports))
		sortedExports := slices.Clone(g.exports)
		sort.Slice(sortedExports, func(i, j int) bool { return sortedExports[i].cName < sortedExports[j].cName })
		for _, e := range sortedExports {
			suffix := ""
			if e.unixOnly {
				suffix += " (unix only)"
			}
			if e.sig.errorId {
				suffix += " (error id)"
			}
			fmt.Fprintf(&b, "%s <- %s%s\n", e.cName, g.cNames[e.cName], suffix)
		}
		fmt.Fprintf(&b, "\n== skipped (%d) ==\n", len(g.skipped))
		sortedSkips := slices.Clone(g.skipped)
		sort.Slice(sortedSkips, func(i, j int) bool { return sortedSkips[i].symbol < sortedSkips[j].symbol })
		for _, s := range sortedSkips {
			fmt.Fprintf(&b, "%s: %s\n", s.symbol, s.reason)
		}
		if err := os.WriteFile("coverage_report.txt", []byte(b.String()), 0644); err != nil {
			return err
		}
	}

	// ----- include/urnetwork_sdk.hpp
	if err := g.writeHpp(); err != nil {
		return err
	}

	return nil
}

// hand-written exports (exports_manual.go); keep in sync
const manualHeaderSection = `/* ----- byte buffer results (hand-written) ----- */

/* Socket calls block: use a worker thread. Timeouts are milliseconds; deadlines
 * are Unix epoch milliseconds (0 clears). Read consumes bytes/datagrams, and
 * cannot be used as a size query. A partial result can accompany out_error.
 * EOF is separate from an empty UDP datagram. Release closes socket handles. */
uint64_t urnet_device_dial(uint64_t self, const char* network, const char* address, int64_t timeout_millis, char** out_error);
uint64_t urnet_device_dial_tls(uint64_t self, const char* network, const char* address, int64_t timeout_millis, const char* tls_json, char** out_error);
int32_t urnet_conn_read(uint64_t self, uint8_t* out, int32_t capacity, bool* eof, char** out_error);
int32_t urnet_conn_write(uint64_t self, const uint8_t* data, int32_t length, char** out_error);
bool urnet_conn_set_deadline(uint64_t self, int64_t epoch_millis, char** out_error);
bool urnet_conn_set_read_deadline(uint64_t self, int64_t epoch_millis, char** out_error);
bool urnet_conn_set_write_deadline(uint64_t self, int64_t epoch_millis, char** out_error);
bool urnet_conn_close(uint64_t self, char** out_error);
bool urnet_conn_close_read(uint64_t self, char** out_error);
bool urnet_conn_close_write(uint64_t self, char** out_error);
char* urnet_conn_local_addr(uint64_t self);
char* urnet_conn_remote_addr(uint64_t self);

/* buffer-out pattern: *inout_len is always set to the needed size. the copy
 * happens and true is returned only when out is non-null and the passed
 * capacity is sufficient. */
bool urnet_decode_base58(const char* s, uint8_t* out, int32_t* inout_len);
bool urnet_decrypt_data(const char* encrypted_data_base58, const char* nonce_base58, const char* shared_secret_base58, uint8_t* out, int32_t* inout_len, char** out_error);
bool urnet_generate_shared_secret(const uint8_t* private_key, int32_t private_key_len, const uint8_t* public_key, int32_t public_key_len, uint8_t* out, int32_t* inout_len, char** out_error);

/* device local key material (stable provider identity across process starts) */
bool urnet_device_local_get_client_key_seed(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_get_provide_tls_certificate_pem(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_get_provide_tls_private_key_pem(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_get_extender_key_seed(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_key_material_get_client_key_seed(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_key_material_get_provide_tls_certificate_pem(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_key_material_get_provide_tls_private_key_pem(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_device_local_key_material_get_extender_key_seed(uint64_t self, uint8_t* out, int32_t* inout_len);

/* identity key screens (canonical identicon raster + raw Ed25519 identity key) */
bool urnet_render_identicon_png(const uint8_t* input, int32_t input_len, int32_t size, uint8_t* out, int32_t* inout_len, char** out_error);
bool urnet_device_get_public_identity_key(uint64_t self, uint8_t* out, int32_t* inout_len);
/* the controller's identicon png for a key at a pixel size, rendered off the
 * caller's thread: empty (*inout_len 0) until rendered. The first ask queues
 * the render, and the controller's listener is told once it is ready. */
bool urnet_post_quantum_identity_view_controller_get_identicon_png(uint64_t self, const uint8_t* public_key, int32_t public_key_len, int32_t size, uint8_t* out, int32_t* inout_len);

/* the file editor's open picture or PDF file as it is drawn from, and a picture
 * of a page by its row's key: empty (*inout_len 0) where there is none. Ask for
 * them again when the view's file revision rises. */
bool urnet_file_editor_view_controller_get_file(uint64_t self, uint8_t* out, int32_t* inout_len);
bool urnet_file_editor_view_controller_get_picture(uint64_t self, const char* key, uint8_t* out, int32_t* inout_len);

/* one borrowed packet from a receive batch */
bool urnet_packet_batch_get(uint64_t self, int64_t index, uint8_t* out, int32_t* inout_len);

/* the device's hotspot proxy (sdk/hotspot StartHotspotProxy), which lives as
 * long as the device. Call once, right after the device is made and before
 * its rpc server; the apps reach it through urnet_device_*_hotspot_proxy_*. */
void urnet_device_local_start_hotspot_proxy(uint64_t self);

`

// manualExports scans the hand-written package files for //export directives.
// The source directory is independent of the generator's output directory.
func manualExports(sourceDirectory string) []string {
	var names []string
	entries, err := os.ReadDir(sourceDirectory)
	if err != nil {
		return names
	}
	// tolerate CRLF: on a windows checkout the trailing \r sits between the
	// name and the line end, so an anchored `$` never matches and every
	// hand-written export silently vanishes from the def -- the import lib
	// then builds fine and the CONSUMER fails at link time with unresolved
	// externals, a long way from the cause
	re := regexp.MustCompile(`(?m)^//export (\w+)[ \t\r]*$`)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasPrefix(name, "exports_gen") || name == "exports_core.go" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(sourceDirectory, name))
		if err != nil {
			continue
		}
		if !inAnyShippedBuild(string(b)) {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			names = append(names, m[1])
		}
	}
	return names
}

// inAnyShippedBuild reports whether a source file is compiled into any library this repo ships.
//
// IT EXISTS BECAUSE THE .def IS A PROMISE ABOUT THE LIBRARY. manualExports reads raw file bytes,
// so before this an //export inside a build-tag-gated file reached include/urnetwork_sdk.def, and
// an MSVC import library built from a .def naming a symbol the shipped dll does not contain is a
// LINK ERROR at the consumer -- a break the generator would have caused and which nothing here
// would have caught. It was written for the messaging ABI's loopback harness, behind
// `//go:build urnet_message_loopback`, which moved to github.com/urnetwork/message with that
// ABI. No file in this package is gated that way today; manual_exports_test.go holds the rule
// against a fixture directory.
//
// THE QUESTION IT ASKS IS "IS THIS FILE IN ANY SHIPPED BUILD", not "is it in this one". A custom
// tag -- one no Makefile target passes -- is always false. A platform tag is evaluated BOTH ways
// and either answer counts, because the library ships for four platforms: a file gated on
// `//go:build !js` is in all of them and one gated on `//go:build js` is in the js build, and an
// evaluator that pinned the platform tags one way would drop one of those two.
func inAnyShippedBuild(source string) bool {
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimRight(line, "\r")
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "//") {
			// past the header, where a //go:build line may no longer appear
			return true
		}
		if !strings.HasPrefix(line, "//go:build ") {
			continue
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			// an unparseable constraint is not a licence to publish the symbol
			return false
		}
		for _, platform := range []bool{true, false} {
			if expr.Eval(func(tag string) bool {
				switch tag {
				case "unix", "cgo", "gc":
					return platform
				}
				return (knownOS[tag] || knownArch[tag]) && platform
			}) {
				return true
			}
		}
		return false
	}
	return true
}

var knownOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "js": true, "linux": true,
	"netbsd": true, "openbsd": true, "plan9": true, "solaris": true, "wasip1": true,
	"windows": true, "zos": true,
}

var knownArch = map[string]bool{
	"386": true, "amd64": true, "arm": true, "arm64": true, "loong64": true, "mips": true,
	"mips64": true, "mips64le": true, "mipsle": true, "ppc64": true, "ppc64le": true,
	"riscv64": true, "s390x": true, "wasm": true,
}

// ---------------------------------------------------------------------------
// names

func paramName(p *types.Var, i int) string {
	name := p.Name()
	if name == "" || name == "_" {
		return fmt.Sprintf("p%d", i)
	}
	// avoid go keywords and our locals
	switch name {
	case "self", "ok", "err", "type", "func", "range", "map", "chan", "go", "defer", "select", "var", "const", "outError":
		return name + "Param"
	}
	// and c++ keywords, since the c header is included from c++ (a bool named private, say)
	if cppReserved[name] {
		return name + "Param"
	}
	return name
}

func snake(name string) string {
	var b strings.Builder
	runes := []rune(name)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && (!unicode.IsUpper(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
				b.WriteRune('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
