//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// Git outside URnetwork over ur daemon: each call as the daemon takes it, and
// its replies as the page has them.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testGitMethods = "git_hosts."

// Answers the git hosts' methods, as testRemoteDaemon asks them.
func testGitOverADaemon(t *testing.T, answer func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError)) *sidecarGitHostsSource {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, testGitMethods) {
			return nil, nil, false
		}
		reply, refused := answer(request.Method, request.UrConfirmed, request.Params)
		return reply, refused, true
	}
	fake.start()
	owner, _, _ := openTestRemoteSidecar(t, socketPath)
	return &sidecarGitHostsSource{owner: owner}
}

func testGitSetupView(keyId sidecar.Id, unreadKeyId sidecar.Id) *sidecar.GitHostSetupView {
	return &sidecar.GitHostSetupView{
		CanChange: true, PersonWanted: true,
		Suggested: &sidecar.GitPerson{Name: "ada", Email: "git@ada.users.example"},
		Keys: []*sidecar.GitHostKeyView{nil, {
			KeyId: keyId, Name: "laptop\u202e", Public: "ssh-ed25519 AAAA laptop", Type: "ssh-ed25519", Fingerprint: "SHA256:key", Brought: true, SavedMs: 7,
			FormerDevices: []sidecar.GitHostFormerDevice{{SidecarId: sidecar.NewId()}, {SidecarId: sidecar.NewId(), Name: "Phone"}},
			Repositories:  []string{testGitName},
		}},
		Hosts: []*sidecar.GitHostView{nil,
			{Host: "known.example", Known: true, KeysPage: "https://known.example/keys", Pins: []sidecar.GitHostKeyPin{{Type: "ecdsa-sha2-nistp256", Fingerprint: "SHA256:a"}, {Type: "newer", Fingerprint: "SHA256:b"}}},
			{Host: "git.example", ConfirmedMs: 5, Pins: []sidecar.GitHostKeyPin{{Type: "ssh-rsa", Fingerprint: "SHA256:c"}}},
			{Host: "own.example:29418", NeedsOwnConnection: true},
		},
		Repositories: []*sidecar.GitHostRepositoryView{nil,
			{Repository: testGitName, Address: "ssh://" + testGitName, Host: "git.example", KeyId: keyId, AllowedMs: 9},
			{Repository: "own.example:29418/a", Host: "own.example:29418", KeyId: keyId},
			{Repository: "gone.example/a", Host: "gone.example", KeyId: keyId},
			{Repository: "known.example/a", Host: "known.example", KeyId: sidecar.NewId()},
			{Repository: "known.example/b", Host: "known.example", KeyId: unreadKeyId},
		},
		UnreadCount: 3, UnreadKeyIds: []sidecar.Id{unreadKeyId},
	}
}

