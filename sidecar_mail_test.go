//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// A mail backend a test scripts: each call answers what its field gives, and the calls it took. Safe for concurrent
// use, since the book's refresh reads it on a goroutine of its own.
type testMailBackend struct {
	stateLock      sync.Mutex
	aliasesAnswer  []*SidecarAlias
	aliasesErr     error
	sendErr        error
	receiverErr    error
	coverage       string
	coverageErr    error
	createdBurner  *sidecarMailBurnerCreated
	createErr      error
	burnersAnswer  []*sidecarMailBurnerInfo
	burnersErr     error
	codesAnswer    []*SidecarOneTimeCode
	codesErr       error
	entries        []*SidecarVaultEntry
	vaultErr       error
	usedAtAnswer   map[sidecar.Id][]*SidecarUsedAt
	groupsAnswer   []*sidecarMailGroup
	groupsErr      error
	peopleAnswer   []*sidecarMailPerson
	peopleErr      error
	actionErr      error
	memberErrs     map[[16]byte]error
	receiverCalls  []bool
	sentDrafts     []*SidecarDraft
	burnedAddresss []string
	pausedAddresss map[string]bool
	updates        []*sidecar.MailVaultEntryUpdate
	deletedEntries []sidecar.Id
	createdAliases []string

	createdGroupRepoId sidecar.Id
	createdGroups      []string
	groupWrites        []testMailGroupWrite
}

// A group write the Book asked of its backend, including attempts the backend refused.
type testMailGroupWrite struct {
	action         string
	group          string
	expectedRepoId sidecar.Id
	memberId       sidecar.Id
}

func (self *testMailBackend) aliases(ctx context.Context) ([]*SidecarAlias, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.aliasesAnswer, self.aliasesErr
}

func (self *testMailBackend) send(ctx context.Context, draft *SidecarDraft) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sentDrafts = append(self.sentDrafts, draft)
	if self.sendErr != nil {
		return "", self.sendErr
	}
	return "send-1", nil
}

func (self *testMailBackend) setReceiverEnabled(ctx context.Context, enabled bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.receiverCalls = append(self.receiverCalls, enabled)
	return self.receiverErr
}

func (self *testMailBackend) receiverCoverage(ctx context.Context) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.coverage, self.coverageErr
}

func (self *testMailBackend) createBurner(ctx context.Context, site string) (*sidecarMailBurnerCreated, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.createErr != nil {
		return nil, self.createErr
	}
	if self.createdBurner != nil {
		return self.createdBurner, nil
	}
	return &sidecarMailBurnerCreated{address: "you@otter-4821.net.example", label: "otter-4821", coverageCopy: sidecar.MailIndexerPrompt}, nil
}

func (self *testMailBackend) burn(ctx context.Context, address string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.burnedAddresss = append(self.burnedAddresss, address)
	return self.actionErr
}

func (self *testMailBackend) pauseBurner(ctx context.Context, address string, paused bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pausedAddresss == nil {
		self.pausedAddresss = map[string]bool{}
	}
	self.pausedAddresss[address] = paused
	return self.actionErr
}

func (self *testMailBackend) burners(ctx context.Context) ([]*sidecarMailBurnerInfo, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.burnersAnswer, self.burnersErr
}

func (self *testMailBackend) oneTimeCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.codesAnswer, self.codesErr
}

// All of them, as from a source that does not know the difference.
func (self *testMailBackend) mailedCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	return self.oneTimeCodes(ctx, since)
}

func (self *testMailBackend) vaultEntries(ctx context.Context) ([]*SidecarVaultEntry, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.vaultErr != nil {
		return nil, self.vaultErr
	}
	return self.entries, nil
}

func (self *testMailBackend) vaultEntry(ctx context.Context, entryId sidecar.Id) (*SidecarVaultEntry, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.vaultErr != nil {
		return nil, self.vaultErr
	}
	for _, entry := range self.entries {
		if entry.EntryId != nil && entry.EntryId.id == [16]byte(entryId) {
			return entry, nil
		}
	}
	return nil, sidecar.ErrMailVaultEntryAbsent
}

