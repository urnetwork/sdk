//go:build !ios_extension && !sidecar_page

package sdk

// The shell's rules as tables, ported from Android's TopLevelTabsTest and SidecarAppGateTest with the code.

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// The three bars an app can show.
var (
	testShellClosed  = sidecarShellGate{}
	testShellOpen    = sidecarShellGate{available: true}
	testShellPreview = sidecarShellGate{testChannel: true, beta: SidecarShellBetaOffered}
)

func testShellTabIds(gate sidecarShellGate) []string {
	places, _ := gate.places()
	tabIds := []string{}
	for _, place := range places {
		tabIds = append(tabIds, place.tabId)
	}
	return tabIds
}

func testShellScreenIds(gate sidecarShellGate) []string {
	places, _ := gate.places()
	screenIds := []string{}
	for _, place := range places {
		screenIds = append(screenIds, place.screenId)
	}
	return screenIds
}

func TestSidecarShellGateOpens(t *testing.T) {
	for _, test := range []struct {
		name    string
		gate    sidecarShellGate
		open    bool
		preview bool
	}{
		{"closed at first", sidecarShellGate{}, false, false},
		{"the switch, where the build has one", sidecarShellGate{developerAllowed: true, developer: true}, true, false},
		{"a release build ignores a kept switch", sidecarShellGate{developer: true}, false, false},
		{"the network's availability, in any build", sidecarShellGate{available: true}, true, false},
		{"the switch and the availability are independent", sidecarShellGate{available: true, developerAllowed: true}, true, false},
		{"a test channel's member, where the server is open", sidecarShellGate{testChannel: true, beta: SidecarShellBetaMember, available: true}, true, false},
		{"a test channel's member, where it is not", sidecarShellGate{testChannel: true, beta: SidecarShellBetaMember}, false, true},
		{"a test channel's account that may ask", sidecarShellGate{testChannel: true, beta: SidecarShellBetaOffered}, false, true},
		{"a test channel ignores the switch", sidecarShellGate{testChannel: true, developerAllowed: true, developer: true}, false, false},
		{"a test channel ignores the availability", sidecarShellGate{testChannel: true, available: true}, false, false},
		{"an ordinary build ignores early access", sidecarShellGate{beta: SidecarShellBetaMember}, false, false},
		{"an ordinary build shows no preview", sidecarShellGate{beta: SidecarShellBetaOffered}, false, false},
		{"a beta state no one knows", sidecarShellGate{testChannel: true, beta: "vip"}, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			connect.AssertEqual(t, test.gate.open(), test.open)
			connect.AssertEqual(t, test.gate.preview(), test.preview)
		})
	}
}

func TestSidecarShellTabs(t *testing.T) {
	// closed: the shipped app's four, icons alone
	connect.AssertEqual(t, testShellTabIds(testShellClosed), []string{"connect", "account", "leaderboard", "support"})
	connect.AssertEqual(t, testShellScreenIds(testShellClosed), []string{"connect", "account", "leaderboard", "survey"})
	_, titled := testShellClosed.places()
	connect.AssertEqual(t, titled, false)
	// open: the design's five, with titles (Q-UI-18)
	connect.AssertEqual(t, testShellTabIds(testShellOpen), []string{"connect", "burner", "bot", "support", "account"})
	connect.AssertEqual(t, testShellScreenIds(testShellOpen), []string{"connect", "burner", "bot", "support_conversation", "account"})
	_, titled = testShellOpen.places()
	connect.AssertEqual(t, titled, true)
	// the preview looks like the shell, explains Burner and Bot, and keeps the survey
	connect.AssertEqual(t, testShellTabIds(testShellPreview), testShellTabIds(testShellOpen))
	connect.AssertEqual(t, testShellScreenIds(testShellPreview), []string{"connect", "burner_explainer", "bot_explainer", "survey", "account"})
	_, titled = testShellPreview.places()
	connect.AssertEqual(t, titled, true)
}