func TestSidecarGitOverTheDaemon(t *testing.T) {
	keyId, unreadKeyId, madeId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	calls := []string{}
	refusal := ""
	source := testGitOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		asked := map[string]any{}
		if err := json.Unmarshal(params, &asked); err != nil {
			t.Error(err)
		}
		delete(asked, "network")
		text, err := json.Marshal(asked)
		if err != nil {
			t.Error(err)
		}
		mark := ""
		if confirmed {
			mark = " confirmed"
		}
		calls = append(calls, strings.TrimPrefix(method, testGitMethods)+mark+" "+string(text))
		if refusal != "" {
			return &sidecar.DaemonGitHostsReply{Refusal: &sidecar.GitHostRefusal{Code: refusal, Message: "why"}}, nil
		}
		reply := &sidecar.DaemonGitHostsReply{View: testGitSetupView(keyId, unreadKeyId)}
		switch method {
		case sidecar.DaemonMethodGitHostsKeySave:
			reply.Key = &sidecar.GitHostKeyView{KeyId: madeId}
		case sidecar.DaemonMethodGitHostsHostCheck:
			reply.View = nil
			reply.Check = &sidecar.GitHostCheck{State: sidecar.GitHostCheckNew, Shown: &sidecar.GitHostKeyPin{Type: "ssh-ed25519", Fingerprint: testGitPin}}
		}
		return reply, nil
	})
	ctx := t.Context()

	reading, err := source.git(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, reading.canChange && reading.offId == "" && reading.personWanted && reading.person == nil && reading.suggested.Name == "ada", true)
	// the unread key has its own row
	connect.AssertEqual(t, reading.unreadCount, 2)
	connect.AssertEqual(t, len(reading.keys), 2)
	key, unread := reading.keys[0], reading.keys[1]
	connect.AssertEqual(t, key.Key == keyId.String() && key.Name == "laptop" && key.Brought && !key.Here && key.SavedAtMillis == 7, true)
	connect.AssertEqual(t, key.PublicLine, "ssh-ed25519 AAAA laptop")
	connect.AssertEqual(t, key.Fingerprint.TypeName+" "+key.Fingerprint.Text, "Ed25519 SHA256:key")
	connect.AssertEqual(t, key.FormerDeviceNames.Len() == 2 && key.FormerDeviceNames.Get(0) == "" && key.FormerDeviceNames.Get(1) == "Phone", true)
	connect.AssertEqual(t, key.HostNames.Len() == 3 && key.HostNames.Get(0) == "git.example", true)
	connect.AssertEqual(t, unread.Key == unreadKeyId.String() && unread.Unread, true)
	connect.AssertEqual(t, len(reading.hosts), 3)
	connect.AssertEqual(t, reading.hosts[0].Known && reading.hosts[0].KeysPageUrl == "https://known.example/keys", true)
	connect.AssertEqual(t, reading.hosts[0].Fingerprints.Get(0).TypeName, "ECDSA")
	connect.AssertEqual(t, reading.hosts[0].Fingerprints.Get(1).TypeName, "newer")
	blocked := map[string]string{}
	for _, repository := range reading.repositories {
		blocked[repository.Name] = repository.BlockedId
	}
	connect.AssertEqual(t, blocked, map[string]string{
		testGitName: SidecarGitRefusedKeyWaiting, "own.example:29418/a": SidecarGitRefusedOwnConnection, "gone.example/a": SidecarGitRefusedHostUnknown,
		"known.example/a": SidecarGitRefusedNoKey, "known.example/b": SidecarGitRefusedCantRead,
	})

	calls = nil
	shown := &SidecarGitFingerprint{Text: testGitPin, kind: "ssh-ed25519"}
	ends := []*sidecarGitEnd{}
	for _, call := range []func() (*sidecarGitEnd, error){
		func() (*sidecarGitEnd, error) {
			return source.setPerson(ctx, &SidecarGitPerson{Name: "ada", Email: "git@ada.users.example"})
		},
		func() (*sidecarGitEnd, error) { return source.saveKey(ctx, "", "phone", nil, nil) },
		func() (*sidecarGitEnd, error) {
			return source.saveKey(ctx, keyId.String(), "laptop", []byte("private"), []byte("pass"))
		},
		func() (*sidecarGitEnd, error) { return source.removeKey(ctx, unreadKeyId.String()) },
		func() (*sidecarGitEnd, error) { return source.checkHost(ctx, "git.example", false) },
		func() (*sidecarGitEnd, error) { return source.checkHost(ctx, testGitAddress, true) },
		func() (*sidecarGitEnd, error) { return source.confirmHost(ctx, "git.example", shown, false) },
		func() (*sidecarGitEnd, error) { return source.removeHost(ctx, "git.example") },
		func() (*sidecarGitEnd, error) { return source.allowRepository(ctx, testGitAddress, "") },
		func() (*sidecarGitEnd, error) { return source.allowRepository(ctx, testGitAddress, keyId.String()) },
		func() (*sidecarGitEnd, error) { return source.setRepositoryCloud(ctx, testGitAddress, true) },
		func() (*sidecarGitEnd, error) { return source.setRepositoryCloud(ctx, testGitAddress, false) },
		func() (*sidecarGitEnd, error) { return source.removeRepository(ctx, testGitName) },
	} {
		end, err := call()
		if err != nil || end.refusalId != "" {
			t.Fatalf("%+v, %v", end, err)
		}
		ends = append(ends, end)
	}
	connect.AssertEqual(t, calls, []string{
		`name.set confirmed {"email":"git@ada.users.example","name":"ada"}`,
		`key.save confirmed {"name":"phone"}`,
		`key.save confirmed {"name":"laptop","passphrase":"cGFzcw==","private":"cHJpdmF0ZQ==","replaces":"` + keyId.String() + `"}`,
		`key.rm confirmed {"key_id":"` + unreadKeyId.String() + `"}`,
		`host.check {"host":"git.example"}`,
		`host.check confirmed {"host":"` + testGitAddress + `","own_connection":true}`,
		`host.confirm confirmed {"host":"git.example","pin":{"fingerprint":"` + testGitPin + `","type":"ssh-ed25519"}}`,
		`host.rm confirmed {"host":"git.example"}`,
		`repository.allow confirmed {"address":"` + testGitAddress + `"}`,
		`repository.allow confirmed {"address":"` + testGitAddress + `","key_id":"` + keyId.String() + `"}`,
		`repository.allow confirmed {"address":"` + testGitAddress + `","cloud_computers":true}`,
		`repository.allow confirmed {"address":"` + testGitAddress + `","cloud_computers":false}`,
		`repository.rm confirmed {"repository":"` + testGitName + `"}`,
	})
	connect.AssertEqual(t, ends[1].key == madeId.String() && ends[1].reading != nil, true)
	connect.AssertEqual(t, ends[4].hostName+ends[4].repositoryName, "git.example")
	connect.AssertEqual(t, ends[4].check.stateId == sidecarGitHostNew && ends[4].check.shown.kind == "ssh-ed25519" && ends[4].reading == nil, true)
	connect.AssertEqual(t, ends[5].hostName+" "+ends[5].repositoryName, "git.example "+testGitName)

	// each of the core's codes is one the page has words for
	for _, code := range []string{
		sidecar.GitHostCodeAddress, sidecar.GitHostCodeAddressNotSsh, sidecar.GitHostCodeCantRead, sidecar.GitHostCodeDevice,
		sidecar.GitHostCodeHostChanged, sidecar.GitHostCodeHostKnown, sidecar.GitHostCodeHostUnknown, sidecar.GitHostCodeKeyNotPrivate,
		sidecar.GitHostCodeKeyPassphrase, sidecar.GitHostCodeKeyPublic, sidecar.GitHostCodeKeyWeak, sidecar.GitHostCodeMaxCount,
		sidecar.GitHostCodeName, sidecar.GitHostCodeNetwork, sidecar.GitHostCodeNoKey, sidecar.GitHostCodeNotEnrolled,
		sidecar.GitHostCodeNotFound, sidecar.GitHostCodeOff, sidecar.GitHostCodeOwnConnection, sidecar.GitHostCodeOwnOff,
		sidecar.GitHostCodeOwnUnneeded, sidecar.GitHostCodePolicyUnread, sidecar.GitHostCodeUnavailable, sidecar.GitHostCodeUnreachable,
		sidecar.GitHostCodeWhichKey, sidecar.GitHostCodeWrongPassphrase, sidecar.GitHostCodeOwnNever,
	} {
		refusal = code
		if end, err := source.allowRepository(ctx, testGitAddress, ""); err != nil || end.refusalId != code || end.repositoryName != testGitName {
			t.Errorf("%s: %+v, %v", code, end, err)
		}
	}
	for _, code := range []string{sidecar.GitHostCodeUnconfirmed, "newer"} {
		refusal = code
		if end, err := source.removeHost(ctx, "git.example"); err != nil || end.refusalId != SidecarGitRefusedFailed {
			t.Errorf("%s: %+v, %v", code, end, err)
		}
	}
	for code, want := range map[string]sidecarReadError{
		sidecar.GitHostCodeNotEnrolled: {state: SidecarReadUnavailable, id: SidecarGitRefusedNotEnrolled},
		sidecar.GitHostCodeDevice:      {state: SidecarReadUnavailable, id: SidecarGitRefusedDevice},
		sidecar.GitHostCodeUnreachable: {offline: true, id: SidecarGitRefusedUnreachable},
		sidecar.GitHostCodeCantRead:    {id: SidecarGitRefusedCantRead},
	} {
		refusal = code
		var readError *sidecarReadError
		if _, err := source.git(ctx); !errors.As(err, &readError) || *readError != want {
			t.Errorf("%s: %v", code, err)
		}
	}
}

