//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's programs wire against ur daemon's own (the root's program_daemon.go, which builds on desktop
// legs alone, as this file does): the method names are the daemon's, every params decodes whole into the daemon's,
// and over one list the local and remote backends answer List and Show alike, the daemon refusing the person's acts
// sent unconfirmed from under a harness and taking them as the app sends them.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's, none a Confirm method (the daemon reads Confirmed itself, under a harness alone),
// and each params decodes into the daemon's with no field left over.
func TestProgramsControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodProgramList:          sidecar.DaemonMethodProgramList,
		sidecarControlMethodProgramShow:          sidecar.DaemonMethodProgramShow,
		sidecarControlMethodProgramFavorite:      sidecar.DaemonMethodProgramFavorite,
		sidecarControlMethodProgramPick:          sidecar.DaemonMethodProgramPick,
		sidecarControlMethodProgramSingleAttempt: sidecar.DaemonMethodProgramSingleAttempt,
		sidecarControlMethodProgramStop:          sidecar.DaemonMethodProgramStop,
		sidecarControlMethodProgramKeep:          sidecar.DaemonMethodProgramKeep,
		sidecarControlMethodProgramRun:           sidecar.DaemonMethodProgramRun,
		sidecarControlMethodProgramStatus:        sidecar.DaemonMethodProgramStatus,
		sidecarControlMethodProgramItems:         sidecar.DaemonMethodProgramItems,
		sidecarControlMethodProgramRefine:        sidecar.DaemonMethodProgramRefine,
		sidecarControlMethodProgramNotify:        sidecar.DaemonMethodProgramNotify,
		sidecarControlMethodProgramFinishes:      sidecar.DaemonMethodProgramFinishes,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	served := map[string]bool{}
	for _, method := range sidecar.NewDaemonProgramMethods(&sidecar.DaemonProgramArgs{
		List: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramList, error) {
			return nil, errors.New("no list")
		},
	}) {
		served[method.Name] = true
		if method.Confirm {
			t.Errorf("%s is a Confirm method", method.Name)
		}
	}
	for _, name := range []string{sidecarControlMethodProgramList, sidecarControlMethodProgramShow,
		sidecarControlMethodProgramPick, sidecarControlMethodProgramSingleAttempt, sidecarControlMethodProgramFavorite, sidecarControlMethodProgramStop, sidecarControlMethodProgramKeep, sidecarControlMethodProgramRun, sidecarControlMethodProgramRefine,
		sidecarControlMethodProgramStatus, sidecarControlMethodProgramItems} {
		if !served[name] {
			t.Errorf("the daemon serves no %s", name)
		}
	}
	strict := func(label string, params any, into any) {
		t.Helper()
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s's params %s do not decode as the daemon's: %v", label, data, err)
		}
	}
	list := &sidecar.DaemonProgramListParams{}
	strict("list", &sidecarControlProgramListParams{Network: "n", Part: "running", Search: "nightly", Status: true}, list)
	if list.Part != "running" || list.Search != "nightly" || !list.Status || list.Favorites {
		t.Errorf("list's params read %+v", list)
	}
	strict("show", &sidecarControlProgramParams{Network: "n", Program: "p"}, &sidecar.DaemonProgramParams{})
	keep := &sidecar.DaemonProgramKeepParams{}
	strict("keep", &sidecarControlProgramKeepParams{Network: "n", Program: "p", Version: "v", PlanModels: map[string]string{"writer": "m"}}, keep)
	if keep.Program != "p" || keep.Version != "v" || keep.PlanModels["writer"] != "m" {
		t.Errorf("keep's params read %+v", keep)
	}
	strict("keep's reply", &sidecar.DaemonProgramKeepReply{}, &sidecarControlProgramKeepReply{})
	on := true
	favorite := &sidecar.DaemonProgramFavoriteParams{}
	strict("favorite", &sidecarControlProgramFavoriteParams{Network: "n", Program: "p", Favorite: &on}, favorite)
	if favorite.Favorite == nil || !*favorite.Favorite {
		t.Errorf("favorite's params read %+v", favorite)
	}
	notify := &sidecar.DaemonProgramNotifyParams{}
	strict("notify", &sidecarControlProgramNotifyParams{Network: "n", Program: "p", Notify: &on}, notify)
	if notify.Notify == nil || !*notify.Notify || notify.Program != "p" {
		t.Errorf("notify's params read %+v", notify)
	}
	finishes := &sidecar.DaemonProgramFinishesParams{}
	strict("finishes", &sidecarControlProgramFinishesParams{Network: "n", Acknowledge: []*sidecar.ProgramFinishNotice{{Reason: sidecar.ProgramFinishReasonStopped}}}, finishes)
	if len(finishes.Acknowledge) != 1 || finishes.Acknowledge[0].Reason != sidecar.ProgramFinishReasonStopped {
		t.Errorf("finishes' params read %+v", finishes)
	}
	refine := &sidecar.DaemonProgramRefineParams{}
	strict("refine", &sidecarControlProgramRefineParams{Network: "n", Program: "p", On: &on, Model: "model", Review: "review"}, refine)
	if refine.On == nil || !*refine.On || refine.Review != "review" || refine.Model != "model" || refine.Program != "p" {
		t.Errorf("refine params read %+v", refine)
	}
	run := &sidecar.DaemonProgramRunParams{}
	strict("run", &sidecarControlProgramRunParams{Network: "n", Program: "p", Inputs: map[string]string{"week": "2026-12-14"}}, run)
	if run.Program != "p" || run.Inputs["week"] != "2026-12-14" || run.Enclave != "" {
		t.Errorf("run's params read %+v", run)
	}
	strict("run on enclave", &sidecarControlProgramRunParams{Network: "n", Program: "p", Enclave: "build-box", Inputs: map[string]string{"input": "text"}}, run)
	if run.Enclave != "build-box" || run.Inputs["input"] != "text" {
		t.Error("remote target missing")
	}
	status := &sidecar.DaemonProgramStatusParams{}
	strict("status", &sidecarControlProgramStatusParams{Network: "n", Program: "p"}, status)
	if status.Program != "p" {
		t.Errorf("status's params read %+v", status)
	}
	items := &sidecar.DaemonProgramItemsParams{}
	strict("items", &sidecarControlProgramItemsParams{Network: "n", Program: "p", Step: "s", Run: "r", State: "failed",
		Search: "q", Cursor: "c"}, items)
	if items.Step != "s" || items.Run != "r" || items.State != "failed" || items.Search != "q" || items.Cursor != "c" {
		t.Errorf("items's params read %+v", items)
	}
}