func TestSidecarShellTabAfterChange(t *testing.T) {
	for _, gate := range []sidecarShellGate{testShellClosed, testShellOpen, testShellPreview} {
		tabIds := testShellTabIds(gate)
		for _, tabId := range []string{"connect", "burner", "bot", "support", "account", "leaderboard", "", "no_such_tab"} {
			want := "connect"
			if slices.Contains(tabIds, tabId) {
				want = tabId
			}
			connect.AssertEqual(t, gate.tabAfterChange(tabId), want)
		}
	}
	// admitted or left, Burner and Bot stay selected and change what they draw
	connect.AssertEqual(t, testShellOpen.tabAfterChange("burner"), "burner")
	connect.AssertEqual(t, testShellPreview.tabAfterChange("bot"), "bot")
	connect.AssertEqual(t, testShellClosed.tabAfterChange("bot"), "connect")
	connect.AssertEqual(t, testShellOpen.tabAfterChange("leaderboard"), "connect")
}

func TestSidecarShellTap(t *testing.T) {
	tabIds := []string{"connect", "burner", "bot", "support", "account", "leaderboard"}
	for _, selected := range tabIds {
		for _, tapped := range tabIds {
			for _, atRoot := range []bool{true, false} {
				want := SidecarShellTapOpen
				if selected == tapped {
					switch {
					case !atRoot:
						want = SidecarShellTapPopToRoot
					case tapped == "connect":
						want = SidecarShellTapFoldDrawer
					default:
						want = SidecarShellTapNone
					}
				}
				connect.AssertEqual(t, sidecarShellTap(selected, tapped, atRoot), want)
			}
		}
	}
}

func TestSidecarShellTabForScreen(t *testing.T) {
	for screenId, tabId := range map[string]string{
		"connect": "connect", "burner": "burner", "burner_explainer": "burner", "bot": "bot", "bot_explainer": "bot",
		"support_conversation": "support", "survey": "support", "account": "account",
		// the rest keep the selected tab
		"leaderboard": "", "settings": "", "storage": "", "": "", "no_such_screen": "",
	} {
		connect.AssertEqual(t, sidecarShellTabForScreen(screenId), tabId)
	}
	// every tab's first screen selects it, but Leaderboard's, which only its own tab opens
	for _, gate := range []sidecarShellGate{testShellClosed, testShellOpen, testShellPreview} {
		places, _ := gate.places()
		for _, place := range places {
			if place.tabId != SidecarShellTabLeaderboard {
				connect.AssertEqual(t, sidecarShellTabForScreen(place.screenId), place.tabId)
			}
		}
	}
}