func (self *testMailBackend) updateVaultEntry(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (*SidecarVaultEntry, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.vaultErr != nil {
		return nil, self.vaultErr
	}
	self.updates = append(self.updates, update)
	entry := &SidecarVaultEntry{EntryId: newId([16]byte(update.EntryId)), Urls: NewStringList(), State: "live", HasTotp: update.Totp != nil}
	if update.EntryId == (sidecar.Id{}) {
		entry.EntryId = newId([16]byte{0x7e})
	}
	if update.Title != nil {
		entry.Title = *update.Title
	}
	if update.Password != nil {
		entry.Password, entry.HasPassword = *update.Password, *update.Password != ""
	}
	return entry, nil
}

func (self *testMailBackend) deleteVaultEntry(ctx context.Context, entryId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.vaultErr != nil {
		return self.vaultErr
	}
	self.deletedEntries = append(self.deletedEntries, entryId)
	return nil
}

func (self *testMailBackend) usedAt(ctx context.Context, entryId sidecar.Id) ([]*SidecarUsedAt, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.vaultErr != nil {
		return nil, self.vaultErr
	}
	return self.usedAtAnswer[entryId], nil
}

func (self *testMailBackend) createAlias(ctx context.Context, localPart string) (*SidecarAlias, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actionErr != nil {
		return nil, self.actionErr
	}
	self.createdAliases = append(self.createdAliases, localPart)
	return &SidecarAlias{Address: localPart + "@net.example", Kind: "id", Known: true}, nil
}

func (self *testMailBackend) deleteAddress(ctx context.Context, localPart string, expectedRepoId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.groupWrites = append(self.groupWrites, testMailGroupWrite{action: "delete", group: localPart, expectedRepoId: expectedRepoId})
	return self.actionErr
}

func (self *testMailBackend) createGroup(ctx context.Context, localPart string, displayName string, private bool) (sidecar.Id, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actionErr != nil {
		return sidecar.Id{}, self.actionErr
	}
	self.createdGroups = append(self.createdGroups, localPart+" "+displayName+" "+strconv.FormatBool(private))
	return self.createdGroupRepoId, nil
}

func (self *testMailBackend) addGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.groupWrites = append(self.groupWrites, testMailGroupWrite{action: "add", group: group, expectedRepoId: expectedRepoId, memberId: memberId})
	return self.memberErrs[[16]byte(memberId)]
}

func (self *testMailBackend) removeGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.groupWrites = append(self.groupWrites, testMailGroupWrite{action: "remove", group: group, expectedRepoId: expectedRepoId, memberId: memberId})
	return self.actionErr
}

func (self *testMailBackend) groups(ctx context.Context) ([]*sidecarMailGroup, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.groupsAnswer, self.groupsErr
}

func (self *testMailBackend) people(ctx context.Context) ([]*sidecarMailPerson, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.peopleAnswer, self.peopleErr
}

// Runs change under the backend's lock, as another device's change lands.
func (self *testMailBackend) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// A SidecarMail on backend with the defaults, closed at the test's end.
func newTestSidecarMail(t *testing.T, backend sidecarMailBackend) *SidecarMail {
	t.Helper()
	settings := defaultSidecarMailSettings()
	settings.CallTimeout = testSidecarTimeout
	settings.ReadTimeout = testSidecarTimeout
	mail := newSidecarMail(context.Background(), backend, settings)
	t.Cleanup(mail.close)
	return mail
}

