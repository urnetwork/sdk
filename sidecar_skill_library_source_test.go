//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A core's skills and report, and a daemon over them: params and answers go as JSON,
// the params read strictly, as the daemon does.
type testSkillLibraryCore struct {
	sidecarBackend
	view     *sidecar.SkillsView
	report   *sidecar.MissingCommandsView
	err      error
	noMethod bool
	asked    []string
}

func (self *testSkillLibraryCore) network() string { return "net" }

func (self *testSkillLibraryCore) ask(format string, args ...any) error {
	self.asked = append(self.asked, fmt.Sprintf(format, args...))
	return self.err
}

func (self *testSkillLibraryCore) View(ctx context.Context) (*sidecar.SkillsView, error) {
	return self.view, self.err
}

func (self *testSkillLibraryCore) SetLibrary(ctx context.Context, on bool) error {
	return self.ask("library %t", on)
}

func (self *testSkillLibraryCore) SetKept(ctx context.Context, kept bool) error {
	return self.ask("kept %t", kept)
}

func (self *testSkillLibraryCore) Update(ctx context.Context) error { return self.ask("update") }

func (self *testSkillLibraryCore) Remove(ctx context.Context, name string) error {
	return self.ask("remove %s", name)
}

func (self *testSkillLibraryCore) Missing(ctx context.Context) (*sidecar.MissingCommandsView, error) {
	return self.report, self.err
}

func (self *testSkillLibraryCore) SetMissing(ctx context.Context, on bool) error {
	return self.ask("report %t", on)
}

func (self *testSkillLibraryCore) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if self.noMethod {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
	}
	if confirmed != (method == sidecar.DaemonMethodSkillsRemove) {
		return fmt.Errorf("%s with confirmed %t", method, confirmed)
	}
	library, kept, name, report := &sidecar.DaemonSkillsLibraryParams{}, &sidecar.DaemonSkillsKeepParams{}, &sidecar.DaemonSkillsNameParams{}, &sidecar.DaemonBashMissingParams{}
	into := map[string]any{
		sidecar.DaemonMethodSkillsStatus: library, sidecar.DaemonMethodSkillsLibrary: library, sidecar.DaemonMethodSkillsUpdate: library,
		sidecar.DaemonMethodSkillsKeep: kept, sidecar.DaemonMethodSkillsRemove: name,
		sidecar.DaemonMethodBashMissingShow: report, sidecar.DaemonMethodBashMissingSet: report,
	}[method]
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if library.Network+kept.Network+name.Network+report.Network != "net" || library.Run+report.Run != "" || into == any(library) && !library.Default {
		return fmt.Errorf("%s of %s", method, encoded)
	}
	var reply any = self.view
	switch method {
	case sidecar.DaemonMethodSkillsStatus:
		err = self.err
	case sidecar.DaemonMethodSkillsLibrary:
		err = self.SetLibrary(ctx, library.On)
	case sidecar.DaemonMethodSkillsUpdate:
		err = self.Update(ctx)
	case sidecar.DaemonMethodSkillsKeep:
		err = self.SetKept(ctx, kept.Kept)
	case sidecar.DaemonMethodSkillsRemove:
		reply, err = &sidecar.SkillFound{Name: name.Name}, self.Remove(ctx, name.Name)
	case sidecar.DaemonMethodBashMissingShow:
		reply, err = self.report, self.err
	case sidecar.DaemonMethodBashMissingSet:
		reply, err = self.report, self.SetMissing(ctx, report.On)
	}
	if err != nil {
		// a refusal crosses as its words
		return &sidecarControlError{Message: "refused: " + err.Error()}
	}
	if encoded, err = json.Marshal(reply); err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func newTestSkillLibraryCore() *testSkillLibraryCore {
	return &testSkillLibraryCore{
		view: &sidecar.SkillsView{DefaultOn: true, Library: &sidecar.SkillLibraryStatus{Counter: 7, MadeMillis: 5, SkillCount: 3, ByteCount: 9, Problem: "busy"}, Own: []string{"deploy"}},
		report: &sidecar.MissingCommandsView{DefaultOn: true, Waiting: &sidecar.MissingCommandsReport{Other: 2}, Sent: []*sidecar.MissingCommandsSent{
			{TimeMillis: 8, Report: &sidecar.MissingCommandsReport{Commands: []*sidecar.MissingCommand{{Name: "gawk", Count: 4}, {Name: "rsync", Count: 1}}, Other: 1}},
		}},
	}
}

// The core in the app, and the daemon over the same.
func testSkillLibrarySources(core *testSkillLibraryCore) []*sidecarSkillLibraryCoreSource {
	return []*sidecarSkillLibraryCoreSource{{core: core}, {core: newSidecarSkillLibraryDaemon(core)}}
}

func TestSkillLibraryReadsTheSameOfADaemon(t *testing.T) {
	core := newTestSkillLibraryCore()
	for _, source := range testSkillLibrarySources(core) {
		read, err := source.skills(t.Context())
		connect.AssertEqual(t, nil, err)
		// a newer one that did not come leaves this one in use, and is no news
		connect.AssertEqual(t, &sidecarSkillLibraryRead{on: true, ownNames: []string{"deploy"}, library: sidecarSkillLibraryHeld{
			stateId: SidecarSkillLibraryHere, skillCount: 3, madeAtMillis: 5, byteCount: 9,
		}}, read)
		report, err := source.missing(t.Context())
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, true, report.on)
		connect.AssertEqual(t, 2, report.waiting.OtherCount)
		connect.AssertEqual(t, 1, len(report.sent))
		connect.AssertEqual(t, int64(8), report.sent[0].SentAtMillis)
		connect.AssertEqual(t, SidecarMissingCommand{Name: "gawk", Count: 4}, *report.sent[0].Commands.Get(0))
		connect.AssertEqual(t, 1, report.sent[0].OtherCount)
	}
	core.report.Waiting = &sidecar.MissingCommandsReport{Commands: []*sidecar.MissingCommand{}}
	for _, source := range testSkillLibrarySources(core) {
		report, err := source.missing(t.Context())
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, true, report.waiting == nil)
	}
}