func TestSidecarShellLanding(t *testing.T) {
	for _, test := range []struct {
		link   string
		closed sidecarShellLanding
		open   sidecarShellLanding
	}{
		{"connect", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"onboarding_connect", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{
			"upgrade",
			sidecarShellLanding{tabId: "connect", tap: true, screenIds: []string{"upgrade_for_balance"}},
			sidecarShellLanding{tabId: "connect", tap: true, screenIds: []string{"upgrade_for_balance"}},
		},
		{"earnings_key", sidecarShellLanding{screenIds: []string{"earnings_key"}}, sidecarShellLanding{screenIds: []string{"earnings_key"}}},
		{
			"subscription",
			sidecarShellLanding{tabId: "account", screenIds: []string{"settings"}},
			sidecarShellLanding{tabId: "account", screenIds: []string{"settings"}},
		},
		{
			"onboarding_widgets",
			sidecarShellLanding{tabId: "account", screenIds: []string{"widgets"}, once: true},
			sidecarShellLanding{tabId: "account", screenIds: []string{"widgets"}, once: true},
		},
		{
			"onboarding_offer",
			sidecarShellLanding{tabId: "account", screenIds: []string{"upgrade_for_email"}, once: true},
			sidecarShellLanding{tabId: "account", screenIds: []string{"upgrade_for_email"}, once: true},
		},
		{
			"provider_locations",
			sidecarShellLanding{tabId: "connect", screenIds: []string{"provider_locations"}},
			sidecarShellLanding{tabId: "connect", screenIds: []string{"provider_locations"}},
		},
		{
			"contract_stats",
			sidecarShellLanding{tabId: "connect", screenIds: []string{"contract_stats"}},
			sidecarShellLanding{tabId: "connect", screenIds: []string{"contract_stats"}},
		},
		// the survey: the Support tab's screen today, Account's Settings in the shell (Q-UI-16)
		{
			"onboarding_feedback",
			sidecarShellLanding{tabId: "support"},
			sidecarShellLanding{tabId: "account", screenIds: []string{"settings", "survey"}, once: true},
		},
		// what only the shell posts, still shown after it closed
		{"support", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "support"}},
		{
			"needs_you",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{tabId: "bot", screenIds: []string{"needs_you"}, once: true},
		},
		{
			"program:01890a5d-ac96-774b-bcce-b302099a8057",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{tabId: "bot", screenIds: []string{"program"}, itemId: "01890a5d-ac96-774b-bcce-b302099a8057", once: true},
		},
		// no program's id
		{"program:", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"program:../settings", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		// what a notice of a wake opens
		{
			"approval:01890a5d-ac96-774b-bcce-b302099a8057",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{tabId: "account", screenIds: []string{"approval"}, itemId: "01890a5d-ac96-774b-bcce-b302099a8057", once: true},
		},
		{"approvals", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "account", screenIds: []string{"approvals"}, once: true}},
		{"inbox", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "burner"}},
		{
			"session:01890a5d-ac96-774b-bcce-b302099a8057/01890a5d-ac96-774b-bcce-b302099a8058/01890a5d-ac96-774b-bcce-b302099a8059",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{
				tabId: "bot", screenIds: []string{"session"}, once: true, harnessId: "device:01890a5d-ac96-774b-bcce-b302099a8057",
				itemId: "01890a5d-ac96-774b-bcce-b302099a8058", runId: "01890a5d-ac96-774b-bcce-b302099a8059",
			},
		},
		{"session:01890a5d-ac96-774b-bcce-b302099a8057", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"session:a/b/c", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"approval:approve", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{
			"mail:202612/01890a5d-ac96-774b-bcce-b302099a8057",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{tabId: "burner", screenIds: []string{"mail_message"}, itemId: "202612/01890a5d-ac96-774b-bcce-b302099a8057", once: true},
		},
		{
			"answer:01890a5d-ac96-774b-bcce-b302099a8057",
			sidecarShellLanding{tabId: "connect", tap: true},
			sidecarShellLanding{tabId: "account", screenIds: []string{"team_projects"}, itemId: "01890a5d-ac96-774b-bcce-b302099a8057", once: true},
		},
		{"answer:approved", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"mail:01890a5d-ac96-774b-bcce-b302099a8057", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{"mail:../../x/01890a5d-ac96-774b-bcce-b302099a8057", sidecarShellLanding{tabId: "connect", tap: true}, sidecarShellLanding{tabId: "connect", tap: true}},
		{
			"network_name",
			sidecarShellLanding{tabId: "account", screenIds: []string{"network_name"}, once: true},
			sidecarShellLanding{tabId: "account", screenIds: []string{"network_name"}, once: true},
		},
		// a name no one knows shows Connect as it was left
		{"no_such_link", sidecarShellLanding{tabId: "connect"}, sidecarShellLanding{tabId: "connect"}},
		{"onboarding_no_such_step", sidecarShellLanding{tabId: "connect"}, sidecarShellLanding{tabId: "connect"}},
		{"", sidecarShellLanding{tabId: "connect"}, sidecarShellLanding{tabId: "connect"}},
	} {
		t.Run(test.link, func(t *testing.T) {
			connect.AssertEqual(t, testShellClosed.landing(test.link), test.closed)
			connect.AssertEqual(t, testShellPreview.landing(test.link), test.closed)
			connect.AssertEqual(t, testShellOpen.landing(test.link), test.open)
			// a link never selects a tab the bar does not show
			for _, gate := range []sidecarShellGate{testShellClosed, testShellOpen, testShellPreview} {
				if tabId := gate.landing(test.link).tabId; tabId != "" {
					connect.AssertEqual(t, gate.tabAfterChange(tabId), tabId)
				}
			}
		})
	}
}

// A link to a section: its tab in every bar that has it, as it was left, and never an error where it has none.
func TestSidecarShellLandingOfASection(t *testing.T) {
	inPlace := func(tabId string) sidecarShellLanding { return sidecarShellLanding{tabId: tabId} }
	asATap := sidecarShellLanding{tabId: "connect", tap: true}
	for _, test := range []struct {
		link    string
		closed  sidecarShellLanding
		preview sidecarShellLanding
		open    sidecarShellLanding
	}{
		{"open_burner", asATap, inPlace("burner"), inPlace("burner")},
		{"open_bot", asATap, inPlace("bot"), inPlace("bot")},
		{"open_support", inPlace("support"), inPlace("support"), inPlace("support")},
		{"open_account", inPlace("account"), inPlace("account"), inPlace("account")},
		// no section of these links
		{"open_leaderboard", inPlace("connect"), inPlace("connect"), inPlace("connect")},
		{"open_connect", inPlace("connect"), inPlace("connect"), inPlace("connect")},
		{"open_", inPlace("connect"), inPlace("connect"), inPlace("connect")},
	} {
		t.Run(test.link, func(t *testing.T) {
			connect.AssertEqual(t, testShellClosed.landing(test.link), test.closed)
			connect.AssertEqual(t, testShellPreview.landing(test.link), test.preview)
			connect.AssertEqual(t, testShellOpen.landing(test.link), test.open)
			for _, gate := range []sidecarShellGate{testShellClosed, testShellOpen, testShellPreview} {
				tabId := gate.landing(test.link).tabId
				connect.AssertEqual(t, gate.tabAfterChange(tabId), tabId)
			}
		})
	}
}

func TestSidecarShellSectionForAddress(t *testing.T) {
	for _, sectionId := range []string{"burner", "bot", "support", "account"} {
		for _, address := range []string{
			"https://ur.io/app/" + sectionId,
			"https://ur.io/app/" + sectionId + "/",
			"https://ur.io/de/app/" + sectionId,
			"https://ur.io/zh/app/" + sectionId + "/",
			"HTTPS://UR.io/app/" + sectionId,
			"urnetwork://open/" + sectionId,
			"urnetwork://open/" + sectionId + "/",
			"URnetwork://Open/" + sectionId,
			"ur://open/" + sectionId,
			"ur://open/" + sectionId + "/",
			// what else is in a query or a fragment changes nothing, however long
			"https://ur.io/app/" + sectionId + "?auth_code=example&open=account#bot",
			"https://ur.io/app/" + sectionId + "#/app/bot?x",
			"https://ur.io/app/" + sectionId + "?x=" + strings.Repeat("a", 1<<20),
			"urnetwork://open/" + sectionId + "?id=example#x",
		} {
			if got := SidecarShellSectionForAddress(address); got != sectionId {
				t.Errorf("%.80s means %q, not %q", address, got, sectionId)
			}
		}
	}
	for _, address := range []string{
		"", "burner", "/app/burner", "app/burner", "open", "://", "https://", "https:", "?", "#", " https://ur.io/app/burner", "https://ur.io/app/burner ",
		"https:/ur.io/app/burner", "https:ur.io/app/burner", "//ur.io/app/burner", "urnetwork:open/burner", "\x00\xff",
		// pages ur.io keeps, and sections it has not
		"https://ur.io", "https://ur.io/", "https://ur.io/app", "https://ur.io/app/", "https://ur.io/de/app", "https://ur.io/burner", "https://ur.io/de/burner",
		"https://ur.io/app/connect", "https://ur.io/app/leaderboard", "https://ur.io/app/cli", "https://ur.io/app/burner/x", "https://ur.io/app/burners",
		"https://ur.io/app/Burner", "https://ur.io/APP/burner", "https://ur.io/app?open=burner",
		"https://ur.io/app/" + strings.Repeat("burner/", 1<<16), "https://ur.io/app/" + strings.Repeat("a", 1<<20),
		// no language
		"https://ur.io/d/app/burner", "https://ur.io/deu/app/burner", "https://ur.io/DE/app/burner", "https://ur.io/zh-hans/app/burner",
		"https://ur.io/../app/burner", "https://ur.io/12/app/burner", "https://ur.io/de/en/app/burner", "https://ur.io/\u00e9/app/burner",
		// slashes and letters written another way
		"https://ur.io//app/burner", "https://ur.io/app//burner", "https://ur.io/app/burner//", "https://ur.io/app/%62urner", "https://ur.io/app%2Fburner",
		"https://ur.io/app\\burner", "https://ur.io/app/./burner", "https://ur.io/app/bot/../burner", "https://ur.io/app/burner;x", "urnetwork://open//burner",
		// another host
		"https://ur.io@evil.example/app/burner", "https://x@ur.io/app/burner", "https://ur.io:444/app/burner", "https://ur.io:443/app/burner",
		"https://ur.io./app/burner", "https://ur.io.evil.example/app/burner", "https://evil-ur.io/app/burner", "https://app.ur.io/app/burner",
		"https://ur.io\\@evil.example/app/burner", "https://evil.example/https://ur.io/app/burner", "https://evil.example?https://ur.io/app/burner",
		"https:///app/burner", "https://open/burner", "urnetwork://ur.io/app/burner", "urnetwork://onboarding/connect", "urnetwork://widgets/connect",
		"urnetwork://open.x/burner", "urnetwork://open:1/burner", "urnetwork://x@open/burner",
		// another scheme
		"http://ur.io/app/burner", "http://ur.io/c?open=burner", "ftp://ur.io/app/burner", "javascript://ur.io/app/burner", "intent://open/burner",
		"urnetworks://open/burner", "xurnetwork://open/burner",
		// the own scheme with less or more than a section
		"urnetwork://open", "urnetwork://open/", "urnetwork://open?burner", "urnetwork://open/burner/x", "urnetwork://open/connect", "urnetwork://open/%62ot",
		"ur://open", "ur://open/", "ur://open/connect", "ur://open?burner", "ur://onboarding/connect", "ur://burner",
		// ur.io/c, which released Android apps claim, never carries a section
		"https://ur.io/c", "https://ur.io/c?open=burner", "https://ur.io/c?onboarding=connect", "https://ur.io/de/c?open=burner", "https://ur.io/cli?open=burner",
	} {
		if got := SidecarShellSectionForAddress(address); got != "" {
			t.Errorf("%.80q means %q", address, got)
		}
	}
}

func TestSidecarShellRows(t *testing.T) {
	ids := func(rows []sidecarShellRow) []string {
		rowIds := []string{}
		for _, row := range rows {
			rowIds = append(rowIds, row.id)
		}
		return rowIds
	}
	connect.AssertEqual(t, ids(testShellClosed.accountRows()), []string{})
	connect.AssertEqual(t, ids(testShellClosed.settingsRows()), []string{})
	connect.AssertEqual(t, ids(testShellPreview.accountRows()), []string{"leaderboard"})
	connect.AssertEqual(t, ids(testShellPreview.settingsRows()), []string{})
	connect.AssertEqual(t, ids(testShellOpen.accountRows()), []string{
		"leaderboard", "compute_balance", "team", "bridge", "connected_apps", "plans", "storage",
	})
	connect.AssertEqual(t, ids(testShellOpen.settingsRows()), []string{
		"pending_approvals", "automatic_approvals", "lasting_approvals", "model_providers",
		"privacy", "disclosures", "notices",
		"other_devices", "recovery_code", "connected_services", "calendars",
		"agents", "models", "memory", "default_mentor",
		"provider", "blocked_locations", "balance_codes", "embed", "widgets", "extenders", "check_ip", "review",
		"survey",
	})
	// a group's rows are together, so an app titles each group once
	groupIds := []string{}
	for _, row := range testShellOpen.settingsRows() {
		if len(groupIds) == 0 || groupIds[len(groupIds)-1] != row.groupId {
			groupIds = append(groupIds, row.groupId)
		}
	}
	connect.AssertEqual(t, groupIds, []string{"approvals", "privacy", "devices", "agents", "more", ""})
}

func TestSidecarShellBadge(t *testing.T) {
	for _, test := range []struct {
		name  string
		count sidecarShellCount
		draws int64
		over  bool
	}{
		{"unknown is not a zero, and draws nothing", sidecarShellCount{count: 4}, 0, false},
		{"none", sidecarShellCount{known: true}, 0, false},
		{"none so far", sidecarShellCount{known: true, partial: true}, 0, false},
		{"some", sidecarShellCount{known: true, count: 3}, 3, false},
		{"at least some", sidecarShellCount{known: true, count: 3, partial: true}, 3, true},
		{"the most", sidecarShellCount{known: true, count: 99}, 99, false},
		{"past the most", sidecarShellCount{known: true, count: 100}, 99, true},
		{"a bad count", sidecarShellCount{known: true, count: -1}, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			draws, over := test.count.badge()
			connect.AssertEqual(t, draws, test.draws)
			connect.AssertEqual(t, over, test.over)
		})
	}
}

func TestSidecarShellBarAction(t *testing.T) {
	for kindId, actionIds := range map[string][2]string{
		// a computer's, and a phone's, which can't move its store
		"waiting": {"move", "open"}, "countdown": {"move", "open"}, "skipped": {"review", "open"}, "moving": {"open", "open"},
		"none": {"", ""}, "": {"", ""}, "no_such_kind": {"", ""},
	} {
		connect.AssertEqual(t, sidecarShellBarAction(kindId, false), actionIds[0])
		connect.AssertEqual(t, sidecarShellBarAction(kindId, true), actionIds[1])
	}
}
