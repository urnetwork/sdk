//go:build !ios_extension && !sidecar_page

// The rules of the apps' shell (DESIGN-UI.md Tabs, A1, ST1): whether the sidecar's tabs show, which tabs and in what
// order, what a tap on one does, where a link lands, which rows the sidecar adds to Account and Settings, and what each
// tab's badge draws. SidecarShellViewController holds the state and calls these. Nothing here reads, waits or keeps
// anything, so each rule is tested as a table.
//
// Ids are strings each app maps to its own icons, words and screens. A tab's id is its place in the bar, and its
// screen id the first screen it draws: Support is one tab whose screen is the survey while the shell is closed and the
// conversation while it is open, and Burner and Bot draw the early access explainer in the preview.

package sdk

import (
	"slices"
	"strings"
)

// The tabs' ids.
const (
	SidecarShellTabConnect     = "connect"
	SidecarShellTabBurner      = "burner"
	SidecarShellTabBot         = "bot"
	SidecarShellTabSupport     = "support"
	SidecarShellTabAccount     = "account"
	SidecarShellTabLeaderboard = "leaderboard"
)

// The screens a tab draws first, and those a link opens.
const (
	SidecarShellScreenConnect           = "connect"
	SidecarShellScreenBurner            = "burner"
	SidecarShellScreenBurnerExplainer   = "burner_explainer"
	SidecarShellScreenBot               = "bot"
	SidecarShellScreenBotExplainer      = "bot_explainer"
	SidecarShellScreenConversation      = "support_conversation"
	SidecarShellScreenSurvey            = "survey"
	SidecarShellScreenAccount           = "account"
	SidecarShellScreenLeaderboard       = "leaderboard"
	SidecarShellScreenSettings          = "settings"
	SidecarShellScreenWidgets           = "widgets"
	SidecarShellScreenUpgradeForBalance = "upgrade_for_balance"
	SidecarShellScreenUpgradeForEmail   = "upgrade_for_email"
	SidecarShellScreenEarningsKey       = "earnings_key"
	SidecarShellScreenNeedsYou          = "needs_you"
	SidecarShellScreenProgram           = "program"
	SidecarShellScreenProviderLocations = "provider_locations"
	SidecarShellScreenContractStats     = "contract_stats"
	SidecarShellScreenStorage           = "storage"
	SidecarShellScreenStorageMove       = "storage_move"
	SidecarShellScreenApproval          = "approval"
	// Settings > Pending approvals
	SidecarShellScreenApprovals = "approvals"
	// a session of the person's on another of their devices, on Bot: HarnessId, ItemId (its agent) and RunId are what
	// OpenHarnessThreadViewController takes
	SidecarShellScreenSession     = "session"
	SidecarShellScreenMailMessage = "mail_message"
	// Account > Team > Repositories (SidecarTeamRowProjects)
	SidecarShellScreenTeamProjects = "team_projects"
	// Account > Profile > Name
	SidecarShellScreenNetworkName = "network_name"
)

// What a tap on a tab does.
const (
	// shows the tab with the screens it last had
	SidecarShellTapOpen = "open"
	// goes back to the selected tab's first screen
	SidecarShellTapPopToRoot = "pop_to_root"
	// folds the drawer of Connect's first screen
	SidecarShellTapFoldDrawer = "fold_drawer"
	// changes nothing
	SidecarShellTapNone = "none"
)

// The signed-in account's place in early access, in a test channel's build.
const (
	SidecarShellBetaNone = "none"
	// it may ask, or waits: Burner and Bot draw the explainer
	SidecarShellBetaOffered = "offered"
	// it is admitted. The shell opens once the server has the sidecar open for it too, which Go reads: until then Burner
	// and Bot explain
	SidecarShellBetaMember = "member"
)

// The rows the sidecar adds at the top of Account's list, in their order (A1).
const (
	SidecarShellRowLeaderboard    = "leaderboard"
	SidecarShellRowComputeBalance = "compute_balance"
	SidecarShellRowTeam           = "team"
	SidecarShellRowBridge         = "bridge"
	SidecarShellRowConnectedApps  = "connected_apps"
	SidecarShellRowPlans          = "plans"
	SidecarShellRowStorage        = "storage"
)

