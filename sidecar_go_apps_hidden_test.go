//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// An app without Go apps (SidecarAppHost.SetGoAppsHidden) shows none, also of those on the person's other devices, whose
// core or daemon has them all the same.
func TestAnAppWithoutGoAppsShowsNone(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	if _, none := newSidecarGoAppsSource(owner, daemon.api).(sidecarGoAppsNoSource); none {
		t.Fatal("this Sidecar has no Go apps to hide")
	}
	(&sidecarAppLocal{owner: owner}).serve(sidecarAppServices{goAppsHidden: true})

	unavailable := func(name string, read func() *SidecarReadState) {
		t.Helper()
		var state *SidecarReadState
		for end := time.Now().Add(testSidecarTimeout); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if state = read(); state != nil && state.State == SidecarReadUnavailable {
				connect.AssertEqual(t, SidecarViewNotBuilt, state.ErrorId)
				return
			}
		}
		t.Fatalf("%s reads %+v", name, state)
	}
	apps := owner.OpenGoAppsViewController(daemon.api)
	defer apps.Close()
	apps.Start()
	unavailable("the list", func() *SidecarReadState { return apps.GetSnapshot().Read })
	list := apps.GetSnapshot()
	connect.AssertEqual(t, 0, list.Count)
	connect.AssertEqual(t, 0, list.NeedsYouCount)
	connect.AssertEqual(t, false, list.CanMake)

	app := owner.OpenGoAppViewController(daemon.api, "ur://files.example/apps/notes")
	defer app.Close()
	app.Start()
	unavailable("a Go app", func() *SidecarReadState { return app.GetSnapshot().Read })
	log := owner.OpenGoAppLogViewController(daemon.api, "ur://files.example/apps/notes")
	defer log.Close()
	log.Start()
	unavailable("its log", func() *SidecarReadState { return log.GetSnapshot().Read })
	compiler := owner.OpenGoCompilerViewController(daemon.api)
	defer compiler.Close()
	compiler.Start()
	unavailable("the compiler", func() *SidecarReadState { return compiler.GetSnapshot().Read })
}

// The engine isn't used either, whichever of the two the app says first.
func TestAnAppWithoutGoAppsGivesNoEngine(t *testing.T) {
	owner, _ := newTestFilesDaemon(t)
	role := &sidecarAppLocal{owner: owner}
	role.serve(sidecarAppServices{goAppsHidden: true, goAppEngines: &testHiddenGoAppEngines{}})
	if role.served.goAppEngines != nil || !owner.hidesGoApps() {
		t.Fatalf("it has %+v", role.served)
	}
	role.serve(sidecarAppServices{})
	connect.AssertEqual(t, false, owner.hidesGoApps())
}

type testHiddenGoAppEngines struct{ GoAppEngineHost }

type testGoSourceView struct {
	*testFileView
	hides bool
}

func (self *testGoSourceView) hidesGoApps() bool { return self.hides }

// The editor offers to build what is a Go app's source, and nothing in an app without them.
func TestFileEditorOffersToBuildAGoApp(t *testing.T) {
	for _, item := range []struct {
		path string
		is   bool
	}{
		{"home/api/main.go", true}, {"home/api/go.mod", true}, {"go.mod", true}, {"main_test.go", true},
		{"home/api/go.sum", false}, {"home/go.mod/notes.md", false}, {"home/.go", false}, {"notes.md", false}, {"", false},
	} {
		for _, hides := range []bool{false, true} {
			view := newFileEditorViewController(t.Context())
			view.source, view.started = &testGoSourceView{hides: hides}, true
			view.editor.Revision = &fileViewRevision{Path: item.path}
			if view.GetView().CanBuildGoApp != (item.is && !hides) {
				t.Errorf("%q with hidden %t", item.path, hides)
			}
			view.editor.Revision = nil
			connect.AssertEqual(t, false, view.GetView().CanBuildGoApp)
			view.source = nil
			view.Close()
		}
	}
}
