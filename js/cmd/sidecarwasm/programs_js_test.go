//go:build js && wasm && sidecar_page

// ur.io's programs in the page Worker on the sidecar_page leg (PROG-M13-19), in Node under test/sidecarwasm_harness.mjs:
// the page's program_* requests reach the root's programs page host through the Worker's routing, a program's run
// starts in the page's own Harness (harness_js_test.go's scripted one) and its agent's events reach the page; a dropped
// file streams from its Blob into the page host, refused unread past the reader's limit; and an export comes back to
// the page as a Blob of the .agentx media type. The real reader's in-memory staging, the leg's runner refusal and the
// absent share server are the root's tests (sidecar's program_page_leg_test.go). test/sidecarwasm_go_tests.ts and
// `go test -c` with the harness script run them.

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"sync"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The member's programs, as their vault's newest verified definitions.
type pageProgramsTestStore struct {
	stateLock sync.Mutex
	versions  map[sidecar.Id]*sidecar.ProgramVersion
}

// A store holding programs.
func newPageProgramsTestStore(programs ...*sidecar.Program) *pageProgramsTestStore {
	store := &pageProgramsTestStore{versions: map[sidecar.Id]*sidecar.ProgramVersion{}}
	for _, program := range programs {
		store.versions[program.Id] = &sidecar.ProgramVersion{Program: program, EntryId: sidecar.NewId()}
	}
	return store
}

// Every newest version.
func (self *pageProgramsTestStore) definitions(ctx context.Context) ([]*sidecar.ProgramVersion, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	versions := []*sidecar.ProgramVersion{}
	for _, version := range self.versions {
		versions = append(versions, version)
	}
	return versions, nil
}

// The newest version of id.
func (self *pageProgramsTestStore) get(ctx context.Context, id sidecar.Id) (*sidecar.ProgramVersion, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	version, ok := self.versions[id]
	if !ok {
		return nil, sidecar.ErrProgramNotFound
	}
	return version, nil
}

// A program of one local agent on the scripted model, trusted or not.
func pageProgramsTestProgram(name string, trusted bool) *sidecar.Program {
	return &sidecar.Program{
		Id: sidecar.NewId(), Kind: sidecar.ProgramKindPrompt, Name: name, Entry: "lead", Trusted: trusted,
		Agents: []sidecar.ProgramAgent{{Spec: sidecar.HarnessAgentSpec{Name: "lead", Model: pageHarnessTestModel,
			Profile: sidecar.HarnessProfileLocal, Instructions: "Summarize the week."}, Role: "Writes the summary"}},
	}
}

// The registrations' entries with each given part started under its name, as an opened network holds them.
func pageProgramsTestEntries(parts map[string]pageComponent) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range pageComponentRegistrations {
		entry := &pageComponentEntry{name: registration.name, started: true}
		if part, ok := parts[registration.name]; ok {
			entry.component = part
			entry.started = part != nil
		}
		entries = append(entries, entry)
	}
	return entries
}

// The page's request through the Worker's routing to the started part, its reply's programs member decoded into view.
func pageProgramsTestCall(t *testing.T, entries []*pageComponentEntry, request string, view any) map[string]any {
	t.Helper()
	encoded, ok := handlePageComponentRequest(context.Background(), entries, pageComponentRegistrations, []byte(request))
	if !ok {
		t.Fatalf("%s did not reach a part", request)
	}
	return pageProgramsTestDecode(t, encoded, view)
}

// A reply's JSON, its programs member decoded into view where both are there.
func pageProgramsTestDecode(t *testing.T, encoded []byte, view any) map[string]any {
	t.Helper()
	reply := map[string]any{}
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatalf("the reply %s: %v", encoded, err)
	}
	if view != nil && reply["programs"] != nil {
		programs, err := json.Marshal(reply["programs"])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(programs, view); err != nil {
			t.Fatal(err)
		}
	}
	return reply
}

// A page Worker whose opened network holds entries, as open leaves it.
func pageProgramsTestWorker(entries []*pageComponentEntry) *pageWorker {
	return &pageWorker{ctx: context.Background(), databaseNamePrefix: indexedDbNamePrefix, opened: &pageNetwork{components: entries}}
}

