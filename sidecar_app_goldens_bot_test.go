//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// AN-4's second half (sdk-ui-goldens-bot): the app goldens of Listeners, Team, Models, Harness, Calendar and Compute
// under testdata/app/<surface>/<case>.json, each written by the SDK call its README row names, so a field that moves,
// is renamed, is dropped or changes type fails here before an app's decoder meets it. Each golden is the call's whole
// answer, compared byte for byte with checkAppGolden (sidecar_app_goldens_test.go), on synthetic values only: no golden
// holds a secret, a token or a real address. A refusal the call answers as JSON has its own golden; one it answers as
// an error is asserted as an error with an empty answer. The cases are listed once, in appBotGoldens, which the README
// and the files must match. Agents, Compute's Spend and Charges, and Listeners' other shapes wait for the tracks that
// change them (sdk-ui-agents, sdk-ui-spend, sdk-ui-bridge); Storage, Programs and Enclaves have no call yet, and the
// README names them missing.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestAppListenersListGolden(t *testing.T) {
	const request = `{"include_own_view":false}`
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 2))
	deviceId, err := sidecar.ParseId("019a7c2e-5b1d-7f3a-9c4e-0d2b8a6f1e30")
	if err != nil {
		t.Fatal(err)
	}
	// Pin the viewer and the configured device before the first read.
	world.sidecarId = deviceId
	world.viewNetwork.config.Devices[0].SidecarId = deviceId
	local := world.wrapper()
	localJSON, err := local.List(request)
	if err != nil {
		t.Fatalf("list local Listeners: %v", err)
	}
	var list sidecar.ListenersAppList
	if err := json.Unmarshal([]byte(localJSON), &list); err != nil {
		t.Fatal(err)
	}
	if list.V != sidecar.ListenersAppListVersion || list.Disclosure != sidecar.ListenersAppDisclosureAcknowledged ||
		len(list.Devices) != 1 || list.Devices[0] == nil || list.Devices[0].Sidecar != deviceId.String() ||
		list.Devices[0].Whose != string(sidecar.ListenersGroupThisDevice) {
		t.Fatalf("want the acknowledged list for the configured device, got %s", localJSON)
	}

	methods := sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component: func(*sidecar.DaemonCall) (*sidecar.ListenersComponent, error) {
			return world.component, nil
		},
	}).Methods()
	view := slices.IndexFunc(methods, func(method *sidecar.DaemonMethod) bool {
		return method.Name == sidecar.DaemonMethodListenersView
	})
	if view < 0 {
		t.Fatal("the daemon did not register its Listeners view")
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		if name != sidecar.DaemonMethodListenersView || confirmed {
			return nil, fmt.Errorf("unexpected daemon call %s with confirmation %t", name, confirmed)
		}
		return methods[view].Handler(ctx, &sidecar.DaemonCall{
			Hello:  &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params,
		})
	}
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	remoteJSON, err := remote.List(request)
	if err != nil {
		t.Fatalf("list Listeners through the daemon: %v", err)
	}
	if remoteJSON != localJSON {
		t.Fatalf("the daemon list differs from the local list\ngot\n%s\nwant\n%s", remoteJSON, localJSON)
	}
	if answer, err := remote.List(`{"include_own_view":"yes"}`); answer != "" || !errors.Is(err, errSidecarListenersRequest) {
		t.Fatalf("invalid List options answered %q and %v", answer, err)
	}
	if calls := daemon.taken(); len(calls) != 1 {
		t.Fatalf("want one daemon view call, got %d", len(calls))
	}
	checkAppGolden(t, "Listeners list", "testdata/app/listeners/list-this-device.json", localJSON)
}

// One golden of the bot half: its file under the sdk root and the call that writes it, as the README's row names it.
type appBotGolden struct {
	file string
	call string
}

// The surfaces of the bot half, each a directory under testdata/app holding only the goldens appBotGoldens lists.
func appBotGoldenSurfaces() []string {
	return []string{"listeners", "team", "models", "harness", "calendar", "compute"}
}

