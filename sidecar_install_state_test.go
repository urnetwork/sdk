//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A daemon that answers the one question, or refuses it.
type testInstallDaemon struct {
	sidecarBackend
	none      bool
	templates bool
	imports   bool
	err       error
	called    []string
}

func (self *testInstallDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.called = append(self.called, fmt.Sprintf("%s %s %t", method, encoded, confirmed))
	if self.err != nil {
		return self.err
	}
	encoded, err = json.Marshal(&sidecar.EnclaveProviderAnswer{None: self.none, Templates: self.templates, Imports: self.imports})
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, result)
}

func (self *testInstallDaemon) network() string {
	return "net"
}

// The core's answer, of this device or of the daemon's: an app decides nothing. A template
// goes by the core's word of templates alone, and an import by its word of imports.
func TestInstallStateIsTheCores(t *testing.T) {
	refusal := func(code int) error {
		return &sidecarControlError{Code: code, Message: "refused"}
	}
	for name, one := range map[string]struct {
		args      *sidecarComputeArgs
		templates string
		imports   string
		fails     bool
	}{
		"a core without either": {args: &sidecarComputeArgs{local: &sidecar.Sidecar{}}, templates: SidecarInstallNotYet, imports: SidecarInstallNotYet},
		"a daemon without either": {
			args: &sidecarComputeArgs{remote: &testInstallDaemon{none: true}}, templates: SidecarInstallNotYet, imports: SidecarInstallNotYet,
		},
		"a release's daemon":                      {args: &sidecarComputeArgs{remote: &testInstallDaemon{none: true, templates: true}}, imports: SidecarInstallNotYet},
		"a daemon with a provider":                {args: &sidecarComputeArgs{remote: &testInstallDaemon{templates: true, imports: true}}},
		"a daemon whose provider holds no import": {args: &sidecarComputeArgs{remote: &testInstallDaemon{templates: true}}, imports: SidecarInstallNotYet},
		"a daemon that says nothing of templates": {args: &sidecarComputeArgs{remote: &testInstallDaemon{imports: true}}, templates: SidecarInstallNotYet},
		"a daemon from before it": {
			args:      &sidecarComputeArgs{remote: &testInstallDaemon{err: refusal(sidecarControlCodeMethodNotFound)}},
			templates: SidecarInstallNotYet, imports: SidecarInstallNotYet,
		},
		"a daemon that failed": {args: &sidecarComputeArgs{remote: &testInstallDaemon{err: refusal(-32002)}}, fails: true},
		"no daemon":            {args: &sidecarComputeArgs{remote: &testInstallDaemon{err: errSidecarRemoteOffline}}, fails: true},
		"no core":              {args: &sidecarComputeArgs{}, fails: true},
	} {
		programs := newSidecarPrograms(one.args)
		for _, asked := range []struct {
			what string
			read func(ctx context.Context) (string, error)
			want string
		}{{"template", programs.templateInstallState, one.templates}, {"import", programs.importInstallState, one.imports}} {
			if installState, err := asked.read(t.Context()); installState != asked.want || (err != nil) != one.fails {
				t.Errorf("%s, %s: %q %v", name, asked.what, installState, err)
			}
			if daemon, ok := one.args.remote.(*testInstallDaemon); ok {
				connect.AssertEqual(t, []string{`enclave.provider {"network":"net"} false`}, daemon.called)
				daemon.called = nil
			}
		}
	}
}