func TestSkillLibraryTellsWhereItIs(t *testing.T) {
	for _, one := range []struct {
		library *sidecar.SkillLibraryStatus
		held    sidecarSkillLibraryHeld
	}{
		{nil, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryNone}},
		{&sidecar.SkillLibraryStatus{}, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}},
		{&sidecar.SkillLibraryStatus{Problem: "not\nout"}, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing, problemText: "not out"}},
		{&sidecar.SkillLibraryStatus{Waits: true}, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryWaiting}},
		{&sidecar.SkillLibraryStatus{Waits: true, Counter: 1, SkillCount: 2}, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryHere, skillCount: 2}},
		{&sidecar.SkillLibraryStatus{Deleted: true}, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryDeleted}},
	} {
		connect.AssertEqual(t, one.held, sidecarSkillLibraryHeldOf(one.library))
	}
}

func TestSkillLibraryIsAskedTheSameOfADaemon(t *testing.T) {
	core := newTestSkillLibraryCore()
	for _, source := range testSkillLibrarySources(core) {
		core.asked = nil
		ctx := t.Context()
		for _, err := range []error{
			source.setLibraryOn(ctx, false), source.setLibraryOn(ctx, true), source.setKept(ctx, false), source.setKept(ctx, true), source.update(ctx),
			source.removeOwn(ctx, "deploy"), source.setMissingOn(ctx, true), source.setMissingOn(ctx, false),
		} {
			connect.AssertEqual(t, nil, err)
		}
		connect.AssertEqual(t, []string{"library false", "library true", "kept false", "kept true", "update", "remove deploy", "report true", "report false"}, core.asked)
	}
}

func TestSkillLibraryTellsErrorsApart(t *testing.T) {
	core := newTestSkillLibraryCore()
	for _, source := range testSkillLibrarySources(core) {
		refusedAs := func(id string, err error) {
			t.Helper()
			got, _ := sidecarSkillLibraryErrorOf(err)
			connect.AssertEqual(t, id, got)
		}
		core.err = sidecar.ErrSkillsUnavailable
		refusedAs(SidecarViewNotBuilt, source.update(t.Context()))
		core.err = errors.New("the disk is full")
		refusedAs(SidecarSkillLibraryErrorFailed, source.setKept(t.Context(), false))
		// one that is gone is what the person wanted
		core.err = sidecar.ErrSkillAbsent
		connect.AssertEqual(t, nil, source.removeOwn(t.Context(), "deploy"))
	}

	daemon := testSkillLibrarySources(core)[1]
	core.err = sidecar.ErrSkillsPersonOnly
	id, _ := sidecarSkillLibraryErrorOf(daemon.setLibraryOn(t.Context(), true))
	connect.AssertEqual(t, SidecarSkillLibraryErrorNotAllowed, id)
	core.err = sidecar.ErrMissingCommandsPersonOnly
	id, _ = sidecarSkillLibraryErrorOf(daemon.setMissingOn(t.Context(), true))
	connect.AssertEqual(t, SidecarSkillLibraryErrorNotAllowed, id)

	// a daemon of an earlier version has neither
	core.err, core.noMethod = nil, true
	_, err := daemon.skills(t.Context())
	id, _ = sidecarSkillLibraryErrorOf(err)
	connect.AssertEqual(t, SidecarViewUpdateRequired, id)
	_, err = daemon.missing(t.Context())
	id, _ = sidecarSkillLibraryErrorOf(err)
	connect.AssertEqual(t, SidecarViewUpdateRequired, id)
	id, _ = sidecarSkillLibraryErrorOf(daemon.update(t.Context()))
	connect.AssertEqual(t, SidecarViewUpdateRequired, id)
}

// The app opens the page on the daemon it stands on, and there is one that says so
// where there is neither a core nor a daemon.
func TestSkillLibraryIsOpenedOnWhatTheAppHas(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	source, ok := newSidecarSkillLibrarySource(owner, daemon.api).(*sidecarSkillLibraryCoreSource)
	connect.AssertEqual(t, true, ok)
	_, ok = source.core.(*sidecarSkillLibraryDaemon)
	connect.AssertEqual(t, true, ok)
	connect.AssertEqual(t, true, source.current())

	source, ok = newSidecarSkillLibrarySource(&Sidecar{ctx: t.Context(), local: &sidecar.Sidecar{}}, nil).(*sidecarSkillLibraryCoreSource)
	connect.AssertEqual(t, true, ok)
	// a core that hasn't started has no answer yet
	_, err := source.skills(t.Context())
	connect.AssertEqual(t, true, errors.Is(err, sidecar.ErrComputeComponentUnavailable))
	_, err = source.missing(t.Context())
	connect.AssertEqual(t, true, errors.Is(err, sidecar.ErrComputeComponentUnavailable))

	_, ok = newSidecarSkillLibrarySource(&Sidecar{ctx: t.Context()}, nil).(sidecarSkillLibraryNoSource)
	connect.AssertEqual(t, true, ok)
}