// A remote-mode app's SetReceiverEnabled files its daemon's IndexerSet for mail at the member scope, as a confirmed
// call, and retires it: the daemon sees exactly ur indexer's params, which it reads strictly, and its refusal reaches
// the app as MAIL_REFUSED.
func TestReceiverEnableFilesIndexerSet(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	refuse := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIndexerDesignate, sidecarControlMethodIndexerRetire:
			if refuse {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "synthetic refusal"}, true
			}
			return nil, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail()
	if mail == nil {
		t.Fatal("a remote-mode Sidecar has no mail")
	}

	enable := newTestEvsCallback[*SidecarResult]()
	mail.SetReceiverEnabled(true, enable)
	if result, err := enable.await(t); err != nil || !result.Ok {
		t.Fatalf("enable: %+v, %v", result, err)
	}
	disable := newTestEvsCallback[*SidecarResult]()
	mail.SetReceiverEnabled(false, disable)
	if result, err := disable.await(t); err != nil || !result.Ok {
		t.Fatalf("disable: %+v, %v", result, err)
	}

	designations := []testRemoteDaemonRequest{}
	for _, request := range daemon.seen() {
		if request.Method == sidecarControlMethodIndexerDesignate || request.Method == sidecarControlMethodIndexerRetire {
			designations = append(designations, request)
		}
	}
	if len(designations) != 2 {
		t.Fatalf("the daemon took %d designation calls", len(designations))
	}
	designate, retire := designations[0], designations[1]
	if designate.Method != sidecarControlMethodIndexerDesignate || !designate.UrConfirmed {
		t.Errorf("enable called %s, confirmed %v", designate.Method, designate.UrConfirmed)
	}
	designateParams := map[string]any{}
	if err := json.Unmarshal(designate.Params, &designateParams); err != nil {
		t.Fatal(err)
	}
	if len(designateParams) != 2 || designateParams["scope"] != float64(protocol.IndexerScope_INDEXER_SCOPE_MEMBER) {
		t.Errorf("designate's params %s", designate.Params)
	}
	if services, ok := designateParams["services"].([]any); !ok || len(services) != 1 || services[0] != float64(protocol.IndexerService_INDEXER_SERVICE_MAIL) {
		t.Errorf("designate names services %v, not mail alone", designateParams["services"])
	}
	if retire.Method != sidecarControlMethodIndexerRetire || !retire.UrConfirmed {
		t.Errorf("disable called %s, confirmed %v", retire.Method, retire.UrConfirmed)
	}
	if string(retire.Params) != `{"scope":2}` {
		t.Errorf("retire's params %s", retire.Params)
	}

	refuse = true
	refused := newTestEvsCallback[*SidecarResult]()
	mail.SetReceiverEnabled(true, refused)
	if result, err := refused.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeRefused {
		t.Errorf("a daemon's refusal answered %+v, %v", result, err)
	}
}

// The local backend never makes an app host a mail indexer (owner decision 197): SetReceiverEnabled answers
// MAIL_REFUSED either way and reaches nothing.
func TestReceiverEnableRefusedLocally(t *testing.T) {
	mail := newTestSidecarMail(t, &sidecarMailCoreBackend{})
	for _, enabled := range []bool{true, false} {
		callback := newTestEvsCallback[*SidecarResult]()
		mail.SetReceiverEnabled(enabled, callback)
		result, err := callback.await(t)
		if err != nil || result.Ok || result.Code != sidecarMailCodeRefused || !strings.Contains(result.Message, "indexer") {
			t.Errorf("SetReceiverEnabled(%v) locally answered %+v, %v", enabled, result, err)
		}
	}
}

// GetAliases over the daemon reads id.ls's addresses, and over a backend that answers nothing an empty list.
func TestMailAliasesOverTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodIdList {
			return nil, nil, false
		}
		return map[string]any{"addresses": []map[string]any{
			{"address": "admin@net.example", "kind": "admin", "known": true},
			{"address": "you@otter-4821.net.example", "kind": "burner", "known": false},
		}}, nil, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	aliases := remote.GetMail().GetAliases()
	if aliases.Len() != 2 {
		t.Fatalf("%d aliases", aliases.Len())
	}
	if first := aliases.Get(0); first.Address != "admin@net.example" || first.Kind != "admin" || !first.Known {
		t.Errorf("first alias %+v", first)
	}
	if second := aliases.Get(1); second.Kind != "burner" || second.Known {
		t.Errorf("second alias %+v", second)
	}

	daemon.stop()
	if aliases := remote.GetMail().GetAliases(); aliases.Len() != 0 {
		t.Errorf("no daemon answered %d aliases", aliases.Len())
	}
}