// The rows it adds to Settings, in their order.
const (
	SidecarShellRowPendingApprovals   = "pending_approvals"
	SidecarShellRowAutomaticApprovals = "automatic_approvals"
	SidecarShellRowLastingApprovals   = "lasting_approvals"
	SidecarShellRowModelProviders     = "model_providers"
	SidecarShellRowPrivacy            = "privacy"
	// what this phone notifies of (SidecarAppHost.OpenNoticeSettingsViewController): the phones' alone
	SidecarShellRowNotices           = "notices"
	SidecarShellRowDisclosures       = "disclosures"
	SidecarShellRowOtherDevices      = "other_devices"
	SidecarShellRowRecoveryCode      = "recovery_code"
	SidecarShellRowConnectedServices = "connected_services"
	SidecarShellRowCalendars         = "calendars"
	SidecarShellRowAgents            = "agents"
	SidecarShellRowModels            = "models"
	SidecarShellRowMemory            = "memory"
	SidecarShellRowDefaultMentor     = "default_mentor"
	SidecarShellRowProvider          = "provider"
	SidecarShellRowBlockedLocations  = "blocked_locations"
	SidecarShellRowBalanceCodes      = "balance_codes"
	SidecarShellRowEmbed             = "embed"
	SidecarShellRowWidgets           = "widgets"
	SidecarShellRowExtenders         = "extenders"
	SidecarShellRowCheckIp           = "check_ip"
	SidecarShellRowReview            = "review"
	// in no list: a desktop app's one switch is its own, which starts it at the person's sign-in (owner decision 1229)
	SidecarShellRowKeepRunning = "keep_running"
	SidecarShellRowSurvey      = "survey"
)

// The titled groups of Settings' rows; "" for a row that stands alone.
const (
	SidecarShellGroupApprovals = "approvals"
	SidecarShellGroupPrivacy   = "privacy"
	SidecarShellGroupDevices   = "devices"
	SidecarShellGroupAgents    = "agents"
	// what the phones' and the Mac's Account held before the five tabs. It has no title
	SidecarShellGroupMore = "more"
	// the desktop apps' System group, which holds "Launch URnetwork on system startup" too
	SidecarShellGroupSystem = "system"
)

// An area's state (Areas; sidecar_areas.go).
const (
	SidecarShellAreaOpen     = "open"
	SidecarShellAreaOff      = "off"
	SidecarShellAreaNotBuilt = "not_built"
	// not read yet, or a backend that cannot say: the area's own screen reads why it is off
	SidecarShellAreaUnknown = "unknown"
)

// The status lines' state (ST2).
const (
	SidecarShellSyncNone    = "none"
	SidecarShellSyncWaiting = "waiting"
	SidecarShellSyncOffline = "offline"
)

// The line on top of Storage's screen and, for only_device alone, of Burner's.
const (
	SidecarShellWarningNone = ""
	// nothing but this device lets its person into Burner and Bot: they are told to create a recovery code
	SidecarShellWarningOnlyDevice = "only_device"
	// their mail and sessions are on this device alone (the free plan), and nothing brings them back
	SidecarShellWarningOnlyStore = "only_store"
)

// The migration bar's action (ST1).
const (
	SidecarShellBarActionNone   = ""
	SidecarShellBarActionMove   = "move"
	SidecarShellBarActionOpen   = "open"
	SidecarShellBarActionReview = "review"
)

// The most a badge counts; past it the badge draws this and a plus.
const sidecarShellBadgeMaxCount = 99

// A campaign email's steps arrive as this and the step.
const sidecarShellLinkOnboardingPrefix = "onboarding_"

// The notice of a program that finished opens it: this and the program's id.
const sidecarShellLinkProgramPrefix = "program:"

// The notices of a wake, as SidecarWakeNotice.Link has them: a place, or this and what it is of.
const (
	sidecarShellLinkApprovals = "approvals"
	sidecarShellLinkInbox     = "inbox"
	sidecarShellLinkNeedsYou  = "needs_you"
	sidecarShellLinkBot       = sidecarShellLinkOpenPrefix + SidecarShellTabBot
	// the page Name, which an account has without a Sidecar too
	sidecarShellLinkNetworkName = "network_name"
	// then the device, the agent and the run, with / between them
	sidecarShellLinkSessionPrefix  = "session:"
	sidecarShellLinkApprovalPrefix = "approval:"
	sidecarShellLinkMailPrefix     = "mail:"
	sidecarShellLinkAnswerPrefix   = "answer:"
)

// A device as the holder of a session, before its id (SidecarSessionRow's holder).
const sidecarShellDeviceHarnessPrefix = "device:"

// A link to one of the four sections arrives as this and what SidecarShellSectionForAddress says it means.
const sidecarShellLinkOpenPrefix = "open_"

