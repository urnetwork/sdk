//go:build !ios_extension && !js

// A google or microsoft calendar's connection from the app (sidecar_calendar_connect.go; MAILCAL-M13-12): the request
// read strictly into a new connection of the form's service with the calendar feature alone, or the one existing
// connection named; every act refused before anything is read without a core or a browser seam, as Connections'
// acts are. Synthetic values only.

package sdk

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A new connection takes the form's service and the calendar feature alone, with the label, exit and App Link asked
// for; a named connection is taken alone; a form other than google and microsoft, an unknown field, or a connection
// named beside a new one's fields is refused.
func TestSidecarCalendarConnectRequest(t *testing.T) {
	for _, c := range []struct {
		json    string
		service string
		label   string
		appLink bool
		named   string
	}{
		{json: `{"form":"google"}`, service: "google"},
		{json: `{"form":"microsoft","label":"work","egress":"direct","app_link":true}`, service: "microsoft", label: "work", appLink: true},
		{json: `{"form":"google","connection":"personal"}`, named: "personal"},
	} {
		request, err := sidecarCalendarConnectOf(c.json)
		if err != nil {
			t.Fatalf("%s: %v", c.json, err)
		}
		if request.Connection != c.named {
			t.Errorf("%s: the connection named: %q", c.json, request.Connection)
		}
		if c.named != "" {
			continue
		}
		connect := request.connectRequest()
		if connect.Service != c.service || !slices.Equal(connect.Features, []string{"calendar"}) || connect.Label != c.label ||
			connect.AppLink != c.appLink {
			t.Errorf("%s: %+v", c.json, connect)
		}
	}
	for _, refused := range []string{
		`{"form":"caldav"}`,
		`{"form":"ics"}`,
		`{}`,
		`{"form":"google","secret":"planted-secret"}`,
		`{"form":"google","connection":"personal","label":"work"}`,
		`{"form":"google","connection":"personal","app_link":true}`,
		`{"form":"microsoft","connection":"work","egress":"direct"}`,
		`not json`,
	} {
		if _, err := sidecarCalendarConnectOf(refused); !errors.Is(err, errSidecarCalendarRequest) {
			t.Errorf("%s: %v", refused, err)
		}
	}
}