// Every call answers MAIL_UNAVAILABLE on a core backend whose mail component has not attached and on a daemon that
// predates the methods, and coverage answers foreground-only, which claims no indexer.
func TestMailCallsWithNoMailComponentOrMethodAnswerUnavailable(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	for name, mail := range map[string]*SidecarMail{
		"local":  newTestSidecarMail(t, &sidecarMailCoreBackend{client: nil}),
		"remote": remote.GetMail(),
	} {
		draft := &SidecarDraft{From: "admin@net.example", To: NewStringList(), Subject: "s", Body: "b"}
		draft.To.Add("someone@elsewhere.example")
		send := newTestEvsCallback[*SidecarResult]()
		mail.Send(draft, send)
		if result, err := send.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s Send answered %+v, %v", name, result, err)
		}
		burner := newTestEvsCallback[*SidecarBurner]()
		mail.CreateBurner("shop.example", burner)
		if result, err := burner.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s CreateBurner answered %+v, %v", name, result, err)
		}
		burn := newTestEvsCallback[*SidecarResult]()
		mail.Burn("you@otter-4821.net.example", burn)
		if result, err := burn.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s Burn answered %+v, %v", name, result, err)
		}
		entries := newTestEvsCallback[*SidecarVaultEntries]()
		mail.GetVaultEntries(entries)
		if result, err := entries.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s GetVaultEntries answered %+v, %v", name, result, err)
		}
		usedAt := newTestEvsCallback[*SidecarUsedAtResult]()
		mail.GetUsedAt(newId([16]byte{1}), usedAt)
		if result, err := usedAt.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s GetUsedAt answered %+v, %v", name, result, err)
		}
		book := mail.Book()
		for action, answer := range map[string]func() (string, error){
			"CreateAddress":  func() (string, error) { return book.CreateAddress(`{"local_part":"bo"}`) },
			"CreateCategory": func() (string, error) { return book.CreateCategory(`{"site":"shop.example"}`) },
			"PutEntry":       func() (string, error) { return book.PutEntry(`{"title":"a title"}`) },
			"Codes":          func() (string, error) { return book.Codes(0) },
		} {
			answerJson, err := answer()
			if err != nil || !strings.Contains(answerJson, `"code":"`+sidecarMailCodeUnavailable+`"`) || strings.Contains(answerJson, `"ok":true`) {
				t.Errorf("%s book's %s answered %s, %v", name, action, answerJson, err)
			}
		}
		codes := newTestEvsCallback[*SidecarOneTimeCodes]()
		mail.GetOneTimeCodes(0, codes)
		if result, err := codes.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s GetOneTimeCodes answered %+v, %v", name, result, err)
		}
		if coverage := mail.GetReceiverCoverage(); coverage != SidecarReceiverCoverageForegroundOnly {
			t.Errorf("%s coverage reads %q", name, coverage)
		}
	}
}

// Coverage passes the backend's three values, and a value it does not know, or a backend that cannot tell, reads
// foreground-only.
func TestMailCoverageValues(t *testing.T) {
	for _, testCase := range []struct {
		coverage string
		err      error
		want     string
	}{
		{coverage: SidecarReceiverCoverageIndexer, want: SidecarReceiverCoverageIndexer},
		{coverage: SidecarReceiverCoverageForegroundOnly, want: SidecarReceiverCoverageForegroundOnly},
		{coverage: SidecarReceiverCoverageNone, want: SidecarReceiverCoverageNone},
		{coverage: "everywhere", want: SidecarReceiverCoverageForegroundOnly},
		{err: errors.New("synthetic"), want: SidecarReceiverCoverageForegroundOnly},
	} {
		mail := newTestSidecarMail(t, &testMailBackend{coverage: testCase.coverage, coverageErr: testCase.err})
		if coverage := mail.GetReceiverCoverage(); coverage != testCase.want {
			t.Errorf("coverage %q, %v reads %q", testCase.coverage, testCase.err, coverage)
		}
	}
}