// Whether the build and the signed-in account show the sidecar's tabs (QD-1707, QD-2136). In a test channel's build
// only an admitted member whose network the server has the sidecar open for opens them, whatever the switch says; in any
// other the network's availability does, or the developer switch where the build has one.
type sidecarShellGate struct {
	developerAllowed bool
	testChannel      bool
	developer        bool
	available        bool
	beta             string
	// it was answered for the sign-in held now, or opened from the answer remembered for it. Until then a link to one of
	// the sidecar's screens waits
	settled bool
}

// Closed unless something opens it.
func (self sidecarShellGate) open() bool {
	if self.testChannel {
		return self.beta == SidecarShellBetaMember && self.available
	}
	return self.available || self.developerAllowed && self.developer
}

// Takes the server's answer to a read, or its failure, for the sign-in held now. A no closes the shell. A read that
// failed says nothing: the last answer stands, so the tabs stay while the server can't be reached (UI-86).
func (self *sidecarShellGate) answer(available bool, err error) {
	self.settled = true
	if err == nil {
		self.available = available
	}
}

// Starts a sign-in's answers from the one remembered for it. In a test channel only a member's yes is remembered.
func (self *sidecarShellGate) restart(remembered bool) {
	self.available = remembered
	self.settled = remembered
	self.beta = SidecarShellBetaNone
	if remembered {
		self.beta = SidecarShellBetaMember
	}
}

// A test channel's account that may ask or waits, or is admitted where the server is not open yet: the tabs show and
// Burner and Bot explain.
func (self sidecarShellGate) preview() bool {
	return self.testChannel && !self.open() && (self.beta == SidecarShellBetaOffered || self.beta == SidecarShellBetaMember)
}

// Whether the server's answer counts: always but in a test channel, where it is asked for a member alone.
func (self sidecarShellGate) asksAvailable() bool {
	return !self.testChannel || self.beta == SidecarShellBetaMember
}

// A tab's place and the first screen it draws.
type sidecarShellPlace struct {
	tabId    string
	screenId string
}

// The bar's tabs in order, and whether each shows its title. Closed, the shipped app's four, icons alone.
func (self sidecarShellGate) places() (places []sidecarShellPlace, titled bool) {
	switch {
	case self.open():
		return []sidecarShellPlace{
			{SidecarShellTabConnect, SidecarShellScreenConnect},
			{SidecarShellTabBurner, SidecarShellScreenBurner},
			{SidecarShellTabBot, SidecarShellScreenBot},
			{SidecarShellTabSupport, SidecarShellScreenConversation},
			{SidecarShellTabAccount, SidecarShellScreenAccount},
		}, true
	case self.preview():
		return []sidecarShellPlace{
			{SidecarShellTabConnect, SidecarShellScreenConnect},
			{SidecarShellTabBurner, SidecarShellScreenBurnerExplainer},
			{SidecarShellTabBot, SidecarShellScreenBotExplainer},
			{SidecarShellTabSupport, SidecarShellScreenSurvey},
			{SidecarShellTabAccount, SidecarShellScreenAccount},
		}, true
	default:
		return []sidecarShellPlace{
			{SidecarShellTabConnect, SidecarShellScreenConnect},
			{SidecarShellTabAccount, SidecarShellScreenAccount},
			{SidecarShellTabLeaderboard, SidecarShellScreenLeaderboard},
			{SidecarShellTabSupport, SidecarShellScreenSurvey},
		}, false
	}
}

// The tab to show once the bar's tabs changed: the same one where it is still there, else Connect.
func (self sidecarShellGate) tabAfterChange(selectedTabId string) string {
	places, _ := self.places()
	if slices.ContainsFunc(places, func(place sidecarShellPlace) bool { return place.tabId == selectedTabId }) {
		return selectedTabId
	}
	return SidecarShellTabConnect
}

// What a tap on tappedTabId does while selectedTabId shows, atRoot while it shows its first screen.
func sidecarShellTap(selectedTabId string, tappedTabId string, atRoot bool) string {
	switch {
	case selectedTabId != tappedTabId:
		return SidecarShellTapOpen
	case !atRoot:
		return SidecarShellTapPopToRoot
	case tappedTabId == SidecarShellTabConnect:
		return SidecarShellTapFoldDrawer
	default:
		return SidecarShellTapNone
	}
}