// Without a core Connect answers ErrSidecarComputeNotBuilt; with one, in process or a desktop's daemon, but no browser seam
// it is refused before anything is read, and calls no daemon; a malformed request is refused before either; an unenrolled core refuses the
// sign-in, and reads no connection to name.
func TestSidecarCalendarConnectRefusesFailClosed(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	for _, c := range []struct {
		owner *Sidecar
		want  error
	}{{owner: &Sidecar{}, want: ErrSidecarComputeNotBuilt}, {owner: &Sidecar{remote: daemon}, want: errSidecarConnectNoHost}} {
		calendar := c.owner.Calendar()
		for _, request := range []string{`{"form":"google"}`, `{"form":"microsoft","connection":"work"}`} {
			if err := calendar.Connect(request, nil); !errors.Is(err, c.want) {
				t.Errorf("%s without a local core: %v, want %v", request, err, c.want)
			}
		}
		if err := calendar.Connect(`{"form":"caldav"}`, nil); !errors.Is(err, errSidecarCalendarRequest) {
			t.Errorf("a caldav connect: %v", err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Errorf("unexpected remote calls: %+v", calls)
	}

	local := newTestSidecarWorld(t).open(t)
	calendar := local.Calendar()
	for _, request := range []string{`{"form":"google"}`, `{"form":"microsoft","connection":"work"}`} {
		if err := calendar.Connect(request, nil); !errors.Is(err, errSidecarConnectNoHost) {
			t.Errorf("%s without a browser seam: %v", request, err)
		}
	}
	host := &testSidecarConnectHost{}
	local.SetConnectHost(host)
	if err := calendar.Connect(`{"form":"google","token":"planted-token"}`, nil); !errors.Is(err, errSidecarCalendarRequest) {
		t.Errorf("a request with a field it does not take: %v", err)
	}
	if err := calendar.Connect(`{"form":"google"}`, nil); !errors.Is(err, sidecar.ErrSidecarNoIdentity) &&
		!errors.Is(err, sidecar.ErrComputeComponentUnavailable) && !errors.Is(err, sidecar.ErrConnectRefused) {
		t.Errorf("an unenrolled Sidecar's connect: %v", err)
	}
	err := calendar.Connect(`{"form":"microsoft","connection":"work"}`, nil)
	var refusal *sidecarCalendarRefusalError
	if !errors.Is(err, sidecar.ErrSidecarNoIdentity) && !errors.Is(err, sidecar.ErrComputeComponentUnavailable) &&
		!(errors.As(err, &refusal) && refusal.code == sidecar.DaemonCalendarCodeNoConnection) {
		t.Errorf("an unenrolled Sidecar's connection named: %v", err)
	}
	if len(host.opened) != 0 || len(host.authorized) != 0 {
		t.Errorf("the browser seam was handed %d pages and %d authorizations", len(host.opened), len(host.authorized))
	}
}

// On a desktop's daemon a new connection, and one the person has, given the calendar feature, are signed in by the daemon;
// one of another service, or none of that label, begins nothing.
func TestSidecarCalendarConnectThroughTheDaemon(t *testing.T) {
	view := &sidecar.ConnectionView{RepoId: sidecar.NewId(), ConnectionStatus: sidecar.ConnectionStatus{Label: "work", Service: "microsoft"}}
	daemon := &testConnectionsRemote{
		testModelsDaemon: newTestModelsDaemon(map[string][]any{
			sidecar.DaemonMethodConnectionsShow: {view, view, testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotFound)},
		}),
		page:  &sidecar.DaemonConnectionBrowser{Url: "https://login.microsoft.example/authorize"},
		reply: &sidecar.DaemonConnectionConnected{Connection: view, FeaturesOff: []string{}},
	}
	owner := &Sidecar{remote: daemon}
	owner.SetConnectHost(&testSidecarConnectHost{})
	calendar := owner.Calendar()
	for index, c := range []struct {
		request string
		want    *sidecar.DaemonConnectionConnectParams
	}{
		{request: `{"form":"microsoft","connection":"work"}`, want: &sidecar.DaemonConnectionConnectParams{Network: daemon.network(),
			Purpose: sidecar.ConnectPurposeAddFeature, Label: "work", Features: []string{"calendar"}}},
		{request: `{"form":"google","label":"home"}`, want: &sidecar.DaemonConnectionConnectParams{Network: daemon.network(),
			Purpose: sidecar.ConnectPurposeNew, Service: "google", Label: "home", Features: []string{"calendar"}}},
	} {
		listener := newTestSidecarConnectEnded()
		if err := calendar.Connect(c.request, listener); err != nil {
			t.Fatalf("%s: %v", c.request, err)
		}
		if ended := <-listener.ended; !strings.Contains(ended, `"label":"work"`) {
			t.Fatalf("%s ended as %s", c.request, ended)
		}
		want, err := json.Marshal(c.want)
		if err != nil {
			t.Fatal(err)
		}
		if len(daemon.methods) != index+1 || daemon.methods[index] != sidecar.DaemonMethodConnectionsConnect || string(daemon.params[index]) != string(want) {
			t.Fatalf("%s sent %v %s, want %s", c.request, daemon.methods, daemon.params[index], want)
		}
	}
	for _, request := range []string{`{"form":"google","connection":"work"}`, `{"form":"microsoft","connection":"nothing"}`} {
		var refusal *sidecarCalendarRefusalError
		if err := calendar.Connect(request, nil); !errors.As(err, &refusal) || refusal.code != sidecar.DaemonCalendarCodeNoConnection {
			t.Errorf("%s: %v", request, err)
		}
	}
	asked := &sidecar.DaemonConnectionLabelParams{}
	shown := daemon.taken(sidecar.DaemonMethodConnectionsShow)
	if len(shown) != 3 || json.Unmarshal(shown[2].params, asked) != nil || asked.Label != "nothing" || asked.Network != daemon.network() || len(daemon.methods) != 2 {
		t.Errorf("the daemon read %+v and signed in %v", shown, daemon.methods)
	}
}