// Over one list, the local backend and the remote one through the daemon's own methods answer List and Show alike;
// from under a harness the daemon refuses Favorite and Stop sent unconfirmed, and the remote backend sends them
// confirmed, so they are taken.
func TestProgramsListLocalAndOverDaemon(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Nightly review", "entry", "tester")
	world.program("Weekly report", "entry")
	world.card("entry", program.Id, world.self, "", sidecar.AgentStateWorking, "")
	world.card("tester", program.Id, sidecar.NewId(), "desk2", sidecar.AgentStateWaiting, "entry")
	world.localAgent("entry", program.Id)
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonProgramMethods(&sidecar.DaemonProgramArgs{
		List: func(ctx context.Context, call *sidecar.DaemonCall, network string) (*sidecar.ProgramList, error) {
			if network != "the paired network" {
				return nil, errors.New("another network")
			}
			return world.list()
		},
		// the caller runs under a harness, so an act needs its confirmation
		HarnessAncestor: func(ctx context.Context, call *sidecar.DaemonCall) bool { return true },
	}) {
		methods[method.Name] = method
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		method := methods[name]
		if method == nil {
			return nil, errors.New("method not found")
		}
		return method.Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params, Confirmed: confirmed})
	}
	local := world.wrapper()
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	for _, filter := range []string{"", `{"part":"running"}`, `{"part":"all","search":"WEEKLY"}`, `{"status":true}`} {
		localJson, err := local.List(filter)
		if err != nil {
			t.Fatal(err)
		}
		remoteJson, err := remote.List(filter)
		if err != nil {
			t.Fatal(err)
		}
		if localJson != remoteJson {
			t.Fatalf("%s: the local backend answered %s, the remote one %s", filter, localJson, remoteJson)
		}
	}
	localPage, err := local.Show(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	remotePage, err := remote.Show(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	if localPage != remotePage {
		t.Fatalf("Show: the local backend answered %s, the remote one %s", localPage, remotePage)
	}
	// the status object and a step's items answer alike on both backends, and a remote subscription hears the same
	migrator := world.measuredAgent("migrator", program.Id, sidecar.AgentStateWorking)
	query := `{"step":"migrate","run":"` + migrator.RunId.String() + `"}`
	localStatus, err := local.Status(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	remoteStatus, err := remote.Status(program.Id.String())
	if err != nil || localStatus != remoteStatus || !strings.Contains(localStatus, `"v":1`) {
		t.Fatalf("Status: the local backend answered %s, the remote one %s, %v", localStatus, remoteStatus, err)
	}
	localItems, err := local.Items(program.Id.String(), query)
	if err != nil {
		t.Fatal(err)
	}
	remoteItems, err := remote.Items(program.Id.String(), query)
	if err != nil || localItems != remoteItems {
		t.Fatalf("Items: the local backend answered %s, the remote one %s, %v", localItems, remoteItems, err)
	}
	absent := `{"step":"absent","run":"` + migrator.RunId.String() + `"}`
	if _, err := remote.Items(program.Id.String(), absent); err == nil || err.Error() != "no such step" {
		t.Fatalf("Items of an absent step over the daemon: %v", err)
	}
	listener := newTestProgramStatusListener()
	sub, err := remote.Subscribe(program.Id.String(), listener)
	if err != nil {
		t.Fatal(err)
	}
	heard := ""
	select {
	case heard = <-listener.heard:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the remote subscription heard nothing")
	}
	sub.Close()
	if heard != localStatus {
		t.Fatalf("the remote subscription heard %s, the local Status answered %s", heard, localStatus)
	}

	// sent unconfirmed from under a harness, the daemon refuses the person's acts
	on := true
	for _, act := range []struct {
		method string
		params any
	}{
		{method: sidecarControlMethodProgramFavorite, params: &sidecarControlProgramFavoriteParams{Network: "the paired network",
			Program: program.Id.String(), Favorite: &on}},
		{method: sidecarControlMethodProgramStop, params: &sidecarControlProgramParams{Network: "the paired network",
			Program: program.Id.String()}},
		{method: sidecarControlMethodProgramKeep, params: &sidecarControlProgramKeepParams{Network: "the paired network",
			Program: program.Id.String(), Version: program.Id.String()}},
	} {
		err := daemon.call(context.Background(), act.method, act.params, false, nil)
		if err == nil || err.Error() != sidecar.ErrProgramPersonAct.Error() {
			t.Errorf("%s unconfirmed: %v", act.method, err)
		}
	}
	world.stateLock.Lock()
	putCount, abortCount := len(world.puts), len(world.aborted)
	world.stateLock.Unlock()
	if putCount != 0 || abortCount != 0 {
		t.Fatalf("an unconfirmed act was taken: %d puts, %d aborts", putCount, abortCount)
	}
	// the remote backend sends them as the person's
	if err := remote.Favorite(program.Id.String(), true); err != nil {
		t.Errorf("Favorite: %v", err)
	}
	if err := remote.Stop(program.Id.String()); err != nil {
		t.Errorf("Stop: %v", err)
	}
	world.stateLock.Lock()
	putCount, abortCount = len(world.puts), len(world.aborted)
	world.stateLock.Unlock()
	if putCount != 1 || abortCount != 1 {
		t.Fatalf("the confirmed acts: %d puts, %d aborts", putCount, abortCount)
	}
}

// A paired program edit targets the reviewed program version and never models.set.
func TestProgramsControlPicker(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodProgramPick: map[string]bool{}})
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	program, version := sidecar.NewId(), sidecar.NewId()
	if err := remote.SetPick(program.String(), version.String(), "files", "worker+review:expert", true); err == nil {
		t.Fatal("a removed program role was sent to the host")
	}
	if err := remote.SetPick(program.String(), "", "files", "worker", false); err == nil {
		t.Fatal("accepted an absent version")
	}
	if err := remote.SetPick(program.String(), version.String(), "files", "worker+mentor:expert", true); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecar.DaemonMethodProgramPick || !calls[0].confirmed {
		t.Fatalf("calls %+v", calls)
	}
	params := &sidecar.DaemonProgramPickParams{}
	decoder := json.NewDecoder(bytes.NewReader(calls[0].params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(params); err != nil || params.Program != program.String() || params.Network != "the paired network" || !params.Acknowledged ||
		params.Pick == nil || params.Pick.Version != version || params.Pick.Task != "files" || params.Pick.Id != "worker+mentor:expert" {
		t.Fatalf("program choice %+v: %v", params, err)
	}
}

// A paired host can switch accounts, lose its response or publish a concurrent
// version. The preference write must never repeat or accept an unverified result.
type testProgramAttemptHost struct {
	*testComputeDaemon
	device        *Id
	program       sidecar.Id
	before, after sidecar.Id
	failure       string
	target        bool
	reads, writes int
}

// The currently paired identity.
func (self *testProgramAttemptHost) sidecarId() *Id { return self.device }

// Serve a read, one confirmed version change and a fresh read on the same connection.
func (self *testProgramAttemptHost) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	pick := map[string]any{"version": self.after, "task": "", "id": "worker+fallback:backup", "single_attempt": self.target}
	var reply any
	switch method {
	case sidecar.DaemonMethodProgramShow:
		in := &sidecar.DaemonProgramParams{}
		if err := decoder.Decode(in); err != nil || confirmed || in.Network != self.network() || in.Program != self.program.String() {
			return errors.New("invalid program read")
		}
		self.reads += 1
		row := &sidecar.ProgramListRow{Id: self.program, Name: "Reports"}
		if self.reads == 1 {
			pick["version"] = self.before
			pick["single_attempt"] = !self.target
			switch self.failure {
			case "absent":
				delete(pick, "single_attempt")
			case "invalid":
				pick["single_attempt"] = "false"
			case "old role":
				pick["id"] = "worker+review:expert"
			case "missing task":
				delete(pick, "task")
			case "stale":
				pick["version"] = sidecar.NewId()
			case "switched":
				self.device = NewId()
			}
		} else {
			switch self.failure {
			case "concurrent":
				pick["version"] = sidecar.NewId()
			case "old value":
				pick["single_attempt"] = !self.target
			case "pair":
				pick["id"] = "worker+mentor:expert"
			case "renamed":
				row.Name = "Changed"
			case "favorite":
				row.Favorite = true
			case "trust":
				row.Trusted = true
			case "readback switch":
				self.device = NewId()
			}
		}
		reply = map[string]any{"program": row, "entry": "writer", "pick": pick}
	case sidecar.DaemonMethodProgramSingleAttempt:
		self.writes += 1
		in := &sidecar.DaemonProgramSingleAttemptParams{}
		if err := decoder.Decode(in); err != nil || !confirmed || in.Network != self.network() || in.Program != self.program.String() || in.Version != self.before.String() ||
			in.SingleAttempt == nil || *in.SingleAttempt != self.target {
			return errors.New("unbound program change")
		}
		switch self.failure {
		case "lost":
			return errors.New("reply lost")
		case "missing proof":
			delete(pick, "version")
		case "reply switch":
			self.device = NewId()
		}
		reply = pick
	default:
		return errors.New("unrelated control")
	}
	answer, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, result)
}