// What the core refuses for want of an enclave never tells the person to check what
// they typed. With a provider an act may have begun, and stays unconfirmed.
func TestInstallRefusalsSayWhy(t *testing.T) {
	for _, unavailable := range []error{sidecar.ErrProgramTemplateUnavailable, sidecar.ErrProgramImportUnavailable} {
		for _, err := range []error{fmt.Errorf("preview: %w", unavailable), &sidecarControlError{Code: -32002, Message: "preview: " + unavailable.Error()}} {
			for _, none := range []bool{true, false} {
				programs := newSidecarPrograms(&sidecarComputeArgs{remote: &testInstallDaemon{none: none, templates: !none, imports: !none}})
				readState := programs.importInstallState
				if unavailable == sidecar.ErrProgramTemplateUnavailable {
					readState = programs.templateInstallState
				}
				_, reviewErr := sidecarInstallAnswer(t.Context(), readState, false, "", err)
				_, actErr := sidecarInstallAnswer(t.Context(), readState, true, "", err)
				review, act := SidecarReviewProblemUnavailable, SidecarReviewProblemActFailed
				if none {
					review, act = SidecarReviewProblemNotYet, SidecarReviewProblemNotYet
				}
				connect.AssertEqual(t, review, sidecarReviewProblem(reviewErr, SidecarReviewProblemRefused))
				connect.AssertEqual(t, act, sidecarReviewProblem(actErr, SidecarReviewProblemActFailed))
			}
		}
	}
	// no other refusal is taken for it, and nothing is asked
	daemon := &testInstallDaemon{none: true}
	programs := newSidecarPrograms(&sidecarComputeArgs{remote: daemon})
	_, err := sidecarInstallAnswer(t.Context(), programs.templateInstallState, false, "", sidecar.ErrProgramInvalid)
	connect.AssertEqual(t, SidecarReviewProblemRefused, sidecarReviewProblem(err, SidecarReviewProblemRefused))
	encoded, err := sidecarInstallAnswer(t.Context(), programs.templateInstallState, false, "{}", nil)
	connect.AssertEqual(t, "{}", string(encoded))
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, 0, len(daemon.called))
	connect.AssertEqual(t, SidecarInstallNotYet, SidecarReviewProblemNotYet)
}

var errTestInstallNotYet = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarInstallNotYet}

// T50, T51: the templates can be read, one can be opened, and no plan is asked for,
// also not the one of an update, which asks by itself.
func TestTemplatesCanBeReadBeforeTheyCanBeInstalled(t *testing.T) {
	for _, kind := range []string{SidecarTemplateInstall, SidecarTemplateUpdate, SidecarTemplateDrafts} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(kind)
			source.installs = SidecarInstallNotYet
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			shown := app.plan()
			connect.AssertEqual(t, SidecarInstallNotYet, shown.InstallState)
			connect.AssertEqual(t, SidecarReadContent, shown.Read.State)
			connect.AssertEqual(t, source.key, shown.Form.Template.Key)
			connect.AssertEqual(t, false, shown.Review.CanReview)
			connect.AssertEqual(t, "", shown.Review.Problem)
			connect.AssertEqual(t, true, shown.Plan == nil)
			connect.AssertEqual(t, 0, len(source.previewed))

			// the day somebody provides one, the same screen has its review
			source.set(func(source *testTemplatesSource) { source.installs = "" })
			later := newTestTemplatesApp(t, ownerCtx, source)
			defer later.vc.Close()
			plan := later.plan()
			connect.AssertEqual(t, "", plan.InstallState)
			if kind != SidecarTemplateDrafts && plan.Plan == nil {
				t.Fatalf("%s: %+v", kind, plan.Review)
			}
		})
	}
}

// Where the question could not be asked, the review's own refusal says it, and offers
// no other.
func TestTemplateReviewSaysNotYet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.installsErr = errors.New("unasked")
		source.previewErr = errTestInstallNotYet
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		shown := app.plan()
		connect.AssertEqual(t, "", shown.InstallState)
		connect.AssertEqual(t, SidecarReviewProblemNotYet, shown.Review.Problem)
		connect.AssertEqual(t, false, shown.Review.CanReview)
	})
}

// T54: the skills stay readable without a price, a release with none is empty, and one
// that can't be read still says that nothing can be got.
func TestSkillsCanBeReadBeforeTheyCanBeGot(t *testing.T) {
	for name, one := range map[string]struct {
		change func(source *testSkillSource)
		state  string
		count  int
	}{
		"skills":     {change: func(source *testSkillSource) {}, state: SidecarReadContent, count: 2},
		"none":       {change: func(source *testSkillSource) { source.official = false }, state: SidecarReadEmpty},
		"unreadable": {change: func(source *testSkillSource) { source.featuredErr = errSidecarViewUnavailable }, state: SidecarReadUnavailable},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSkillSource()
			source.installs = SidecarInstallNotYet
			one.change(source)
			app := newTestSkillsApp(t, ownerCtx, testSkillInstalledSource{source})
			defer app.vc.Close()
			app.vc.Start()
			shown := app.settle()
			if shown.InstallState != SidecarInstallNotYet || shown.Read.State != one.state || shown.SkillCount != one.count {
				t.Errorf("%s: %q %+v %d", name, shown.InstallState, shown.Read, shown.SkillCount)
			}
			if 0 < one.count {
				connect.AssertEqual(t, int64(0), shown.Categories.Get(0).Skills.Get(0).PricePerHourNanoUsd)
			}
		})
	}
	// a card without a price from a core that can install is not shown
	free := &testSkillSource{installs: "other", official: true, commit: testSkillPin, counts: map[string]int{}}
	_, err := readSidecarSkills(t.Context(), free, "")
	connect.AssertNotEqual(t, nil, err)
}