// The tab a screen selects when it is reached by any way, as back or a link; "" for a screen that keeps the selected
// one. Leaderboard is a tab of its own only in the closed shell, where its tab is tapped and never reached another way.
func sidecarShellTabForScreen(screenId string) string {
	switch screenId {
	case SidecarShellScreenConnect:
		return SidecarShellTabConnect
	case SidecarShellScreenBurner, SidecarShellScreenBurnerExplainer:
		return SidecarShellTabBurner
	case SidecarShellScreenBot, SidecarShellScreenBotExplainer:
		return SidecarShellTabBot
	case SidecarShellScreenConversation, SidecarShellScreenSurvey:
		return SidecarShellTabSupport
	case SidecarShellScreenAccount:
		return SidecarShellTabAccount
	default:
		return ""
	}
}

// Where a link lands: a tab, and the screens put on it in order. An empty tab keeps the selected one.
type sidecarShellLanding struct {
	tabId string
	// the tab is reached as a tap on it reaches it, so Connect's drawer folds; else it shows as it was left
	tap       bool
	screenIds []string
	// the last screen is opened once: where it already shows, of the same item, it stays
	once bool
	// what the last screen shows, "" for a screen that is one
	itemId string
	// of a session on another device: its holder as OpenHarnessThreadViewController has it, and its run
	harnessId string
	runId     string
}

// Where link lands: a home screen widget's, a notification's or a campaign email's name for a place, the same in every
// app. A place the shell has only while it is open lands on Connect while it is closed, as a notification still shown
// after it closed. A name no one knows shows Connect as it was left.
func (self sidecarShellGate) landing(link string) sidecarShellLanding {
	open := self.open()
	connect := sidecarShellLanding{tabId: SidecarShellTabConnect, tap: true}
	account := func(screenIds ...string) sidecarShellLanding {
		return sidecarShellLanding{tabId: SidecarShellTabAccount, screenIds: screenIds}
	}
	// a mail's link can be opened twice, and while its page shows
	once := func(landing sidecarShellLanding) sidecarShellLanding {
		landing.once = 0 < len(landing.screenIds)
		return landing
	}
	if step, ok := strings.CutPrefix(link, sidecarShellLinkOnboardingPrefix); ok {
		switch step {
		case "connect":
			return connect
		case "widgets":
			return once(account(SidecarShellScreenWidgets))
		case "offer":
			return once(account(SidecarShellScreenUpgradeForEmail))
		case "feedback":
			return once(self.survey())
		}
		return sidecarShellLanding{tabId: SidecarShellTabConnect}
	}
	if sectionId, ok := strings.CutPrefix(link, sidecarShellLinkOpenPrefix); ok {
		if !sidecarShellIsSection(sectionId) {
			return sidecarShellLanding{tabId: SidecarShellTabConnect}
		}
		// the section's tab in any bar that has it: the preview's Burner and Bot explain, and Support is the survey's tab
		// until the shell opens
		if self.tabAfterChange(sectionId) != sectionId {
			return connect
		}
		return sidecarShellLanding{tabId: sectionId}
	}
	if id, ok := strings.CutPrefix(link, sidecarShellLinkProgramPrefix); ok {
		// the text comes from outside the app: only an id opens a page
		programId, err := ParseId(id)
		if !open || err != nil {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabBot, screenIds: []string{SidecarShellScreenProgram}, itemId: programId.String(), once: true}
	}
	if text, ok := strings.CutPrefix(link, sidecarShellLinkSessionPrefix); ok {
		ids := []string{}
		for part := range strings.SplitSeq(text, "/") {
			if id, err := ParseId(part); err == nil {
				ids = append(ids, id.String())
			}
		}
		if !open || len(ids) != 3 || strings.Count(text, "/") != 2 {
			return connect
		}
		return sidecarShellLanding{
			tabId: SidecarShellTabBot, screenIds: []string{SidecarShellScreenSession}, once: true,
			harnessId: sidecarShellDeviceHarnessPrefix + ids[0], itemId: ids[1], runId: ids[2],
		}
	}
	if id, ok := strings.CutPrefix(link, sidecarShellLinkApprovalPrefix); ok {
		approvalId, err := ParseId(id)
		if !open || err != nil {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabAccount, screenIds: []string{SidecarShellScreenApproval}, itemId: approvalId.String(), once: true}
	}
	if id, ok := strings.CutPrefix(link, sidecarShellLinkAnswerPrefix); ok {
		requestId, err := ParseId(id)
		if !open || err != nil {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabAccount, screenIds: []string{SidecarShellScreenTeamProjects}, itemId: requestId.String(), once: true}
	}
	if id, ok := strings.CutPrefix(link, sidecarShellLinkMailPrefix); ok {
		messageId := sidecarShellMailMessageId(id)
		if !open || messageId == "" {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabBurner, screenIds: []string{SidecarShellScreenMailMessage}, itemId: messageId, once: true}
	}
	switch link {
	case "connect":
		return connect
	case "upgrade":
		connect.screenIds = []string{SidecarShellScreenUpgradeForBalance}
		return connect
	case "earnings_key":
		return sidecarShellLanding{screenIds: []string{SidecarShellScreenEarningsKey}}
	case "subscription":
		// the trial's reminder: Settings, where the plan row shows the trial
		return account(SidecarShellScreenSettings)
	case sidecarShellLinkNetworkName:
		return once(account(SidecarShellScreenNetworkName))
	case sidecarShellLinkNeedsYou:
		if !open {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabBot, screenIds: []string{SidecarShellScreenNeedsYou}, once: true}
	case sidecarShellLinkApprovals:
		if !open {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabAccount, screenIds: []string{SidecarShellScreenApprovals}, once: true}
	case sidecarShellLinkInbox:
		if !open {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabBurner}
	case "support":
		if !open {
			return connect
		}
		return sidecarShellLanding{tabId: SidecarShellTabSupport}
	case "provider_locations":
		return sidecarShellLanding{tabId: SidecarShellTabConnect, screenIds: []string{SidecarShellScreenProviderLocations}}
	case "contract_stats":
		return sidecarShellLanding{tabId: SidecarShellTabConnect, screenIds: []string{SidecarShellScreenContractStats}}
	default:
		return sidecarShellLanding{tabId: SidecarShellTabConnect}
	}
}

