//go:build sidecar_alone

// Whether one app is enough (sidecar DESIGN.md, INTEGRATION.md): a person who has only this app, with a new account and an
// empty device, does everything a feature needs in it.
//
// A journey is one function for every app (apps_test.go). Each app in it is a process of its own, app/ built with that app's
// tags or the released ur, started as the app starts it. They all work with one server of ours, run beside these tests by
// the server's sidecare2e.TestAloneWorld (world_test.go).
//
// A journey installs nothing that the app doesn't: no gate, approver, ACL, clock or folder picker of the test's. Only what
// a platform supplies is here: the key store, the person's yes or no to its prompt, files and the network.
package alone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The file in which the running server says where it is, absolute.
const worldEnv = "URNETWORK_ALONE_WORLD"

// The folder with the built programs, absolute: app-ios, app-android, app-mac, app-desktop, app-browser and ur.
const programsEnv = "URNETWORK_ALONE_PROGRAMS"

// Flags for the apps' programs, such as -v=2, for a journey that fails without saying why.
const appFlagsEnv = "URNETWORK_ALONE_APP_FLAGS"

// a folder for the whole logs of the apps whose journey failed
const logsEnv = "URNETWORK_ALONE_LOGS"

// Our server, and what reaches a person outside their device: their mail, a payment's arrival and the days that pass.
type World struct {
	HostName    string `json:"host_name"`
	ApiUrl      string `json:"api_url"`
	PlatformUrl string `json:"platform_url"`
	CaFile      string `json:"ca_file"`
	ControlUrl  string `json:"control_url"`
	// the authorities that a device's platform trusts, "" where nothing of the internet is there (world_model_test.go)
	TrustFile string `json:"trust_file"`
	// what the server writes, beside the file that says where it is
	logPath string
}

// One watch for all journeys of this program, and one end.
var worldWatched, worldGone sync.Once

func openWorld(t *testing.T) *World {
	t.Helper()
	path := os.Getenv(worldEnv)
	if path == "" {
		t.Fatal("no server runs beside this test: set " + worldEnv)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	world := &World{}
	if err := json.Unmarshal(encoded, world); err != nil {
		t.Fatal(err)
	}
	world.logPath = filepath.Join(filepath.Dir(path), "log")
	worldWatched.Do(func() {
		go func() {
			for range time.Tick(time.Second) {
				world.endIfGone()
			}
		}()
	})
	return world
}

// Ends this program where our server has ended, and shows how that did: no journey can pass any more, and each of them would only
// fail for want of the server. A server that is slow still stands.
func (self *World) endIfGone() {
	control, err := url.Parse(self.ControlUrl)
	if err != nil {
		return
	}
	connection, err := net.DialTimeout("tcp", control.Host, time.Second)
	if err == nil {
		connection.Close()
		return
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return
	}
	worldGone.Do(func() {
		fmt.Printf("\nthe server ended by itself: the journeys stop here. The end of its log:\n%s\n", serverLogEnd(self.logPath))
		os.Exit(1)
	})
}

// What a server that failed wrote from its failure on, or the end of what it wrote.
func serverLogEnd(path string) string {
	text, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	from := max(0, len(text)-8<<10)
	for _, failure := range []string{"\npanic: ", "\nfatal error: "} {
		if at := bytes.LastIndex(text, []byte(failure)); 0 <= at {
			from = at + 1
			break
		}
	}
	return string(text[from:min(len(text), from+8<<10)])
}

func (self *World) ask(t *testing.T, path string, values url.Values) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, self.ControlUrl+path+"?"+values.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		self.endIfGone()
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("%s: %s %s (%v)", path, response.Status, body, err)
	}
	return string(body)
}

// The code in the last mail to address.
func (self *World) code(t *testing.T, address string) string {
	t.Helper()
	return self.ask(t, "/code", url.Values{"address": {address}})
}

// A plan of the account's. A new account has Community.
type Plan string

const (
	Community Plan = "community"
	Pro       Plan = "pro"
	// The smallest compute plan, which has Pro in it. Of a person's plans only these keep the storage with us, where a second
	// device finds it (decisions 1365 and 1493). Its purchase is TestJourneyBuysAComputePlan's, and its credits aren't here.
	Compute Plan = "compute"
)

func (self *World) pay(t *testing.T, networkId string, plan Plan) {
	t.Helper()
	self.ask(t, "/pay", url.Values{"network_id": {networkId}, "plan": {string(plan)}})
}

// Makes the account days older, for what the server allows only later.
func (self *World) age(t *testing.T, networkId string, days int) {
	t.Helper()
	self.ask(t, "/age", url.Values{"network_id": {networkId}, "days": {fmt.Sprint(days)}})
}

// The payment for the Team arrives, on the page that somebody opened for it. Nobody else's does.
func (self *World) payTeam(t *testing.T, networkId string) {
	t.Helper()
	self.ask(t, "/pay-team", url.Values{"network_id": {networkId}})
}