// Every golden of the bot half, in the README's order.
func appBotGoldens() []*appBotGolden {
	return []*appBotGolden{
		{file: "testdata/app/listeners/list-this-device.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/team/state-team-admin.json", call: `Sidecar.Team().State()`},
		{file: "testdata/app/team/state-no-credential.json", call: `Sidecar.Team().State()`},
		{file: "testdata/app/team/invite-refused-credential.json", call: `Sidecar.Team().Invite({"email":"priya@team-test.example"})`},
		{file: "testdata/app/models/catalog.json", call: `Sidecar.Models().Catalog()`},
		{file: "testdata/app/models/recommended.json", call: `Sidecar.Models().Recommended()`},
		{file: "testdata/app/models/recommended-none-fits.json", call: `Sidecar.Models().Recommended()`},
		{file: "testdata/app/models/settings.json", call: `Sidecar.Models().Settings()`},
		{file: "testdata/app/harness/agents.json", call: `Sidecar.Harness().Agents()`},
		{file: "testdata/app/harness/runs-with-tree.json", call: `Sidecar.Harness().Runs({"run":"<run>","tree":true})`},
		{file: "testdata/app/calendar/links.json", call: `Sidecar.Calendar().Links()`},
		{file: "testdata/app/calendar/links-for-member-refused.json", call: `Sidecar.Calendar().LinksForMember("<member>")`},
		{file: "testdata/app/calendar/list.json", call: `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22","calendar":"personal"})`},
		{file: "testdata/app/calendar/list-refused-no-link.json", call: `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22"})`},
		{file: "testdata/app/compute/balance.json", call: `Sidecar.Compute().Balance()`},
		{file: "testdata/app/compute/balance-refused.json", call: `Sidecar.Compute().Balance()`},
		{file: "testdata/app/compute/packs-not-buyable.json", call: `Sidecar.Compute().Packs("google_play")`},
		{file: "testdata/app/compute/terms.json", call: `Sidecar.Compute().Terms()`},
	}
}

// The case's golden file of name: its file, failing the test where appBotGoldens has no such case.
func appBotGoldenFile(t *testing.T, name string) string {
	t.Helper()
	for _, golden := range appBotGoldens() {
		if filepath.Base(golden.file) == name {
			return golden.file
		}
	}
	t.Fatalf("no bot golden case %s", name)
	return ""
}

// Team's state for a team network whose person is an Admin, every part read with the person's sign-in from the team
// test server, the roles from the verified config: the members, the removal the config still owes, the devices
// without their connections' hosts, the keys and clients, the domain and the zone. No token reaches the answer.
func TestAppTeamStateGolden(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{
		network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true, signedKnown: true,
		roles: map[sidecar.Id]string{
			teamTestSidecarId(t, teamTestMemberId):      "admin",
			teamTestSidecarId(t, teamTestOtherMemberId): "auditor",
			teamTestSidecarId(t, teamTestOwedMemberId):  "member",
		},
	}
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, _, clientJwt := newTestTeamWithApi(t, server, core, networkJwt)
	team.refresh()
	stateJson, err := team.State()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stateJson, networkJwt) || strings.Contains(stateJson, clientJwt) {
		t.Fatal("the Team state holds a token")
	}
	state := teamTestRead(t, team)
	if !state.Team || state.Role != "admin" || len(state.Unavailable) != 0 || len(state.Members) != 2 {
		t.Fatalf("want the Admin's whole team state, got %s", stateJson)
	}
	checkAppGolden(t, "Team state", appBotGoldenFile(t, "state-team-admin.json"), stateJson)
}

// Team's refusals: the state without a network credential names the credential, and an action without one answers
// its refusal JSON, ok false with the credential code, with no error.
func TestAppTeamRefusalGoldens(t *testing.T) {
	team := newTestTeam(t, &testTeamCore{})
	team.refresh()
	stateJson, err := team.State()
	if err != nil {
		t.Fatal(err)
	}
	state := teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); state.SignedIn || network == nil || network.Code != sidecarTeamCodeCredential {
		t.Fatalf("want the state naming the credential, got %s", stateJson)
	}
	checkAppGolden(t, "Team state without a credential", appBotGoldenFile(t, "state-no-credential.json"), stateJson)

	inviteJson, err := team.Invite(`{"email":"priya@team-test.example"}`)
	if err != nil {
		t.Fatal(err)
	}
	answer := teamTestAnswerOf(t)(inviteJson, nil)
	if answer["ok"] != false || answer["code"] != sidecarTeamCodeCredential {
		t.Fatalf("want the credential refusal, got %s", inviteJson)
	}
	checkAppGolden(t, "Team invite refused", appBotGoldenFile(t, "invite-refused-credential.json"), inviteJson)
}

