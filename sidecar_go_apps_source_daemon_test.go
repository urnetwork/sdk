//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon over a core with one Go app: params and answers go as JSON, the
// params read strictly, as the daemon does. Safe for concurrent use.
type testGoAppsDaemonBackend struct {
	sidecarBackend
	core *testGoAppsCore
	// the methods that a person has to have confirmed, that were
	confirmed []string
	// a watch's answers, one a call; after them a watch waits until it is cut off
	watches []func() (*sidecar.DaemonGoAppsReply, error)
	cursors []string
	// how often a device that takes long still has to be asked for
	waitCount int
	noMethod  bool

	stateLock sync.Mutex
}

func (self *testGoAppsDaemonBackend) network() string {
	return "net"
}

func testGoAppsParams[P any](params []byte, ok func(params *P) bool) *P {
	read := new(P)
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(read); err != nil || !ok(read) {
		panic(fmt.Sprintf("params %s: %v", params, err))
	}
	return read
}

func (self *testGoAppsDaemonBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if self.noMethod {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	}
	reply, err := self.answer(ctx, method, encoded, confirmed)
	if err != nil {
		var refusal *sidecar.GoAppRefusal
		if !errors.As(err, &refusal) {
			return err
		}
		reply = &sidecar.DaemonGoAppsReply{Refusal: refusal}
	}
	answer, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, result)
}

func (self *testGoAppsDaemonBackend) answer(ctx context.Context, method string, params []byte, confirmed bool) (*sidecar.DaemonGoAppsReply, error) {
	if method == sidecar.DaemonMethodGoAppsWatch {
		return self.watch(ctx, testGoAppsParams(params, func(params *sidecar.DaemonGoAppsWatchParams) bool { return params.Network == "net" }).Cursor)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if confirmed {
		self.confirmed = append(self.confirmed, strings.TrimPrefix(method, "goapps."))
	}
	core, reply := self.core, &sidecar.DaemonGoAppsReply{}
	var err error
	one := func() string {
		return testGoAppsParams(params, func(params *sidecar.DaemonGoAppsParams) bool { return params.Network == "net" && params.Key != "" }).Key
	}
	device := func() (string, *sidecar.Id) {
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsDeviceParams) bool { return params.Network == "net" })
		return read.Key, read.DeviceId
	}
	switch method {
	case sidecar.DaemonMethodGoAppsList:
		reply.Apps, err = core.List(ctx)
	case sidecar.DaemonMethodGoAppsPage:
		reply.Page, err = core.Page(ctx, one())
	case sidecar.DaemonMethodGoAppsResolve:
		reply.Key, err = core.Resolve(ctx, testGoAppsParams(params, func(params *sidecar.DaemonGoAppsResolveParams) bool { return params.Network == "net" }).Address)
	case sidecar.DaemonMethodGoAppsLog:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsLogParams) bool { return params.Network == "net" })
		page := &sidecar.GoAppLogPage{}
		if page, err = core.LogPage(ctx, &sidecar.GoAppLogArgs{Key: read.Key, DeviceId: read.DeviceId, Search: read.Search, BeforeSeq: read.BeforeSeq, Limit: read.Limit}); err == nil {
			reply.Lines, reply.More, reply.AsOfMillis = page.Lines, page.More, page.AsOfMillis
		}
	case sidecar.DaemonMethodGoAppsNew:
		reply.Key, err = core.New(ctx, testGoAppsParams(params, func(params *sidecar.DaemonGoAppsNewParams) bool { return params.Network == "net" }).Name)
	case sidecar.DaemonMethodGoAppsBuild:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsBuildParams) bool { return params.Network == "net" })
		err = core.Build(ctx, read.Key, read.AddModules, nil)
	case sidecar.DaemonMethodGoAppsBuildCancel:
		err = core.CancelBuild(ctx, one())
	case sidecar.DaemonMethodGoAppsPrepare:
		err = core.PrepareBuild(ctx, one())
	case sidecar.DaemonMethodGoAppsKept:
		testGoAppsParams(params, func(params *sidecar.DaemonGoAppsParams) bool { return params.Network == "net" })
		reply.KeptByteCount, err = core.CompilerKeptByteCount(ctx)
	case sidecar.DaemonMethodGoAppsKeptRemove:
		testGoAppsParams(params, func(params *sidecar.DaemonGoAppsParams) bool { return params.Network == "net" })
		err = core.RemoveCompilerKept(ctx)
	case sidecar.DaemonMethodGoAppsReview:
		reply.Review, err = core.Review(ctx, one())
	case sidecar.DaemonMethodGoAppsRun:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsRunParams) bool { return params.Network == "net" })
		err = core.Run(ctx, read.Key, read.Digest, read.PermissionKeys)
	case sidecar.DaemonMethodGoAppsAnswer:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsAnswerParams) bool {
			return params.Network == "net" && params.Answer != nil
		})
		err = core.Answer(ctx, read.Key, read.QuestionKey, read.Digest, read.Answer)
	case sidecar.DaemonMethodGoAppsStop:
		key, deviceId := device()
		err = core.Stop(ctx, key, deviceId)
	case sidecar.DaemonMethodGoAppsKeep:
		key, deviceId := device()
		err = core.Needed(ctx, key, deviceId)
	case sidecar.DaemonMethodGoAppsWithdraw:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsWithdrawParams) bool { return params.Network == "net" })
		err = core.Withdraw(ctx, read.Key, read.PermissionKey)
	case sidecar.DaemonMethodGoAppsBudget:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsBudgetParams) bool { return params.Network == "net" })
		err = core.SetDayBudget(ctx, read.Key, read.NanoUsd)
	case sidecar.DaemonMethodGoAppsPlaces:
		reply.Places, err = core.Places(ctx, one())
	case sidecar.DaemonMethodGoAppsRunOn:
		read := testGoAppsParams(params, func(params *sidecar.DaemonGoAppsRunOnParams) bool { return params.Network == "net" })
		if 0 < self.waitCount {
			self.waitCount -= 1
			return &sidecar.DaemonGoAppsReply{Waiting: true}, nil
		}
		err = core.RunOn(ctx, read.Key, read.DeviceId, read.Digest, read.PermissionKeys, nil)
	default:
		err = fmt.Errorf("no method %s", method)
	}
	if err != nil {
		return nil, err
	}
	return reply, nil
}