// A message's id as the core writes it, <yyyymm>/<id>, "" for any other text.
func sidecarShellMailMessageId(text string) string {
	month, idText, _ := strings.Cut(text, "/")
	id, err := ParseId(idText)
	if err != nil || len(month) != 6 || strings.Trim(month, "0123456789") != "" {
		return ""
	}
	return month + "/" + id.String()
}

// Whether a link can mean this section: a tab's id, but for Connect's, which has a link of its own, and Leaderboard's.
func sidecarShellIsSection(sectionId string) bool {
	switch sectionId {
	case SidecarShellTabBurner, SidecarShellTabBot, SidecarShellTabSupport, SidecarShellTabAccount:
		return true
	}
	return false
}

// The section a web address or one of the apps' own links means, a SidecarShellTab* value: Burner, Bot, Support or
// Account; "" for any other address. It needs no sign-in: the app keeps the answer until IsSettled, then asks Land for
// "open_" and the section. These mean one, with or without a slash at the end:
//
//   - https://ur.io/app/burner, and the same under a language of two letters, https://ur.io/de/app/burner
//   - urnetwork://open/burner, and ur://open/burner on Android
//
// The address comes from outside the app, so each form is matched as it is written: nothing is decoded, and another
// host, a port or a name before the host is another address. The query and the fragment are never read, since a
// sign-in's code can be there; an app must not log or show them either.
func SidecarShellSectionForAddress(address string) string {
	address, _, _ = strings.Cut(address, "#")
	address, _, _ = strings.Cut(address, "?")
	scheme, rest, _ := strings.Cut(address, "://")
	host, path, _ := strings.Cut(rest, "/")
	host = strings.ToLower(host)
	path = strings.TrimSuffix(path, "/")
	sectionId := ""
	switch strings.ToLower(scheme) {
	case "urnetwork", "ur":
		if host == "open" {
			sectionId = path
		}
	case "https":
		if host != "ur.io" {
			return ""
		}
		if language, inLanguage, ok := strings.Cut(path, "/"); ok && sidecarShellIsLanguage(language) {
			path = inLanguage
		}
		if inApp, ok := strings.CutPrefix(path, "app/"); ok {
			sectionId = inApp
		}
	}
	if !sidecarShellIsSection(sectionId) {
		return ""
	}
	return sectionId
}

// A language's part of ur.io's paths: two small letters.
func sidecarShellIsLanguage(part string) bool {
	return len(part) == 2 && 'a' <= part[0] && part[0] <= 'z' && 'a' <= part[1] && part[1] <= 'z'
}

// Where the survey is: Account's Settings while the shell is open (Q-UI-16), else the Support tab, whose screen it is. A
// second one on Account would not show what an email's link filled in: the tab's own screen takes that.
func (self sidecarShellGate) survey() sidecarShellLanding {
	if !self.open() {
		return sidecarShellLanding{tabId: SidecarShellTabSupport}
	}
	return sidecarShellLanding{tabId: SidecarShellTabAccount, screenIds: []string{SidecarShellScreenSettings, SidecarShellScreenSurvey}}
}