// Models' answers on the remote backend from the daemon's own types: the catalog with a local, a TEE and two search
// rows, the recommendation and none fitting, and the person's models key. A Sidecar with no core answers an error
// and no JSON. That the local core's catalog is the same JSON as the daemon's is TestModelsCatalogJson's.
func TestAppModelsGoldens(t *testing.T) {
	listing := testModelsListing()
	listing.Search = []sidecar.InferModelsSearchEntry{
		{Name: "search/parallel/fast", Provider: "parallel", Label: sidecar.ComputeLabelNone, UsdPerSearch: "0.012",
			Disclosure: "A synthetic summary of the parallel search disclosure."},
	}
	none := testModelsListing()
	none.Recommended = ""
	settings := &sidecar.InferModelsSettings{
		Default: "chutes-qwen3.8-27b-tee-high", Allow: []string{"chutes-*", "local-*"}, TeeOnly: true, SignInMail: "withhold",
		Harness: map[string]map[string]string{"pi": {"fast": "local-gemma-4-e2b-off", "smart": "chutes-qwen3.8-27b-tee-high"}},
		Agents:  map[string]string{"planner": "chutes-qwen3.8-27b-tee-high"},
	}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecarControlMethodModelsList:     {listing, listing, none},
		sidecarControlMethodModelsSettings: {settings},
	})
	models := testModelsRemote(t, daemon)

	catalogJson, err := models.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models catalog", appBotGoldenFile(t, "catalog.json"), catalogJson)
	recommendedJson, err := models.Recommended()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models recommendation", appBotGoldenFile(t, "recommended.json"), recommendedJson)
	noneJson, err := models.Recommended()
	if err != nil {
		t.Fatal(err)
	}
	recommendation := &sidecarModelsRecommendation{}
	if err := json.Unmarshal([]byte(noneJson), recommendation); err != nil || recommendation.Name != "" || recommendation.Reason != sidecarModelsNoneFits {
		t.Fatalf("want none fitting, got %s: %v", noneJson, err)
	}
	checkAppGolden(t, "Models recommendation, none fitting", appBotGoldenFile(t, "recommended-none-fits.json"), noneJson)
	settingsJson, err := models.Settings()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models settings", appBotGoldenFile(t, "settings.json"), settingsJson)

	if answer, err := newSidecarModels(&sidecarComputeArgs{}).Catalog(); answer != "" || !errors.Is(err, errSidecarModelsNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// Harness's answers: the agents on the remote backend after NewAgent, as the daemon's harness.agent replied, and the
// run view with a run's tree on the local view over a run history with fixed ids. A filter the view does not read
// answers an error and no JSON.
func TestAppHarnessGoldens(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodHarnessAgent: &sidecarControlHarnessAgentReply{
		Agent: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d", Name: "planner", Run: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c3e",
		Model: "chutes-qwen3.8-27b-tee-high", Created: true,
	}})
	remote, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if agentId, err := remote.NewAgent(`{"name":"planner","model":"chutes-qwen3.8-27b-tee-high"}`); err != nil || agentId != "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d" {
		t.Fatalf("NewAgent answered %q and %v", agentId, err)
	}
	agentsJson, err := remote.Agents()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Harness agents", appBotGoldenFile(t, "agents.json"), agentsJson)

	world := newSidecarHarnessTestWorld(t, nil, true)
	runId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c3e")
	continued := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c4f")
	nodeId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c50")
	agentId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d")
	logId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c61")
	deviceId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c72")
	firstMillis := time.Date(2026, time.December, 14, 9, 0, 0, 0, time.UTC).UnixMilli()
	world.view.history = &sidecarHarnessTestHistory{sizes: &sidecar.SessionSizes{
		LogId: logId,
		Runs: []*sidecar.SessionRunSize{{RunId: runId, AgentId: &agentId, AgentLabel: "planner", Model: "chutes-qwen3.8-27b-tee-high",
			WriterSidecarId: deviceId, ContinuesRunId: &continued, FirstMillis: firstMillis, LastMillis: firstMillis + 90_000,
			NodeCount: 12, NodeByteCount: 9000, BlobCount: 2, BlobByteCount: 16 << 20}},
		ByAgent:        []*sidecar.SessionSizeGroup{{Id: agentId, RunCount: 1, NodeByteCount: 9000, BlobByteCount: 16 << 20}},
		ByDevice:       []*sidecar.SessionSizeGroup{{Id: deviceId, RunCount: 1, NodeByteCount: 9000, BlobByteCount: 16 << 20}},
		NodeByteCount:  9000,
		BlobByteCount:  16 << 20,
		VaultByteCount: 4096,
		Caps: &sidecar.SessionCapState{StorageLimit: 20 << 20, NetworkCap: 64 << 20, NetworkUsed: 16<<20 + 9000, MemberShare: 0.25,
			MemberCap: 16 << 20, MemberUsed: 16<<20 + 9000, AtMemberCap: true, Warning: sidecar.SessionCapMember, ExpiryNeed: 4 << 20,
			CheckedMillis: firstMillis + 120_000},
		Tree: []*sidecar.SessionTreeNode{{NodeId: &nodeId, Type: sidecar.SessionNodeMessage, State: sidecar.RecordEntryLive,
			ByteCount: 750, PartCount: 2, PrunedPartCount: 1}},
	}}
	runsJson, err := world.view.Runs(`{"run":"` + runId.String() + `","tree":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Harness runs", appBotGoldenFile(t, "runs-with-tree.json"), runsJson)
	if answer, err := world.view.Runs(`{"unknown":true}`); answer != "" || !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("a filter the view does not read answered %q and %v", answer, err)
	}
}

// Calendar's answers on the remote backend from the daemon's own types: the links, by host alone, and a week's
// events; the list's refusal with no link, which is an answer and not an error; and the native member-bound read's
// refusal without an admission. A Sidecar with no core answers an error and no JSON.
func TestAppCalendarGoldens(t *testing.T) {
	views := testSidecarCalendarViews()
	views[0].RepoId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d01")
	views[1].RepoId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d02")
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkLs: views,
		sidecarControlMethodCalendarList: &sidecar.CalendarListResult{
			Kind:      sidecar.CalendarToolList,
			Calendars: []*sidecar.CalendarListedCalendar{{Label: "personal", Host: "caldav.calendar.example", Writable: true, Default: true}},
			Events: []*sidecar.CalendarListedEvent{{Calendar: "personal", Uid: "standup@calendar.example", Title: "Standup",
				Start: "2026-12-15T09:00:00Z", End: "2026-12-15T09:15:00Z", Attendees: 3}},
		},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon})
	linksJson, err := calendar.Links()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(linksJson, testSidecarCalendarSecret) {
		t.Fatal("the links hold a secret")
	}
	checkAppGolden(t, "Calendar links", appBotGoldenFile(t, "links.json"), linksJson)
	listJson, err := calendar.List(`{"start":"2026-12-15","end":"2026-12-22","calendar":"personal"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar list", appBotGoldenFile(t, "list.json"), listJson)

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarList: &sidecar.DaemonCalendarRefusalReply{
		Refusal: &sidecar.DaemonCalendarRefusal{Code: string(sidecar.CalendarCodeNoLink)}}})
	refusedJson, err := newSidecarCalendar(&sidecarComputeArgs{remote: refused}).List(`{"start":"2026-12-15","end":"2026-12-22"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar list refused", appBotGoldenFile(t, "list-refused-no-link.json"), refusedJson)

	native := newSidecarCalendar(&sidecarComputeArgs{local: &sidecar.Sidecar{}})
	memberJson, err := native.LinksForMember("019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d03")
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar member links refused", appBotGoldenFile(t, "links-for-member-refused.json"), memberJson)

	if answer, err := newSidecarCalendar(&sidecarComputeArgs{}).Links(); answer != "" || !errors.Is(err, errSidecarCalendarNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// Compute's answers on the remote backend from the daemon's own types: the balance, the balance refused with its
// code, which is an answer and not an error, the packs of a person who may not buy, with no products and why, and
// the terms. A Sidecar with no core answers an error and no JSON. That the core's answers are the same JSON as the
// daemon's is TestSidecarComputeJsonShapes'.
func TestAppComputeGoldens(t *testing.T) {
	terms := testComputeTerms()
	terms.Accepted[0].MemberId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1e01")
	balance := testComputeBalance(false, true)
	payerId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1e02")
	market, err := sidecar.ParseComputeMarket("google_play")
	if err != nil {
		t.Fatal(err)
	}
	indexerDaysLeft := int64(12)
	balance.AutoRenew = &sidecar.ComputeAutoRenew{
		Threshold: &sidecar.ComputeThreshold{On: true, BelowNanoUsd: 1_000_000_000, PackCredits: 10, MonthLimitNanoUsd: 50_000_000_000,
			PayerMemberId: &payerId, TopUpsToday: 1, MonthNanoUsd: 10_000_000_000},
		Monthly: &sidecar.ComputeMonthly{On: false, Market: market},
	}
	balance.IndexerDaysLeft = &indexerDaysLeft
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance: balance,
		sidecarControlMethodComputeTerms:   terms,
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	balanceJson, err := compute.Balance()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute balance", appBotGoldenFile(t, "balance.json"), balanceJson)
	packsJson, err := compute.Packs("google_play")
	if err != nil {
		t.Fatal(err)
	}
	packs := &sidecarComputePacks{}
	if err := json.Unmarshal([]byte(packsJson), packs); err != nil || packs.MayBuy || len(packs.Packs) != 0 {
		t.Fatalf("want no products for a person who may not buy, got %s: %v", packsJson, err)
	}
	checkAppGolden(t, "Compute packs, not buyable", appBotGoldenFile(t, "packs-not-buyable.json"), packsJson)
	termsJson, err := compute.Terms()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute terms", appBotGoldenFile(t, "terms.json"), termsJson)

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: &sidecarComputeRefusalReply{
		Refusal: &sidecarComputeRefusal{Code: "may_not_buy", RetryAfterMs: 1500}}})
	refusedJson, err := newSidecarCompute(&sidecarComputeArgs{remote: refused}).Balance()
	if err != nil {
		t.Fatal(err)
	}
	if refusal := sidecarComputeRemoteRefusal(refusedJson); refusal == nil || refusal.Code != "may_not_buy" {
		t.Fatalf("want the refusal answered, got %s", refusedJson)
	}
	checkAppGolden(t, "Compute balance refused", appBotGoldenFile(t, "balance-refused.json"), refusedJson)

	if answer, err := newSidecarCompute(&sidecarComputeArgs{}).Balance(); answer != "" || !errors.Is(err, errSidecarComputeNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// The README's table rows: each golden file it names, with the call beside it.
func appGoldenReadmeRows(t *testing.T) map[string]string {
	t.Helper()
	readme, err := os.ReadFile("testdata/app/README.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	row := regexp.MustCompile("^\\| `([^`]+)` \\| `([^`]+)` \\|")
	for _, line := range strings.Split(string(readme), "\n") {
		if match := row.FindStringSubmatch(line); match != nil {
			rows["testdata/app/"+match[1]] = match[2]
		}
	}
	return rows
}

// Every case of the bot half is present: its golden file exists and the README names it with its call; each bot
// surface's directory holds no golden the list does not name; and every golden file the README names, of either half,
// exists.
func TestAppBotGoldensListed(t *testing.T) {
	rows := appGoldenReadmeRows(t)
	listed := map[string]bool{}
	for _, golden := range appBotGoldens() {
		listed[golden.file] = true
		if _, err := os.Stat(golden.file); err != nil {
			t.Errorf("the case %s has no golden: %v", golden.file, err)
		}
		if call, ok := rows[golden.file]; !ok || call != golden.call {
			t.Errorf("the README names %s with the call %q, want %q", golden.file, call, golden.call)
		}
	}
	for _, surface := range appBotGoldenSurfaces() {
		files, err := filepath.Glob(filepath.Join("testdata/app", surface, "*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Errorf("the surface %s has no golden", surface)
		}
		for _, file := range files {
			if !listed[filepath.ToSlash(file)] {
				t.Errorf("%s is no listed case", file)
			}
		}
	}
	for file := range rows {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the README names %s, which does not exist: %v", file, err)
		}
	}
}

// A JSON value with its object members in their written order, so a test can plant one change in a golden and write
// every other byte back as it was.
type appGoldenValue struct {
	// a scalar's JSON text; empty for an object or an array
	scalar string
	object bool
	// an object's member names and their values, in order
	names   []string
	members []*appGoldenValue
	array   bool
	items   []*appGoldenValue
}

// The value data holds, which must be one JSON value.
func appGoldenParse(data []byte) (*appGoldenValue, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := appGoldenParseValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one value: %v", err)
	}
	return value, nil
}

// The next value decoder reads.
func appGoldenParseValue(decoder *json.Decoder) (*appGoldenValue, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case json.Delim:
		value := &appGoldenValue{}
		switch token {
		case '{':
			value.object = true
			for decoder.More() {
				nameToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				name, ok := nameToken.(string)
				if !ok {
					return nil, fmt.Errorf("a member named %v", nameToken)
				}
				member, err := appGoldenParseValue(decoder)
				if err != nil {
					return nil, err
				}
				value.names = append(value.names, name)
				value.members = append(value.members, member)
			}
		case '[':
			value.array = true
			for decoder.More() {
				item, err := appGoldenParseValue(decoder)
				if err != nil {
					return nil, err
				}
				value.items = append(value.items, item)
			}
		default:
			return nil, fmt.Errorf("an unexpected %v", token)
		}
		// the closing delimiter
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		return value, nil
	case string:
		encoded, err := json.Marshal(token)
		if err != nil {
			return nil, err
		}
		return &appGoldenValue{scalar: string(encoded)}, nil
	case json.Number:
		return &appGoldenValue{scalar: token.String()}, nil
	case bool:
		return &appGoldenValue{scalar: strconv.FormatBool(token)}, nil
	case nil:
		return &appGoldenValue{scalar: "null"}, nil
	}
	return nil, fmt.Errorf("an unexpected token %v", token)
}

// The value as compact JSON, its members in order.
func (self *appGoldenValue) encode(out *bytes.Buffer) error {
	switch {
	case self.object:
		out.WriteByte('{')
		for i, name := range self.names {
			if 0 < i {
				out.WriteByte(',')
			}
			encoded, err := json.Marshal(name)
			if err != nil {
				return err
			}
			out.Write(encoded)
			out.WriteByte(':')
			if err := self.members[i].encode(out); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case self.array:
		out.WriteByte('[')
		for i, item := range self.items {
			if 0 < i {
				out.WriteByte(',')
			}
			if err := item.encode(out); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	default:
		out.WriteString(self.scalar)
	}
	return nil
}

// The first value, depth first, for which visit answers true.
func (self *appGoldenValue) find(visit func(*appGoldenValue) bool) *appGoldenValue {
	if visit(self) {
		return self
	}
	for _, child := range slices.Concat(self.members, self.items) {
		if found := child.find(visit); found != nil {
			return found
		}
	}
	return nil
}

// The bytes checkAppGolden compares an answer by: its JSON indented two spaces, one newline after.
func appGoldenFormat(answer []byte) ([]byte, error) {
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, answer, "", "  "); err != nil {
		return nil, err
	}
	formatted.WriteByte('\n')
	return formatted.Bytes(), nil
}

// A change a golden must catch, planted in a fresh parse: change answers false where the golden has nothing to plant
// it in, which only a change not required of every golden may.
type appGoldenPlant struct {
	name     string
	required bool
	change   func(*appGoldenValue) bool
}

// The changes the goldens must catch. Every golden has a member to retype, rename and drop; one whose objects each
// hold a single member (a refusal's {"refusal": {"code"}}) has no order to move.
func appGoldenPlants() []*appGoldenPlant {
	firstMember := func(value *appGoldenValue) bool { return value.object && 0 < len(value.names) }
	return []*appGoldenPlant{
		{name: "a field changes type", required: true, change: func(root *appGoldenValue) bool {
			leaf := root.find(func(value *appGoldenValue) bool { return value.scalar != "" })
			if leaf == nil {
				return false
			}
			if strings.HasPrefix(leaf.scalar, `"`) {
				leaf.scalar = "1"
			} else {
				leaf.scalar = strconv.Quote(leaf.scalar)
			}
			return true
		}},
		{name: "a field is renamed", required: true, change: func(root *appGoldenValue) bool {
			object := root.find(firstMember)
			if object == nil {
				return false
			}
			object.names[0] += "_renamed"
			return true
		}},
		{name: "a field moves", change: func(root *appGoldenValue) bool {
			object := root.find(func(value *appGoldenValue) bool { return value.object && 1 < len(value.names) })
			if object == nil {
				return false
			}
			object.names[0], object.names[1] = object.names[1], object.names[0]
			object.members[0], object.members[1] = object.members[1], object.members[0]
			return true
		}},
		{name: "a field is dropped", required: true, change: func(root *appGoldenValue) bool {
			object := root.find(firstMember)
			if object == nil {
				return false
			}
			object.names, object.members = object.names[1:], object.members[1:]
			return true
		}},
	}
}