// A daemon that is older than the methods shows why and changes nothing, and
// neither does a Sidecar with no backend yet. A row that names no key asks
// nobody.
func TestSidecarGitOverAnOlderDaemon(t *testing.T) {
	source := testGitOverADaemon(t, func(method string, confirmed bool, params json.RawMessage) (any, *sidecar.DaemonRpcError) {
		return nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	})
	var readError *sidecarReadError
	if _, err := source.git(t.Context()); !errors.As(err, &readError) || *readError != (sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewUpdateRequired}) {
		t.Errorf("%v", err)
	}
	if end, err := source.saveKey(t.Context(), "", "phone", nil, nil); err != nil || end.refusalId != SidecarGitRefusedUnavailable {
		t.Errorf("%+v, %v", end, err)
	}
	if end, err := source.removeKey(t.Context(), "no key"); err != nil || end.refusalId != SidecarGitRefusedNotFound {
		t.Errorf("%+v, %v", end, err)
	}
	unset := &sidecarGitHostsSource{owner: &Sidecar{}}
	if _, err := unset.git(context.Background()); !errors.Is(err, errSidecarViewUnavailable) {
		t.Errorf("no backend: %v", err)
	}
	if end, err := unset.removeHost(context.Background(), "git.example"); err != nil || end.refusalId != SidecarGitRefusedUnavailable {
		t.Errorf("no backend: %+v, %v", end, err)
	}
}