// Account's rows, each with the area whose state it shows; "" for a row no area gates. The preview's bar has no
// Leaderboard, so Account keeps that row alone.
func (self sidecarShellGate) accountRows() []sidecarShellRow {
	leaderboard := sidecarShellRow{id: SidecarShellRowLeaderboard}
	switch {
	case self.open():
		return []sidecarShellRow{
			leaderboard,
			{id: SidecarShellRowComputeBalance, areaId: "compute"},
			{id: SidecarShellRowTeam, areaId: "team"},
			{id: SidecarShellRowBridge, areaId: "bridge"},
			{id: SidecarShellRowConnectedApps, areaId: "connected_apps"},
			{id: SidecarShellRowPlans},
			// it opens on its own screen: Areas answers not_built for storage, whose sdk calls the core doesn't know of
			{id: SidecarShellRowStorage},
		}
	case self.preview():
		return []sidecarShellRow{leaderboard}
	default:
		return nil
	}
}

// Settings' rows: the sidecar's while the shell is open, with those that Account's short list has no place for and the
// survey, whose tab the conversation took. An app leaves out a row it has no page or switch for.
func (self sidecarShellGate) settingsRows() []sidecarShellRow {
	if !self.open() {
		return nil
	}
	return []sidecarShellRow{
		{id: SidecarShellRowPendingApprovals, groupId: SidecarShellGroupApprovals},
		{id: SidecarShellRowAutomaticApprovals, groupId: SidecarShellGroupApprovals},
		{id: SidecarShellRowLastingApprovals, groupId: SidecarShellGroupApprovals},
		{id: SidecarShellRowModelProviders, groupId: SidecarShellGroupApprovals},
		{id: SidecarShellRowPrivacy, groupId: SidecarShellGroupPrivacy},
		{id: SidecarShellRowDisclosures, groupId: SidecarShellGroupPrivacy},
		{id: SidecarShellRowNotices, groupId: SidecarShellGroupPrivacy},
		{id: SidecarShellRowOtherDevices, groupId: SidecarShellGroupDevices},
		{id: SidecarShellRowRecoveryCode, groupId: SidecarShellGroupDevices},
		{id: SidecarShellRowConnectedServices, groupId: SidecarShellGroupDevices},
		{id: SidecarShellRowCalendars, groupId: SidecarShellGroupDevices},
		{id: SidecarShellRowAgents, groupId: SidecarShellGroupAgents},
		{id: SidecarShellRowModels, groupId: SidecarShellGroupAgents},
		{id: SidecarShellRowMemory, groupId: SidecarShellGroupAgents},
		{id: SidecarShellRowDefaultMentor, groupId: SidecarShellGroupAgents},
		{id: SidecarShellRowProvider, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowBlockedLocations, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowBalanceCodes, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowEmbed, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowWidgets, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowExtenders, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowCheckIp, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowReview, groupId: SidecarShellGroupMore},
		{id: SidecarShellRowSurvey},
	}
}

// A row, the area whose state it shows, and the group it is under.
type sidecarShellRow struct {
	id      string
	areaId  string
	groupId string
}

// An unread count as a source answers it.
type sidecarShellCount struct {
	// answered: a count that did not read is not a zero, and draws nothing
	known bool
	count int64
	// the count stopped at a bound, so there may be more
	partial bool
}

// What a badge draws: nothing at zero or while the count is unknown, and at most 99, with a plus where there are more.
func (self sidecarShellCount) badge() (count int64, over bool) {
	switch {
	case !self.known || self.count <= 0:
		return 0, false
	case sidecarShellBadgeMaxCount < self.count:
		return sidecarShellBadgeMaxCount, true
	default:
		return self.count, self.partial
	}
}

// The migration bar's action for its kind (ST1): the design's Move, Open and Review. A phone's store can't be moved
// yet, so there it opens the page that says so.
func sidecarShellBarAction(kindId string, phone bool) string {
	switch kindId {
	case "waiting", "countdown":
		if phone {
			return SidecarShellBarActionOpen
		}
		return SidecarShellBarActionMove
	case "moving":
		return SidecarShellBarActionOpen
	case "skipped":
		if phone {
			return SidecarShellBarActionOpen
		}
		return SidecarShellBarActionReview
	default:
		return SidecarShellBarActionNone
	}
}
