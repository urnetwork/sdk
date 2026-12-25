//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What a browser shows of the network's lists (sidecar_bridge_page.go; owner
// decision 1165): never itself, no link but a public name's, and no rule or
// sign-in that could be changed here; and the page follows the lists with nothing
// to acknowledge, since it tells nobody anything.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestSidecarBridgePageListsWhatABrowserMayUse(t *testing.T) {
	list := &sidecar.ListenersAppList{V: sidecar.ListenersAppListVersion, Lists: sidecar.ListenersAppListsAll, Devices: []*sidecar.ListenersAppDevice{
		{Sidecar: "browser", Whose: sidecarBridgeThisDevice, Online: true},
		{Sidecar: "server", Name: "server", Whose: "tagged", Online: true, Entries: []*sidecar.ListenersAppEntry{
			{Kind: "tls", Proto: "tcp", Port: 443, Name: "shop.example", Address: "shop.example:443", Badge: "reachable", Openable: true, OpenUrl: "https://shop.example:443"},
			{Kind: "socket", Proto: "tcp", Port: 8080, Address: "100.64.0.5:8080", Badge: "reachable", Openable: true, OpenUrl: "http://100.64.0.5:8080"},
			{Kind: "socket", Proto: "tcp", Port: 8443, Address: "100.64.0.5:8443", Badge: "reachable", Openable: true, OpenUrl: "https://100.64.0.5:8443"},
			{Kind: "socket", Proto: "tcp", Port: 5432, Address: "100.64.0.5:5432", Badge: "blocked", Rule: "a rule", Ask: true},
		}},
	}}
	listJson, err := json.Marshal(sidecarBridgePageList(list))
	if err != nil {
		t.Fatal(err)
	}
	answer, err := sidecarBridgeAnswerOf(listJson, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(answer.Devices) != 1 || answer.Devices[0].Sidecar != "server" || len(answer.Devices[0].shown) != 4 {
		t.Fatalf("shown as %s", listJson)
	}
	for i := range answer.Devices[0].shown {
		row := answer.Devices[0].shown[i].row(answer.Devices[0])
		if row.CanOpen != (row.KindId == "tls") || !row.CanCopy || row.CanAskAccess {
			t.Errorf("port %d opens %t, copies %t and asks %t", row.Port, row.CanOpen, row.CanCopy, row.CanAskAccess)
		}
	}
	// what the core holds is as it was
	if len(list.Devices) != 2 || !list.Devices[1].Entries[1].Openable || !list.Devices[1].Entries[3].Ask {
		t.Fatal("the core's own answer was changed")
	}
}

// The network's lists were there, and their view ended: the page hides them and says that Bridge isn't available, where
// a read that only failed would keep the last list.
func TestSidecarBridgePageHidesTheListsOfAViewThatIsOver(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(`{"sidecar":"server","whose":"tagged","online":true,"entries":[]}`))
		view := openTestBridgeView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadContent {
			t.Fatalf("read as %+v", read)
		}
		source.set(true, func(source *testBridgeSource) {
			source.listErr = sidecarBridgePageError(fmt.Errorf("the lists: %w", sidecar.ErrListenersViewOver))
		})
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadUnavailable || len(view.devices.rows) != 0 {
			t.Fatalf("read as %+v with %d devices", read, len(view.devices.rows))
		}
		if err := errors.New("no answer"); sidecarBridgePageError(err) != err {
			t.Fatal("a read that failed is not a view that is over")
		}
	})
}

func TestSidecarBridgePageAddsARuleOnlyWithAPasskey(t *testing.T) {
	plan := &sidecar.ListenersRulePlan{V: sidecar.ListenersRulePlanVersion, PlanId: "plan", Rule: "a rule", MayEdit: true}
	planJson, err := json.Marshal(sidecarBridgePagePlan(plan, false))
	if err != nil {
		t.Fatal(err)
	}
	read, err := sidecarBridgePlanOf(planJson)
	if err != nil || read.canAdd() || read.PlanId != "" || read.Rule != "a rule" {
		t.Fatalf("the page's plan: %+v, %v", read, err)
	}
	if planJson, err = json.Marshal(sidecarBridgePagePlan(plan, true)); err != nil {
		t.Fatal(err)
	}
	if read, err := sidecarBridgePlanOf(planJson); err != nil || !read.canAdd() || read.PlanId != "plan" {
		t.Errorf("with the person's passkey the plan is %+v, %v", read, err)
	}
	if !plan.MayEdit || plan.PlanId != "plan" {
		t.Fatal("the core's own plan was changed")
	}
}

func TestSidecarBridgePageChangesNoSignIn(t *testing.T) {
	stateJson, err := json.Marshal(sidecarBridgePageNames(&sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{{
		Name: "tls/443/shop.example", Host: "shop.example", Port: 443, Url: "https://shop.example", Published: true, Granted: true, Agreed: true,
		Audience: SidecarBridgeAudienceMembers, AppMode: "http", VisitorPays: SidecarBridgePayOff, Invites: []string{"dana@example.com"},
	}}}))
	if err != nil {
		t.Fatal(err)
	}
	name, err := sidecarBridgeNameOf(stateJson, "tls/443/shop.example")
	if err != nil || name == nil {
		t.Fatalf("read as %+v, %v", name, err)
	}
	if name.writer || name.fixed(time.UnixMilli(1)) != SidecarBridgeFixedNotPublisher || name.Audience != SidecarBridgeAudienceMembers || len(name.Invites) != 1 {
		t.Fatalf("the page's name: %+v", name)
	}
}

// The lists are followed at once and the text of what publishing tells is neither read nor asked for; a follow that
// fails is tried again with Refresh.
func TestSidecarBridgePageFollowsWithNothingToAcknowledge(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(`{"sidecar":"server","whose":"tagged","online":true,"entries":[]}`))
		source.reads, source.text, source.id = true, nil, ""
		source.followErr = &sidecarReadError{offline: true}
		view := openTestBridgeView(t, ownerCtx, source)
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveUnknown || source.listeners() != 0 {
			t.Fatalf("followed as %+v", live)
		}
		source.set(false, func(source *testBridgeSource) { source.followErr = nil })
		view.Refresh()
		sidecarViewSettle()
		live := view.GetSnapshot().Live
		if live.StateId != SidecarBridgeLiveOn || live.Disclosure != nil || live.CanAcknowledge || source.listeners() != 1 {
			t.Fatalf("followed as %+v, by %d", live, source.listeners())
		}
		source.set(true, func(source *testBridgeSource) {
			source.listJson = testBridgeList(`{"sidecar":"server","whose":"tagged","online":true,"entries":[` + testBridgeEntry("socket", 80, `,"badge":"reachable"`) + `]}`)
		})
		sidecarViewSettle()
		if view.devices.rows[0].PortCount != 1 {
			t.Fatalf("a change is not shown: %+v", view.devices.rows[0])
		}
		source.stateLock.Lock()
		defer source.stateLock.Unlock()
		if source.textCount != 0 || len(source.acts) != 0 {
			t.Fatalf("the text was read %d times, and %v done", source.textCount, source.acts)
		}
	})
}