// A call that names nothing it can act on answers MAIL_INVALID and reaches no backend.
func TestMailInvalidArgs(t *testing.T) {
	backend := &testMailBackend{}
	mail := newTestSidecarMail(t, backend)
	noRecipient := newTestEvsCallback[*SidecarResult]()
	mail.Send(&SidecarDraft{From: "admin@net.example"}, noRecipient)
	if result, _ := noRecipient.await(t); result.Code != sidecarMailCodeInvalid {
		t.Errorf("a draft with no recipient answered %+v", result)
	}
	noDraft := newTestEvsCallback[*SidecarResult]()
	mail.Send(nil, noDraft)
	if result, _ := noDraft.await(t); result.Code != sidecarMailCodeInvalid {
		t.Errorf("no draft answered %+v", result)
	}
	noSite := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("", noSite)
	if result, _ := noSite.await(t); result.Code != sidecarMailCodeInvalid {
		t.Errorf("no site answered %+v", result)
	}
	noAddress := newTestEvsCallback[*SidecarResult]()
	mail.Burn("", noAddress)
	if result, _ := noAddress.await(t); result.Code != sidecarMailCodeInvalid {
		t.Errorf("no address answered %+v", result)
	}
	noEntry := newTestEvsCallback[*SidecarUsedAtResult]()
	mail.GetUsedAt(nil, noEntry)
	if result, _ := noEntry.await(t); result.Code != sidecarMailCodeInvalid {
		t.Errorf("no entry answered %+v", result)
	}
	if len(backend.sentDrafts) != 0 || len(backend.burnedAddresss) != 0 {
		t.Error("an invalid call reached the backend")
	}
}

// An outward action the core's gate holds comes back approval_pending:<id>, not Ok, and a created burner's copy and
// a burn reach the app; the draft the backend takes is the Sidecar's copy, not the caller's.
func TestMailGateAndBurnerAnswers(t *testing.T) {
	approvalId := sidecar.NewId()
	backend := &testMailBackend{sendErr: &sidecar.ApprovalPendingError{ApprovalId: approvalId}}
	mail := newTestSidecarMail(t, backend)
	draft := &SidecarDraft{From: "admin@net.example", To: NewStringList()}
	draft.To.Add("someone@elsewhere.example")
	send := newTestEvsCallback[*SidecarResult]()
	mail.Send(draft, send)
	draft.To.Add("late@elsewhere.example")
	result, err := send.await(t)
	if err != nil || result.Ok || result.Value != sidecarApprovalPendingPrefix+approvalId.String() || result.Code != "" {
		t.Errorf("a held send answered %+v, %v", result, err)
	}
	if len(backend.sentDrafts) != 1 || backend.sentDrafts[0].To.Len() != 1 {
		t.Error("the backend saw the caller's draft change after Send")
	}

	burner := newTestEvsCallback[*SidecarBurner]()
	mail.CreateBurner("shop.example", burner)
	if result, err := burner.await(t); err != nil || !result.Ok || result.CoverageCopy != sidecar.MailIndexerPrompt {
		t.Errorf("a first burner answered %+v, %v", result, err)
	}
	burn := newTestEvsCallback[*SidecarResult]()
	mail.Burn("you@otter-4821.net.example", burn)
	if result, err := burn.await(t); err != nil || !result.Ok || len(backend.burnedAddresss) != 1 {
		t.Errorf("a burn answered %+v, %v", result, err)
	}
}

// A closed SidecarMail answers every call MAIL_UNAVAILABLE.
func TestMailClosedAnswersUnavailable(t *testing.T) {
	backend := &testMailBackend{}
	mail := newTestSidecarMail(t, backend)
	mail.close()
	callback := newTestEvsCallback[*SidecarResult]()
	mail.SetReceiverEnabled(true, callback)
	if result, _ := callback.await(t); result.Ok || result.Code != sidecarMailCodeUnavailable {
		t.Errorf("a closed mail answered %+v", result)
	}
	if len(backend.receiverCalls) != 0 {
		t.Error("a closed mail reached its backend")
	}
	if aliases := mail.GetAliases(); aliases.Len() != 0 {
		t.Error("a closed mail listed aliases")
	}
}

// The mail component waits for the enrollment, and a local Sidecar that names no mail has none, while a named one
// builds its factory's component and GetMail wraps it.
func TestMailComponentAndGetMail(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	if _, err := newSidecarMailComponent(context.Background(), local.Core(), local.settings); !errors.Is(err, errSidecarComponentNotEnrolled) {
		t.Errorf("an unenrolled core's mail component: %v", err)
	}
	if local.GetMail() != nil {
		t.Error("a Sidecar that named no mail has mail")
	}
	world.close(t, local)
}