func (self *testGoAppsDaemonBackend) watch(ctx context.Context, cursor string) (*sidecar.DaemonGoAppsReply, error) {
	next := func() func() (*sidecar.DaemonGoAppsReply, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.cursors = append(self.cursors, cursor)
		if len(self.watches) == 0 {
			return nil
		}
		next := self.watches[0]
		self.watches = self.watches[1:]
		return next
	}()
	if next == nil {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return next()
}

func newTestGoAppsDaemonSource(backend *testGoAppsDaemonBackend) *sidecarGoAppsCoreSource {
	return &sidecarGoAppsCoreSource{core: &sidecarGoAppsDaemon{remote: func() sidecarBackend { return backend }}}
}

// The same page, review, places and log as from a core in the app itself.
func TestGoAppsOfADaemonReadAsTheCoresOwn(t *testing.T) {
	core := newTestGoAppsCore()
	core.lines = []*sidecar.GoAppLogLine{{Seq: 3, AtMillis: 1, Text: "a"}, {Seq: 4, AtMillis: 2, Text: "b", App: true}}
	ctx, key := t.Context(), core.page.App.Key
	own, daemon := newTestGoAppsCoreSource(core), newTestGoAppsDaemonSource(&testGoAppsDaemonBackend{core: core})
	same := func(read func(source sidecarGoAppsSource) (any, error)) {
		t.Helper()
		want, err := read(own)
		connect.AssertEqual(t, nil, err)
		got, err := read(daemon)
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, want, got)
	}
	same(func(source sidecarGoAppsSource) (any, error) { return source.apps(ctx) })
	same(func(source sidecarGoAppsSource) (any, error) { return source.page(ctx, key) })
	same(func(source sidecarGoAppsSource) (any, error) { return source.review(ctx, key) })
	same(func(source sidecarGoAppsSource) (any, error) { return source.places(ctx, key) })
	same(func(source sidecarGoAppsSource) (any, error) {
		return source.logPage(ctx, key, "", "", &sidecarPageRequest[SidecarGoAppLogRow]{older: true, rowCount: 1})
	})
}