// The page's route, entry to result, on this leg: program_list answers the member's programs, program_run starts the
// program's entry agent in the page's own Harness from its manifest, untainted for a trusted program and tainted for
// an untrusted one, and the page hears the agent's events to its end through the event function as JSON; program_show
// answers its page, program_stop stops what the page's Harness runs, and the global carries the archive calls.
func TestProgramsPageLegListAndRun(t *testing.T) {
	messages := pageHarnessTestEvents(t)
	harness, router, runs := newPageHarnessTest(t, nil, "The week went well.")
	harnessPart, err := newPageHarness(harness, nil, pageHarnessEventPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(harnessPart.Close)
	trusted := pageProgramsTestProgram("Weekly summary", true)
	untrusted := pageProgramsTestProgram("Imported digest", false)
	store := newPageProgramsTestStore(trusted, untrusted)
	// the page's Harness's agents, each with the program the test started it for, as the Sidecar's list reads them
	var startedLock sync.Mutex
	startedFor := map[sidecar.Id]sidecar.Id{}
	localAgents := func() ([]*sidecar.ProgramLocalAgent, error) {
		startedLock.Lock()
		defer startedLock.Unlock()
		agents := []*sidecar.ProgramLocalAgent{}
		for _, agent := range harness.Agents() {
			agents = append(agents, &sidecar.ProgramLocalAgent{AgentId: agent.Id(), Name: agent.Name(), Program: startedFor[agent.Id()],
				Running: agent.Running(), Abort: agent.Abort, RunId: agent.Run().Id()})
		}
		return agents, nil
	}
	list, err := sidecar.NewProgramList(&sidecar.ProgramListSources{Definitions: store.definitions, LocalAgents: localAgents,
		Tagged: func() bool { return false }, SidecarId: sidecar.NewId()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := sidecar.NewProgramRun(&sidecar.ProgramRunSources{Program: store.get,
		Harness: func() (*sidecar.Harness, error) { return harness, nil }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	part, err := newPagePrograms(&sidecar.ProgramPageHostArgs{
		List: func() (*sidecar.ProgramList, error) { return list, nil },
		Run:  func() (*sidecar.ProgramRun, error) { return run, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	entries := pageProgramsTestEntries(map[string]pageComponent{pageHarnessComponentName: harnessPart, pageProgramsComponentName: part})

	listed := &sidecar.ProgramListView{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"l1","op":"program_list","part":"all"}`, listed); reply["ok"] != true ||
		len(listed.All) != 2 || listed.All[0].Id != untrusted.Id || listed.All[1].Id != trusted.Id || listed.All[1].Trusted != true {
		t.Fatalf("program_list: %v %+v", reply, listed)
	}
	started := &sidecar.ProgramRunResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r1","op":"program_run","program":"`+trusted.Id.String()+`","inputs":{}}`, started); reply["ok"] != true ||
		started.Program != trusted.Id || started.Name == "" || started.Model != pageHarnessTestModel || started.Tainted {
		t.Fatalf("program_run: %v %+v", reply, started)
	}
	startedLock.Lock()
	startedFor[started.Agent] = trusted.Id
	startedLock.Unlock()
	events := pageHarnessTestUntil(t, messages, started.Agent.String(), "agent_settled")
	if len(events) == 0 || router.calls < 1 || runs.Tainted(started.Run) {
		t.Fatalf("the run in the page's Harness: %d events, %d model calls, tainted %v", len(events), router.calls, runs.Tainted(started.Run))
	}
	if agent, ok := harness.Agent(started.Agent); !ok || agent.Run().Id() != started.Run {
		t.Fatalf("the page's Harness holds no agent %s", started.Agent)
	}
	tainted := &sidecar.ProgramRunResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r2","op":"program_run","program":"`+untrusted.Id.String()+`"}`, tainted); reply["ok"] != true ||
		!tainted.Tainted || !runs.Tainted(tainted.Run) {
		t.Fatalf("an untrusted program's run: %v %+v", reply, tainted)
	}
	pageHarnessTestUntil(t, messages, tainted.Agent.String(), "agent_settled")
	page := &sidecar.ProgramPage{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"s1","op":"program_show","program":"`+trusted.Id.String()+`"}`, page); reply["ok"] != true {
		t.Fatalf("program_show: %v", reply)
	}
	// the program's agent settled above, so the page's Harness has nothing of it running to stop
	stopped := &sidecar.ProgramStopResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"s2","op":"program_stop","program":"`+trusted.Id.String()+`"}`, stopped); reply["ok"] != true ||
		len(stopped.Stopped) != 0 {
		t.Fatalf("program_stop: %v %+v", reply, stopped)
	}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r3","op":"program_run","program":"`+sidecar.NewId().String()+`"}`, nil); reply["ok"] != false ||
		reply["code"] != "not_found" || reply["id"] != "r3" {
		t.Fatalf("an unknown program's run: %v", reply)
	}
	// a part that did not start answers its operations unavailable, and the global carries the archive calls
	if reply := pageProgramsTestCall(t, pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: nil}),
		`{"id":"u1","op":"program_list"}`, nil); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "u1" {
		t.Fatalf("a part that did not start: %v", reply)
	}
	for _, name := range []string{pageProgramsImportCallName, pageProgramsExportCallName} {
		if pagePublishedCalls[name] == nil {
			t.Errorf("the global has no %s", name)
		}
	}
}

// The importer the page host reviews a drop with, here recording what it was handed.
type pageProgramsTestImporter struct {
	stateLock sync.Mutex
	reads     [][]byte
}

// Reads the whole drop and answers a sheet naming its SHA-256.
func (self *pageProgramsTestImporter) Review(ctx context.Context, input io.Reader, confirmed bool) (*sidecar.ProgramImportReview, error) {
	data, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	self.reads = append(self.reads, data)
	self.stateLock.Unlock()
	sum := sha256.Sum256(data)
	return &sidecar.ProgramImportReview{ReviewId: "review-1", Sha256: hex.EncodeToString(sum[:]), Name: "Dropped"}, nil
}

// Not reached here.
func (self *pageProgramsTestImporter) Import(ctx context.Context, reviewId string, choices *sidecar.ProgramImportChoices, confirmed bool) (*sidecar.ProgramImportResult, error) {
	return nil, sidecar.ErrProgramImportReviewExpired
}

// The drops the importer was handed.
func (self *pageProgramsTestImporter) handed() [][]byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([][]byte{}, self.reads...)
}

// A Blob of data, as a drop hands the page one.
func pageProgramsTestBlob(data []byte) js.Value {
	return js.Global().Get("Blob").New(js.Global().Get("Array").New(bytesToJs(data)))
}

// A file dropped onto ur.io's Harness (§29.9) reaches the page host in memory, from its Blob's stream one chunk at a
// time or from its bytes, whole and unchanged; one past the reader's compressed limit is refused too_large before a
// byte of it is read, whatever form it comes in; anything but a Blob or bytes is invalid; and a network with no
// programs part answers unavailable.
func TestProgramsPageImportFromBytesInMemory(t *testing.T) {
	data := bytes.Repeat([]byte("agentx drop "), 40_000)
	settings := sidecar.DefaultProgramSettings()
	settings.CompressedMaxByteCount = int64(len(data))
	importer := &pageProgramsTestImporter{}
	part, err := newPagePrograms(&sidecar.ProgramPageHostArgs{
		Import:   func() (sidecar.ProgramPageImporter, error) { return importer, nil },
		Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	worker := pageProgramsTestWorker(pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: part}))
	request := []byte(`{"id":"d1","op":"program_import_review"}`)
	sum := sha256.Sum256(data)
	for _, drop := range []js.Value{pageProgramsTestBlob(data), bytesToJs(data)} {
		sheet := &sidecar.ProgramImportReview{}
		if reply := pageProgramsTestDecode(t, worker.programImport(context.Background(), request, drop), sheet); reply["ok"] != true ||
			reply["id"] != "d1" || sheet.ReviewId != "review-1" || sheet.Sha256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("the drop's sheet: %v %+v", reply, sheet)
		}
	}
	handed := importer.handed()
	if len(handed) != 2 || !bytes.Equal(handed[0], data) || !bytes.Equal(handed[1], data) {
		t.Fatalf("the importer was handed %d drops", len(handed))
	}
	larger := append(append([]byte{}, data...), '!')
	for _, drop := range []js.Value{pageProgramsTestBlob(larger), bytesToJs(larger)} {
		if reply := pageProgramsTestDecode(t, worker.programImport(context.Background(), request, drop), nil); reply["ok"] != false ||
			reply["code"] != "too_large" || reply["id"] != "d1" {
			t.Fatalf("a drop past the limit: %v", reply)
		}
	}
	if reply := pageProgramsTestDecode(t, worker.programImport(context.Background(), request, js.ValueOf("not a file")), nil); reply["code"] != "invalid" {
		t.Fatalf("a drop that is no file: %v", reply)
	}
	if len(importer.handed()) != 2 {
		t.Fatalf("a refused drop reached the importer: %d drops", len(importer.handed()))
	}
	empty := pageProgramsTestWorker(pageProgramsTestEntries(map[string]pageComponent{}))
	if reply := pageProgramsTestDecode(t, empty.programImport(context.Background(), request, pageProgramsTestBlob(data)), nil); reply["code"] != "unavailable" {
		t.Fatalf("a network with no programs part: %v", reply)
	}
}

// The exporter the page host writes with, here writing fixed bytes for its one review.
type pageProgramsTestExporter struct {
	programId sidecar.Id
	archive   []byte
}

// The sheet of the one review.
func (self *pageProgramsTestExporter) Review(ctx context.Context, args *sidecar.ProgramExportArgs, confirmed bool) (*sidecar.ProgramExportReview, error) {
	return &sidecar.ProgramExportReview{ReviewId: "export-1", ProgramId: args.ProgramId, Name: "Weekly summary"}, nil
}

// The archive, for the one review alone.
func (self *pageProgramsTestExporter) Export(ctx context.Context, reviewId string, output io.Writer, confirmed bool) (*sidecar.ProgramExportResult, error) {
	if reviewId != "export-1" || !confirmed {
		return nil, sidecar.ErrProgramExportReviewExpired
	}
	if _, err := output.Write(self.archive); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(self.archive)
	return &sidecar.ProgramExportResult{ProgramId: self.programId, ByteCount: int64(len(self.archive)),
		Sha256: hex.EncodeToString(sum[:]), MediaType: sidecar.AgentxMediaType}, nil
}

// An export comes back to the page as a download (§29.7, T15): after the sheet, program_export answers the reply and a
// Blob of the .agentx media type holding exactly the archive; an expired review answers its refusal and no Blob, as
// does an archive past the compressed limit, and program_export sent as a plain request is refused as an archive call.
func TestProgramsPageExportAsBlob(t *testing.T) {
	programId := sidecar.NewId()
	archive := bytes.Repeat([]byte{0x1f, 0x8b, 0x08, 0x00}, 50_000)
	exporter := &pageProgramsTestExporter{programId: programId, archive: archive}
	part, err := newPagePrograms(&sidecar.ProgramPageHostArgs{
		Export: func() (sidecar.ProgramPageExporter, error) { return exporter, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	entries := pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: part})
	worker := pageProgramsTestWorker(entries)
	sheet := &sidecar.ProgramExportReview{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"e1","op":"program_export_review","program":"`+programId.String()+`"}`, sheet); reply["ok"] != true ||
		sheet.ReviewId != "export-1" || sheet.ProgramId != programId {
		t.Fatalf("program_export_review: %v %+v", reply, sheet)
	}
	encoded, blob := worker.programExport(context.Background(), []byte(`{"id":"e2","op":"program_export","review":"export-1"}`))
	exported := &sidecar.ProgramPageExported{}
	reply := pageProgramsTestDecode(t, encoded, exported)
	sum := sha256.Sum256(archive)
	if reply["ok"] != true || exported.Result == nil || exported.Result.Sha256 != hex.EncodeToString(sum[:]) ||
		exported.Result.MediaType != sidecar.AgentxMediaType {
		t.Fatalf("program_export: %v %+v", reply, exported)
	}
	if !blob.InstanceOf(js.Global().Get("Blob")) || blob.Get("type").String() != sidecar.AgentxMediaType || blob.Get("size").Int() != len(archive) {
		t.Fatalf("the download is no Blob of the archive: %v", blob)
	}
	buffer, err := awaitPromise(blob.Call("arrayBuffer"))
	if err != nil {
		t.Fatal(err)
	}
	if downloaded, ok := bytesFromJs(buffer); !ok || !bytes.Equal(downloaded, archive) {
		t.Fatal("the Blob does not hold the archive")
	}
	encoded, blob = worker.programExport(context.Background(), []byte(`{"id":"e3","op":"program_export","review":"spent"}`))
	if reply := pageProgramsTestDecode(t, encoded, nil); reply["ok"] != false || reply["code"] != "not_found" ||
		reply["reason"] != "export_review_expired" || !blob.IsNull() {
		t.Fatalf("an expired review: %v %v", reply, blob)
	}
	if reply := pageProgramsTestCall(t, entries, `{"id":"e4","op":"program_export","review":"export-1"}`, nil); reply["ok"] != false ||
		reply["code"] != "invalid" || reply["reason"] != sidecar.ProgramPageReasonArchiveCall {
		t.Fatalf("program_export as a plain request: %v", reply)
	}
	small := sidecar.DefaultProgramSettings()
	small.CompressedMaxByteCount = int64(len(archive) - 1)
	smallPart, err := newPagePrograms(&sidecar.ProgramPageHostArgs{
		Export:   func() (sidecar.ProgramPageExporter, error) { return exporter, nil },
		Settings: small,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(smallPart.Close)
	smallWorker := pageProgramsTestWorker(pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: smallPart}))
	encoded, blob = smallWorker.programExport(context.Background(), []byte(`{"id":"e5","op":"program_export","review":"export-1"}`))
	if reply := pageProgramsTestDecode(t, encoded, nil); reply["ok"] != false || reply["code"] != "too_large" || !blob.IsNull() {
		t.Fatalf("an archive past the limit: %v %v", reply, blob)
	}
}
