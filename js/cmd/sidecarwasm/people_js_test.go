//go:build js && wasm && (sidecar_http || sidecar_page)

// Two people of one network in one browser, each with a sidecar of their own, and a database that an earlier build named
// by the network alone, which stays its holder's. Run in Node on the fake IndexedDB by test/sidecarwasm_ops.test.ts.

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
)

// An api that binds every client and answers nothing else, until the test ends.
func installTestPageBindApi(t *testing.T) {
	t.Helper()
	previousTransport := http.DefaultTransport
	http.DefaultTransport = pageFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
		status, body := http.StatusNotFound, `{}`
		if request.Method == http.MethodPost && request.URL.Path == "/sidecar/bind" {
			status, body = http.StatusOK, `{"generation":1}`
		}
		header := http.Header{"Content-Type": {"application/json"}, sidecarworker.TlsGroupHeader: {sidecarworker.TlsGroupRequired}}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
}

// The client token api mints for who, the claims that name a person: a member_id, a user_id, or both.
func testPersonClientJwt(networkId sidecar.Id, clientId sidecar.Id, who string) string {
	now := time.Now()
	claims := fmt.Sprintf(`{"network_id":%q,"client_id":%q,"device_id":%q,"iat":%d,"exp":%d,"strict_exp":true,"admin_refused":true,"declares_no_egress":true%s}`,
		networkId, clientId, sidecar.NewId(), now.Unix(), now.Add(7*24*time.Hour).Unix(), who)
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"RS256"}`)) + "." + encode([]byte(claims)) + ".YQ"
}

// Opens memberId's sidecar of networkId in a Worker of its own, runs use on it, and closes it.
func testPersonWorker(t *testing.T, prefix string, networkId sidecar.Id, memberId sidecar.Id, use func(*pageNetwork)) error {
	t.Helper()
	worker := newPageWorker(context.Background())
	worker.databaseNamePrefix = prefix
	if _, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: memberId.String(), Urls: testPageServiceUrls()}); err != nil {
		return err
	}
	use(worker.current())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := worker.close(ctx); err != nil {
		t.Fatal(err)
	}
	return nil
}

// Enrolls the open network with a client whose token names who, and answers the client's id.
func testEnrollPerson(t *testing.T, network *pageNetwork, who string) string {
	t.Helper()
	clientId := sidecar.NewId()
	if err := network.local.EnrollPageClient(t.Context(), network.networkId, false, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
		return &sidecar.SidecarAuthClientResult{
			ClientId: clientId, ByClientJwt: testPersonClientJwt(network.networkId, clientId, who),
			AdminRefused: true, StrictExp: true, DeclaresNoEgress: true,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if held := testEnrolledClient(network); held != clientId.String() {
		t.Fatalf("enrolled %s, and the database holds %q", clientId, held)
	}
	return clientId.String()
}

// The client whose sidecar the open network's database holds, "" where nobody enrolled. It is written when a client
// enrolls; a sidecar id shows only once another device admitted it.
func testEnrolledClient(network *pageNetwork) string {
	for _, record := range network.instance.Networks() {
		if record.NetworkId == network.networkId {
			return record.ClientId.String()
		}
	}
	return ""
}

// The client a person's Worker finds, "" where nobody enrolled.
func testPersonClient(t *testing.T, prefix string, networkId sidecar.Id, memberId sidecar.Id) string {
	t.Helper()
	clientId := ""
	if err := testPersonWorker(t, prefix, networkId, memberId, func(network *pageNetwork) { clientId = testEnrolledClient(network) }); err != nil {
		t.Fatal(err)
	}
	return clientId
}

// Two people of one team, one after the other in one browser: whoever is second finds nothing of the first, whichever of
// them it is, and the first finds their own again.
func TestTwoPeopleOfOneNetworkShareNothing(t *testing.T) {
	control := testFakeIndexedDb(t)
	installTestPageBindApi(t)
	prefix, networkId := testDatabaseNamePrefix(t), sidecar.NewId()
	people := []sidecar.Id{sidecar.NewId(), sidecar.NewId()}
	found := []string{}
	for _, memberId := range people {
		if clientId := testPersonClient(t, prefix, networkId, memberId); clientId != "" {
			t.Fatalf("%s opened somebody's sidecar", memberId)
		}
		if err := testPersonWorker(t, prefix, networkId, memberId, func(network *pageNetwork) {
			found = append(found, testEnrollPerson(t, network, fmt.Sprintf(`,"user_id":%q,"member_id":%q`, sidecar.NewId(), memberId)))
		}); err != nil {
			t.Fatal(err)
		}
	}
	for index, memberId := range people {
		other := indexedDbMemberName(prefix, networkId, people[1-index])
		before := testDatabaseRecords(control, other)
		if clientId := testPersonClient(t, prefix, networkId, memberId); clientId != found[index] {
			t.Errorf("person %d came back to %q, theirs is %q", index, clientId, found[index])
		}
		if !testRecordsEqual(before, testDatabaseRecords(control, other)) {
			t.Errorf("person %d's visit wrote to the other's database", index)
		}
	}
}

// A client that names another member, or nobody, doesn't enroll in this person's database, whoever hands it to the
// Worker: nothing is bound and nothing is kept.
func TestWorkerRefusesAnotherMembersClient(t *testing.T) {
	installTestPageBindApi(t)
	networkId, clientId := sidecar.NewId(), sidecar.NewId()
	who := ""
	mint := js.FuncOf(func(js.Value, []js.Value) any {
		return js.Global().Get("Promise").Call("resolve", map[string]any{
			"client_id": clientId.String(), "by_client_jwt": testPersonClientJwt(networkId, clientId, who),
			"admin_refused": true, "strict_exp": true, "declares_no_egress": true,
		})
	})
	js.Global().Set("urnetworkSidecarMint", mint)
	t.Cleanup(func() {
		js.Global().Delete("urnetworkSidecarMint")
		mint.Release()
	})
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, networkId)
	for name, c := range map[string]string{
		"another member":            fmt.Sprintf(`,"user_id":%q,"member_id":%q`, testMemberId, sidecar.NewId()),
		"another personal sign-in":  fmt.Sprintf(`,"user_id":%q`, sidecar.NewId()),
		"a member with an empty id": fmt.Sprintf(`,"user_id":%q,"member_id":""`, testMemberId),
		"nobody":                    "",
	} {
		who = c
		reply := testPageReply(t, worker, `{"op":"enroll","id":"other","code":"one-time"}`)
		if reply.Ok || reply.Code != sidecarworker.CodeRefused {
			t.Errorf("%s: %+v", name, reply)
		}
		if held := testEnrolledClient(worker.current()); held != "" {
			t.Fatalf("%s enrolled as %s", name, held)
		}
	}
	who = fmt.Sprintf(`,"user_id":%q,"member_id":%q`, sidecar.NewId(), testMemberId)
	if reply := testPageReply(t, worker, `{"op":"enroll","id":"own","code":"one-time"}`); !reply.Ok || testEnrolledClient(worker.current()) != clientId.String() {
		t.Fatalf("their own client: %+v", reply)
	}
}

// Makes the database an earlier build would have: memberId's enrolled sidecar, under the name of the network alone. It
// answers the client it holds.
func testNetworkNamedDatabase(t *testing.T, control js.Value, prefix string, networkId sidecar.Id, memberId sidecar.Id, who string) string {
	t.Helper()
	clientId := ""
	if err := testPersonWorker(t, prefix, networkId, memberId, func(network *pageNetwork) {
		if who != "" {
			clientId = testEnrollPerson(t, network, who)
		}
	}); err != nil {
		t.Fatal(err)
	}
	databases, own := control.Get("databases"), indexedDbMemberName(prefix, networkId, memberId)
	databases.Call("set", indexedDbNetworkName(prefix, networkId), databases.Call("get", own))
	databases.Call("delete", own)
	return clientId
}

// A database named by the network alone goes on being used by the person its own token names, and nobody else opens it or
// changes a byte of it. An owner's personal network that became a team is still theirs, for a team's tokens name the owner
// as the member with the same id.
func TestNetworkNamedDatabaseStaysItsHolders(t *testing.T) {
	userId, memberId := sidecar.NewId(), sidecar.NewId()
	team := fmt.Sprintf(`,"user_id":%q,"member_id":%q`, userId, memberId)
	for _, c := range []struct {
		name  string
		who   string
		opens sidecar.Id
		loses bool
		finds bool
	}{
		{name: "its member", who: team, opens: memberId, finds: true},
		{name: "another member", who: team, opens: sidecar.NewId()},
		{name: "its member's user id, which is not the member", who: team, opens: userId},
		{name: "a personal network's owner", who: fmt.Sprintf(`,"user_id":%q`, userId), opens: userId, finds: true},
		{name: "another member, once the network is a team", who: fmt.Sprintf(`,"user_id":%q`, userId), opens: memberId},
		{name: "a token that names nobody", who: `,"member_id":""`, opens: memberId},
		{name: "nobody enrolled", opens: memberId},
		{name: "its member, whose root key is gone", who: team, opens: memberId, loses: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			control := testFakeIndexedDb(t)
			installTestPageBindApi(t)
			prefix, networkId := testDatabaseNamePrefix(t), sidecar.NewId()
			held := testNetworkNamedDatabase(t, control, prefix, networkId, memberId, c.who)
			shared, own := indexedDbNetworkName(prefix, networkId), indexedDbMemberName(prefix, networkId, c.opens)
			if c.loses {
				for _, key := range keyNames(control, shared) {
					control.Call("setRaw", shared, indexedDbKeysStore, key, js.Undefined())
				}
			}
			before := testDatabaseRecords(control, shared)
			clientId := testPersonClient(t, prefix, networkId, c.opens)
			ownMade := control.Get("databases").Call("has", own).Bool()
			if c.finds {
				if clientId != held || ownMade {
					t.Fatalf("they found %q of %q, and a database of their own is there: %v", clientId, held, ownMade)
				}
				return
			}
			if clientId != "" || !ownMade {
				t.Fatalf("they found %q, and a database of their own is there: %v", clientId, ownMade)
			}
			if !testRecordsEqual(before, testDatabaseRecords(control, shared)) {
				t.Fatal("somebody else's visit wrote to it")
			}
		})
	}
}

// While the earlier database can't say whose it is, nothing opens and nothing is made: a database of the person's own
// would hide it from its holder for good.
func TestNetworkNamedDatabaseThatCannotBeReadOpensNothing(t *testing.T) {
	control := testFakeIndexedDb(t)
	installTestPageBindApi(t)
	prefix, networkId, memberId := testDatabaseNamePrefix(t), sidecar.NewId(), sidecar.NewId()
	held := testNetworkNamedDatabase(t, control, prefix, networkId, memberId, fmt.Sprintf(`,"member_id":%q`, memberId))
	control.Set("readFault", "UnknownError")
	if err := testPersonWorker(t, prefix, networkId, memberId, func(*pageNetwork) {}); err == nil {
		t.Fatal("a sidecar opened over a database that did not answer")
	}
	if control.Get("databases").Call("has", indexedDbMemberName(prefix, networkId, memberId)).Bool() {
		t.Fatal("a second database was made")
	}
	if clientId := testPersonClient(t, prefix, networkId, memberId); clientId != held {
		t.Fatalf("the next open found %q of %q", clientId, held)
	}
}

// Asking for a database that isn't there makes none.
func TestAskingForADatabaseMakesNone(t *testing.T) {
	control := testFakeIndexedDb(t)
	name := "test-" + t.Name()
	if database, err := openExistingIndexedDb(name); err != nil || database != nil {
		t.Fatalf("a database that isn't there: %v, %v", database, err)
	}
	if control.Get("databases").Call("has", name).Bool() {
		t.Fatal("asking made it")
	}
	if _, err := openIndexedDb(name); err != nil {
		t.Fatal(err)
	}
	if database, err := openExistingIndexedDb(name); err != nil || database == nil {
		t.Fatalf("a database that is there: %v, %v", database, err)
	}
}