// The control methods and params the remote backend sends are ur id's and ur indexer's as cli declares them, read from
// its source since package main exports nothing, so a renamed method or field fails here rather than at the daemon,
// which reads params strictly.
func TestMailControlWireMatchesUr(t *testing.T) {
	cliDirectory := filepath.Join("..", "sidecar", "cli")
	declarations := testSidecarDeclarations(t, filepath.Join(cliDirectory, "cmd_id.go"), filepath.Join(cliDirectory, "cmd_indexer.go"))
	for own, cliName := range map[string]string{
		sidecarControlMethodIdList:           "urMethodIdList",
		sidecarControlMethodIndexerDesignate: "urMethodIndexerDesignate",
		sidecarControlMethodIndexerRetire:    "urMethodIndexerRetireOne",
	} {
		if !strings.Contains(declarations[cliName], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", cliName, own, declarations[cliName])
		}
	}
	for _, field := range []string{`json:"scope"`, `json:"services,omitempty"`} {
		if !strings.Contains(declarations["urIndexerParams"], field) {
			t.Errorf("ur indexer's params lack %s", field)
		}
	}
	for _, field := range []string{`json:"address"`, `json:"kind"`, `json:"known"`} {
		if !strings.Contains(declarations["urIdAddress"], field) {
			t.Errorf("ur id's address lacks %s", field)
		}
	}
	if !strings.Contains(declarations["urIdListReply"], `json:"addresses"`) || !strings.Contains(declarations["urIdParams"], `json:"network,omitempty"`) {
		t.Error("ur id's list reply or params changed")
	}
}

// The Burner calls' methods, params and replies are ur id's, ur burner's and daemon_mail.go's as cli declares them: each
// method's name, and each json name a struct of the sdk's carries, which cli's struct must name too, since the daemon
// reads params strictly and a reply's field nobody writes reads as its zero.
func TestMailBurnerControlWireMatchesUr(t *testing.T) {
	cliDirectory := filepath.Join("..", "sidecar", "cli")
	declarations := testSidecarDeclarations(t, filepath.Join(cliDirectory, "cmd_id.go"), filepath.Join(cliDirectory, "cmd_burner.go"),
		filepath.Join(cliDirectory, "daemon_mail.go"))
	for own, cliName := range map[string]string{
		sidecarControlMethodIdCreate:        "urMethodIdCreate",
		sidecarControlMethodIdRemove:        "urMethodIdRemove",
		sidecarControlMethodIdGroupCreate:   "urMethodIdGroupCreate",
		sidecarControlMethodIdGroupAdd:      "urMethodIdGroupAdd",
		sidecarControlMethodIdGroupRemove:   "urMethodIdGroupRemove",
		sidecarControlMethodIdGroups:        "urMethodIdGroups",
		sidecarControlMethodBurnerCreate:    "urMethodBurnerCreate",
		sidecarControlMethodBurnerList:      "urMethodBurnerList",
		sidecarControlMethodBurnerBurn:      "urMethodBurnerBurn",
		sidecarControlMethodBurnerPause:     "urMethodBurnerPause",
		sidecarControlMethodMailCoverage:    "urMethodMailCoverage",
		sidecarControlMethodMailPeople:      "urMethodMailPeople",
		sidecarControlMethodMailVaultList:   "urMethodMailVaultList",
		sidecarControlMethodMailVaultGet:    "urMethodMailVaultGet",
		sidecarControlMethodMailVaultPut:    "urMethodMailVaultPut",
		sidecarControlMethodMailVaultRemove: "urMethodMailVaultRemove",
		sidecarControlMethodMailVaultUsedAt: "urMethodMailVaultUsedAt",
		sidecarControlMethodMailCodes:       "urMethodMailCodes",
	} {
		if !strings.Contains(declarations[cliName], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", cliName, own, declarations[cliName])
		}
	}
	jsonName := regexp.MustCompile(`json:"([^",]+)`)
	for _, pair := range []struct {
		own     any
		cliName string
	}{
		{own: sidecarControlIdNameParams{}, cliName: "urIdParams"},
		{own: sidecarControlIdGroupWriteParams{}, cliName: "urIdGroupWriteParams"},
		{own: sidecarControlIdReply{}, cliName: "urIdReply"},
		{own: sidecarControlIdGroup{}, cliName: "urIdGroup"},
		{own: sidecarControlIdGroupsReply{}, cliName: "urIdGroupsReply"},
		{own: sidecarControlBurnerParams{}, cliName: "urBurnerParams"},
		{own: sidecarControlBurnerReply{}, cliName: "urBurnerReply"},
		{own: sidecarControlBurnerItem{}, cliName: "urBurnerItem"},
		{own: sidecarControlBurnerListReply{}, cliName: "urBurnerListReply"},
		{own: sidecarControlMailParams{}, cliName: "urMailAppParams"},
		{own: sidecarControlMailEntryParams{}, cliName: "urMailAppParams"},
		{own: sidecarControlMailCodesParams{}, cliName: "urMailAppParams"},
		{own: sidecarControlMailCoverageReply{}, cliName: "urMailCoverageReply"},
		{own: sidecarControlMailPerson{}, cliName: "urMailPerson"},
		{own: sidecarControlMailPeopleReply{}, cliName: "urMailPeopleReply"},
		{own: sidecarControlMailVaultPutParams{}, cliName: "urMailVaultPutParams"},
		{own: sidecarControlMailVaultTotp{}, cliName: "urMailVaultTotp"},
		{own: sidecarControlMailVaultEntry{}, cliName: "urMailVaultEntry"},
		{own: sidecarControlMailVaultListReply{}, cliName: "urMailVaultListReply"},
		{own: sidecarControlMailVaultEntryReply{}, cliName: "urMailVaultEntryReply"},
		{own: sidecarControlMailUsedAt{}, cliName: "urMailUsedAt"},
		{own: sidecarControlMailUsedAtReply{}, cliName: "urMailUsedAtReply"},
		{own: sidecarControlMailCode{}, cliName: "urMailCode"},
		{own: sidecarControlMailCodesReply{}, cliName: "urMailCodesReply"},
	} {
		declaration, ok := declarations[pair.cliName]
		if !ok {
			t.Errorf("cli declares no %s", pair.cliName)
			continue
		}
		cliNames := map[string]bool{}
		for _, match := range jsonName.FindAllStringSubmatch(declaration, -1) {
			cliNames[match[1]] = true
		}
		ownType := reflect.TypeOf(pair.own)
		for index := 0; index < ownType.NumField(); index += 1 {
			name, _, _ := strings.Cut(ownType.Field(index).Tag.Get("json"), ",")
			if name != "" && !cliNames[name] {
				t.Errorf("%s carries %q, which cli's %s does not name", ownType.Name(), name, pair.cliName)
			}
		}
	}
}