// Every bot golden fails a planted change: written back unchanged it is the same bytes, so the comparison is exact,
// and with one field retyped, renamed or dropped, or two moved where an object holds two, it is not. Each change is
// planted in some golden.
func TestAppBotGoldensFailPlantedChanges(t *testing.T) {
	planted := map[string]int{}
	for _, golden := range appBotGoldens() {
		want, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		for _, plant := range appGoldenPlants() {
			root, err := appGoldenParse(want)
			if err != nil {
				t.Fatalf("%s does not parse: %v", golden.file, err)
			}
			var unchanged bytes.Buffer
			if err := root.encode(&unchanged); err != nil {
				t.Fatal(err)
			}
			if again, err := appGoldenFormat(unchanged.Bytes()); err != nil || !bytes.Equal(again, want) {
				t.Fatalf("%s written back differs: %v\n%s", golden.file, err, again)
			}
			if !plant.change(root) {
				if plant.required {
					t.Errorf("%s has nowhere to plant %s", golden.file, plant.name)
				}
				continue
			}
			var changed bytes.Buffer
			if err := root.encode(&changed); err != nil {
				t.Fatal(err)
			}
			got, err := appGoldenFormat(changed.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(got, want) {
				t.Errorf("%s did not catch %s", golden.file, plant.name)
			}
			planted[plant.name] += 1
		}
	}
	for _, plant := range appGoldenPlants() {
		if planted[plant.name] == 0 {
			t.Errorf("no golden had room for %s", plant.name)
		}
	}
}

// The address ranges a golden may name: the overlay's shared range and the documentation ranges.
func appGoldenSyntheticPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
}