// False is a real choice. A missing setting or stale pairing prevents the write.
func TestProgramsControlSingleAttempt(t *testing.T) {
	for _, single := range []bool{false, true} {
		for _, failure := range []string{"", "absent", "invalid", "old role", "missing task", "stale", "switched", "lost", "missing proof", "reply switch", "concurrent", "old value", "pair", "renamed", "trust", "favorite", "readback switch"} {
			host := &testProgramAttemptHost{testComputeDaemon: newTestComputeDaemon(nil), device: NewId(), program: sidecar.NewId(), before: sidecar.NewId(), after: sidecar.NewId(), target: single, failure: failure}
			remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: host})
			if err := remote.SetSingleAttempt(host.program.String(), host.before.String(), single, false); err == nil || host.reads != 0 {
				t.Fatal("unconfirmed change reached the host")
			}
			err := remote.SetSingleAttempt(host.program.String(), host.before.String(), single, true)
			if (err == nil) != (failure == "") || host.writes > 1 {
				t.Fatalf("single %t, failure %q, writes %d, error %v", single, failure, host.writes, err)
			}
			switch failure {
			case "absent", "invalid", "old role", "missing task", "stale", "switched":
				if host.writes != 0 || host.reads != 1 {
					t.Fatalf("%s reached the writer", failure)
				}
			case "lost", "missing proof", "reply switch":
				if host.writes != 1 || host.reads != 1 {
					t.Fatalf("%s did not stop after one write", failure)
				}
			default:
				if host.writes != 1 || host.reads != 2 {
					t.Fatalf("%s skipped readback", failure)
				}
			}
		}
	}
}