// What the person does is said to be confirmed, and what a page reads is not.
func TestGoAppsOfADaemonAreAskedAsTheCoresOwn(t *testing.T) {
	core := newTestGoAppsCore()
	backend := &testGoAppsDaemonBackend{core: core, waitCount: 2}
	source := newTestGoAppsDaemonSource(backend)
	ctx, nas := t.Context(), sidecar.Id{2}.String()
	made, err := source.makeApp(ctx, "notes")
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, "repo:notes", made)
	kept, err := source.compilerKept(ctx)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, int64(179), kept)
	for _, err := range []error{
		source.prepare(ctx, "k"), source.removeCompilerKept(ctx),
		source.build(ctx, "k", true), source.cancelBuild(ctx, "k"), source.run(ctx, "k", "reviewed", []string{"p1"}),
		source.answer(ctx, "k", "q2", "published", &sidecarGoAppAnswer{accessId: SidecarGoAppAccessAllow, audienceId: "members", durationMillis: 3}),
		source.stop(ctx, "k", ""), source.stop(ctx, "k", nas), source.keep(ctx, "k", ""), source.withdraw(ctx, "k", "p1"),
		source.setDayBudget(ctx, "k", 4), source.runOn(ctx, "k", nas, "places", []string{"p1"}),
	} {
		connect.AssertEqual(t, nil, err)
	}
	connect.AssertEqual(t, []string{
		"new notes", "kept", "prepare k", "remove kept", "build k true true", "cancel k", "run k reviewed [p1]", "answer k q2 published allow members 3",
		"stop k -", "stop k 2", "needed k -", "withdraw k p1", "budget k 4", "run on k 2 places [p1]",
	}, core.asked)
	// the device that took long was asked for until it ran it
	connect.AssertEqual(t, []string{
		"new", "kept.remove", "build", "build.cancel", "run", "answer", "stop", "stop", "keep", "withdraw", "budget", "run_on", "run_on", "run_on",
	}, backend.confirmed)
}

func TestGoAppsOfADaemonTellErrorsApart(t *testing.T) {
	core := newTestGoAppsCore()
	backend := &testGoAppsDaemonBackend{core: core}
	source := newTestGoAppsDaemonSource(backend)
	refusedAs := func(id string, text string) {
		t.Helper()
		gotId, gotText := sidecarGoAppErrorOf(source.build(t.Context(), "k", false))
		connect.AssertEqual(t, id, gotId)
		connect.AssertEqual(t, text, gotText)
	}
	core.err = &sidecar.GoAppRefusal{Id: sidecar.GoAppRefusedNameTaken, Text: "another has it"}
	refusedAs(SidecarGoAppErrorNameTaken, "another has it")
	core.err = errSidecarRemoteOffline
	refusedAs(SidecarStaleOffline, "")
	// one of an earlier version has no Go apps
	backend.noMethod = true
	refusedAs(SidecarViewUpdateRequired, "")
	_, err := source.apps(t.Context())
	var readError *sidecarReadError
	connect.AssertEqual(t, true, errors.As(err, &readError) && readError.id == SidecarViewUpdateRequired)

	// an answer that holds nothing is not a Go app
	backend.noMethod, core.err, core.page = false, nil, &sidecar.GoAppPage{}
	_, err = (&sidecarGoAppsDaemon{remote: func() sidecarBackend { return backend }}).Page(t.Context(), "k")
	connect.AssertEqual(t, errSidecarGoAppsNoAnswer, err)
	source.core = &sidecarGoAppsDaemon{remote: func() sidecarBackend { return nil }}
	refusedAs(SidecarStaleOffline, "")
}

// It goes on from where it was after a failure, tells no change twice, and ends
// with whoever follows.
func TestGoAppsOfADaemonAreFollowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		changes := func(cursor string, all bool, changes ...*sidecar.GoAppKeyChange) func() (*sidecar.DaemonGoAppsReply, error) {
			return func() (*sidecar.DaemonGoAppsReply, error) {
				return &sidecar.DaemonGoAppsReply{Cursor: cursor, All: all, Changes: changes}, nil
			}
		}
		fails := func() (*sidecar.DaemonGoAppsReply, error) { return nil, errSidecarRemoteOffline }
		backend := &testGoAppsDaemonBackend{core: newTestGoAppsCore(), watches: []func() (*sidecar.DaemonGoAppsReply, error){
			changes("a-1", true), changes("a-3", false, &sidecar.GoAppKeyChange{Key: "k"}, &sidecar.GoAppKeyChange{Key: "l", LogOnly: true}),
			changes("a-3", false), fails, fails, fails, changes("b-1", true),
		}}
		source := newTestGoAppsDaemonSource(backend)
		told := make(chan string, 16)
		started := time.Now()
		sub := source.follow(func(key string, logOnly bool) { told <- fmt.Sprintf("%s %t", key, logOnly) })
		for _, want := range []string{" false", "k false", "l true", " false"} {
			connect.AssertEqual(t, want, <-told)
		}
		connect.AssertEqual(t, 7*time.Second, time.Since(started))
		sidecarViewSettle()
		sub.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, 0, len(told))
		connect.AssertEqual(t, []string{"", "a-1", "a-3", "a-3", "a-3", "a-3", "a-3", "b-1"}, backend.cursors)
	})
}