// Where the offered address stands in the network's mail, and making it.
func TestSidecarGitAddress(t *testing.T) {
	alias := func(address string) *SidecarAlias { return &SidecarAlias{Address: address, Kind: "id", Known: true} }
	backend := &testMailBackend{}
	source := &sidecarGitHostsSource{owner: &Sidecar{ctx: t.Context(), mail: newSidecarMail(t.Context(), backend, defaultSidecarMailSettings())}}
	for _, check := range []struct {
		aliases []*SidecarAlias
		err     error
		email   string
		want    string
		isErr   bool
	}{
		{email: "git@net.example", want: SidecarGitAddressNotReady},
		{err: sidecar.ErrMailUnbound, email: "git@net.example", want: SidecarGitAddressNotReady},
		{err: errors.New("not read"), email: "git@net.example", isErr: true},
		{aliases: []*SidecarAlias{alias("sam@net.example")}, email: "git@net.example", want: SidecarGitAddressFree},
		{aliases: []*SidecarAlias{alias("sam@net.example"), alias("Git@net.example")}, email: "git@net.example", want: SidecarGitAddressThere},
		{aliases: []*SidecarAlias{alias("sam@net.example")}, email: "git@other.example", want: SidecarGitAddressUnknown},
		{aliases: []*SidecarAlias{alias("sam@net.example")}, email: "no address", want: SidecarGitAddressUnknown},
	} {
		backend.aliasesAnswer, backend.aliasesErr = check.aliases, check.err
		if addressId, err := source.address(t.Context(), check.email); addressId != check.want || (err != nil) != check.isErr {
			t.Errorf("%+v: %q, %v", check, addressId, err)
		}
	}
	if err := source.makeAddress(t.Context(), "git@net.example"); err != nil {
		t.Error(err)
	}
	connect.AssertEqual(t, backend.createdAliases, []string{"git"})
	backend.actionErr = errors.New("no")
	if err := source.makeAddress(t.Context(), "git@net.example"); err == nil {
		t.Error("the address wasn't made")
	}
	// a build or a device without mail
	unset := &sidecarGitHostsSource{owner: &Sidecar{}}
	if addressId, err := unset.address(t.Context(), "git@net.example"); err != nil || addressId != SidecarGitAddressUnknown {
		t.Errorf("no mail: %q, %v", addressId, err)
	}
	if err := unset.makeAddress(t.Context(), "git@net.example"); err == nil {
		t.Error("no mail made an address")
	}
}

// The page hears of git's changes alone, until it stops.
func TestSidecarGitFollowsTheEvents(t *testing.T) {
	heard := 0
	hears := sidecarGitHears(func() { heard += 1 })
	for _, event := range []*SidecarEvent{nil, {Kind: "state"}, {Kind: "git_hosts"}} {
		hears.SidecarEventReceived(event)
	}
	connect.AssertEqual(t, heard, 1)
}

// What the person typed, as the core names it.
func TestSidecarGitNamed(t *testing.T) {
	for text, want := range map[string][2]string{
		testGitAddress:                      {testGitName, "git.example"},
		" git.example ":                     {"", "git.example"},
		"git.example:2222":                  {"", "git.example:2222"},
		"ssh://git@git.example:2222/a.git":  {"git.example:2222/a", "git.example:2222"},
		"https://git.example/ada/notes":     {"", ""},
		"no host":                           {"", ""},
		"git.example/..":                    {"", ""},
		"https://ada:secret@git.example/a/": {"", ""},
	} {
		repositoryName, hostName := sidecarGitNamed(text)
		if got := [2]string{repositoryName, hostName}; got != want {
			t.Errorf("%q: %q, wanted %q", text, got, want)
		}
	}
}