// No bot golden holds a token, a secret or a real address: no JWT or bearer, no key block, none of the tests'
// canaries, every IP address in the overlay's or a documentation range, and every mail address at an example domain.
func TestAppBotGoldensHoldNoSecret(t *testing.T) {
	never := []string{"eyJ", "Bearer ", "BEGIN ", testSidecarCalendarSecret, "app-password"}
	ipv4 := regexp.MustCompile(`\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b`)
	mail := regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9.-]+)`)
	for _, golden := range appBotGoldens() {
		data, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, needle := range never {
			if strings.Contains(text, needle) {
				t.Errorf("%s holds %q", golden.file, needle)
			}
		}
		for _, found := range ipv4.FindAllString(text, -1) {
			address, err := netip.ParseAddr(found)
			if err != nil {
				continue
			}
			if !slices.ContainsFunc(appGoldenSyntheticPrefixes(), func(prefix netip.Prefix) bool { return prefix.Contains(address) }) {
				t.Errorf("%s names the address %s, outside the synthetic ranges", golden.file, found)
			}
		}
		for _, match := range mail.FindAllStringSubmatch(text, -1) {
			if !strings.HasSuffix(match[1], ".example") {
				t.Errorf("%s names the mail address %s, not at an example domain", golden.file, match[0])
			}
		}
	}
}