// T54, T55: where the price list can't be read the skills stay, with no price to tell,
// and a review says what is wrong. Once it reads, the review has the price.
func TestSkillsStayWhileTheirPriceCannotBeRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.pricesUnread = true
		source.detectErr = &sidecarReadError{offline: true}
		list := newTestSkillsApp(t, ownerCtx, testSkillInstalledSource{source})
		defer list.vc.Close()
		list.vc.Start()
		skills := list.settle()
		if skills.InstallState != "" || skills.Read.State != SidecarReadContent || skills.SkillCount != 2 {
			t.Fatalf("%q %+v %d", skills.InstallState, skills.Read, skills.SkillCount)
		}
		connect.AssertEqual(t, int64(0), skills.Categories.Get(0).Skills.Get(0).PricePerHourNanoUsd)

		app := newTestSkillGetApp(t, ownerCtx, source, testSkillFeatured)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Review()
		shown := app.settle()
		if shown.Skill == nil || shown.Skill.PricePerHourNanoUsd != 0 || shown.Preview != nil || shown.Review.Problem != SidecarReviewProblemOffline {
			t.Fatalf("%+v %+v %+v", shown.Skill, shown.Preview, shown.Review)
		}
		source.set(func(source *testSkillSource) { source.detectErr = nil })
		app.vc.Review()
		shown = app.settle()
		if shown.Preview == nil || shown.Preview.Offer.PricePerHourNanoUsd != 120000000 || shown.Review.Problem != "" {
			t.Fatalf("%+v %+v", shown.Preview, shown.Review)
		}
	})
	// a price beside the word that there is none is no answer
	_, ok := newSidecarSkills([]byte(`[{"price_per_hour":1,"price_unread":true}]`))
	connect.AssertEqual(t, false, ok)
}

// T55, T56: a skill can be read, and nothing is read or reviewed of it, of a link that
// was given or typed, of a file or of a copy.
func TestSkillIsNotReviewedBeforeItCanBeGot(t *testing.T) {
	for name, target := range map[string]sidecarSkillGetTarget{
		"skill":      testSkillFeatured,
		"skill copy": {name: "sample", isFeatured: true, isCopy: true},
		"link":       {link: "test/sample"},
		"typed":      {},
		"file":       {path: "/private/skill.zip", sha256: testSkillDigest},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSkillSource().acceptAll()
			source.installs = SidecarInstallNotYet
			app := newTestSkillGetApp(t, ownerCtx, source, target)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.SetLink("test/sample")
			app.vc.Review()
			shown := app.settle()
			if shown.InstallState != SidecarInstallNotYet || shown.Read.State != SidecarReadContent || shown.Review.CanReview || shown.Review.Problem != "" || shown.Preview != nil {
				t.Errorf("%s: %q %+v %+v", name, shown.InstallState, shown.Read, shown.Review)
			}
			connect.AssertEqual(t, target.isFeatured, shown.Skill != nil)
			connect.AssertEqual(t, 0, len(source.detects))
			connect.AssertEqual(t, 0, len(source.written()))
		})
	}
}

// T58: an import that is here from another day keeps its page, and its update says why
// there is none.
func TestSkillUpdateSaysNotYet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.installed = true
		source.updateErr = errTestInstallNotYet
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		shown := app.ask(SidecarSkillActUpdate, "")
		connect.AssertEqual(t, SidecarReviewProblemNotYet, shown.Review.Problem)
		connect.AssertEqual(t, false, shown.Review.CanReview)
		connect.AssertEqual(t, SidecarReadContent, shown.Read.State)
	})
}