// A real, presently unbound core answers its own refusal of a draft out of shape, which it holds the draft's subject,
// text and reply id to before it looks at its binding, and its own state for every other message. It judges the
// recipients only once bound, under the network's zone, since a recipient's delivery form folds a local part of the
// network's own to the zone's form (§15.8's local parts) and keeps an outside one as typed: so a recipient with no
// domain reads unbound here too, as a valid one does.
func TestSidecarMailSubmitsToTheLocalCore(t *testing.T) {
	client, err := sidecar.NewMailClient(&sidecar.MailClientArgs{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), Store: testEmptySidecarStore{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	mail := newTestSidecarMail(t, &sidecarMailCoreBackend{client: client})
	for _, test := range []struct{ to, subject, code, why string }{
		{to: "member@net.example", subject: "Plans", code: sidecarMailCodeUnavailable, why: sidecar.ErrMailUnbound.Error()},
		{to: "no-domain", subject: "Plans", code: sidecarMailCodeUnavailable, why: sidecar.ErrMailUnbound.Error()},
		{to: "member@net.example", subject: "Plans\r\nBcc: other@outside.example", code: sidecarMailCodeInvalid, why: sidecar.ErrMailSendInvalid.Error()},
	} {
		draft := &SidecarDraft{From: "admin@net.example", To: NewStringList(), Subject: test.subject, Body: "body"}
		draft.To.Add(test.to)
		callback := newTestEvsCallback[*SidecarResult]()
		mail.Send(draft, callback)
		result, err := callback.await(t)
		if err != nil || result.Ok || result.Value != "" || result.Code != test.code || !strings.Contains(result.Message, test.why) {
			t.Errorf("%s, %q: %+v, %v", test.to, test.subject, result, err)
		}
	}
}
