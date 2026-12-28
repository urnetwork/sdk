//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The day in milliseconds, as a publish is asked for.
const testGoAppDayMillis = 24 * 60 * 60 * 1000

// A started app on a source that holds one Go app, made by change.
func openTestGoApp(t *testing.T, ownerCtx context.Context, change func(page *sidecarGoAppPage, app *sidecarGoApp)) (*testGoAppApp, *testGoAppsSource) {
	t.Helper()
	source := newTestGoAppsSource(testGoApp(1, "notes"))
	if change != nil {
		source.turn(change)
	}
	app := newTestGoAppApp(t, ownerCtx, source)
	app.vc.Start()
	app.settle()
	return app, source
}

func testGoAppFault(path string, line int64) *sidecarGoAppFault {
	return &sidecarGoAppFault{path: path, address: "ur://files.example/apps/notes/" + path, line: line, column: 3, message: "undefined: x"}
}

func testGoAppUseQuestion(key string) *sidecarGoAppQuestion {
	return &sidecarGoAppQuestion{
		key: key, digest: "digest-" + key, kindId: SidecarGoAppAskUse, thisDevice: true, area: "evs", thing: "ur://files.example/recipes",
		accessIds: []string{SidecarGoAppAccessReadWrite, SidecarGoAppAccessRead},
	}
}

func testGoAppPublishQuestion() *sidecarGoAppQuestion {
	return &sidecarGoAppQuestion{
		key: "p1", digest: "digest-p1", kindId: SidecarGoAppAskPublish, thisDevice: true, area: "tls", host: "api.home.ur.example",
		audienceIds:    []string{SidecarBridgeAudiencePublic, SidecarBridgeAudienceMembers, SidecarBridgeAudienceInvited},
		durationMillis: testGoAppDayMillis, longestDurationMillis: 7 * testGoAppDayMillis, endsWithApp: true,
	}
}

func TestGoAppWithNoFileOffersBuildAndWithNoSourceNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) { app.file = nil })
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, "notes", snapshot.Name)
		connect.AssertEqual(t, SidecarGoAppStateNotBuilt, snapshot.StateId)
		connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.PrimaryId)
		connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.BuildPrimaryId)
		connect.AssertEqual(t, false, snapshot.CanRun)
		connect.AssertEqual(t, 2, snapshot.Sources.Len())

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { page.files = page.files[:1] })
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.NoSource)
		connect.AssertEqual(t, false, snapshot.CanBuild)
		connect.AssertEqual(t, "", snapshot.PrimaryId)
		app.vc.Build()
		app.settle()
		connect.AssertEqual(t, "", source.asked())
	})
}

func TestGoAppAFolderWithNoGoModIsUnavailable(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app := newTestGoAppApp(t, ownerCtx, newTestGoAppsSource())
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, "", snapshot.PrimaryId)
	})
}

// A build shows as asked for until a page read after it, then by its phase, and
// a second tap builds nothing more.
func TestGoAppABuildIsAskedForOnceAndShowsItsPhase(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.actDelay = 5 * time.Second
			source.did = func(source *testGoAppsSource, act string) {
				source.turnWithLock(func(page *sidecarGoAppPage, app *sidecarGoApp) {
					app.building = act == "build"
					page.build = &sidecarGoAppBuild{}
					if app.building {
						page.build = &sidecarGoAppBuild{phaseId: SidecarGoAppPhaseModules, doneCount: 1, totalCount: 3}
					}
				})
			}
		})
		app.vc.Build()
		app.vc.Build()
		time.Sleep(time.Second)
		snapshot := app.read()
		connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.MakingId)
		connect.AssertEqual(t, false, snapshot.CanBuild)
		snapshot = app.settle()
		connect.AssertEqual(t, "build", source.asked())
		connect.AssertEqual(t, "", snapshot.MakingId)
		connect.AssertEqual(t, SidecarGoAppPhaseModules, snapshot.Build.PhaseId)
		connect.AssertEqual(t, int64(1), snapshot.Build.DoneCount)
		connect.AssertEqual(t, int64(3), snapshot.Build.TotalCount)
		connect.AssertEqual(t, "", snapshot.PrimaryId)
		connect.AssertEqual(t, "", snapshot.BuildPrimaryId)
		connect.AssertEqual(t, true, snapshot.CanCancelBuild)
		connect.AssertEqual(t, false, snapshot.CanRun)

		app.vc.CancelBuild()
		snapshot = app.settle()
		connect.AssertEqual(t, "build\ncancel build", source.asked())
		connect.AssertEqual(t, false, snapshot.CanCancelBuild)
		connect.AssertEqual(t, true, snapshot.CanBuild)
	})
}

// The first build in a browser downloads its tools. Nothing is brought and nothing
// is built before the person's yes to the very size they were shown.
func TestGoAppTheDownloadOfTheToolsIsAskedFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		fault := testGoAppFault("main.go", 4)
		fault.missingImport = "mod.example/a"
		tools := func(byteCount int64) func(page *sidecarGoAppPage, app *sidecarGoApp) {
			return func(page *sidecarGoAppPage, app *sidecarGoApp) {
				page.build = &sidecarGoAppBuild{toolsByteCount: byteCount, faults: []*sidecarGoAppFault{fault}}
			}
		}
		app, source := openTestGoApp(t, ownerCtx, tools(-1))
		defer app.vc.Close()

		// the size is not known yet
		snapshot := app.settle()
		connect.AssertEqual(t, false, snapshot.CanBuild)
		connect.AssertEqual(t, "", snapshot.BuildPrimaryId)
		connect.AssertEqual(t, int64(0), snapshot.Build.ToolsByteCount)
		app.vc.Build()
		connect.AssertEqual(t, false, app.settle().Build.AsksTools)

		source.turn(tools(40))
		source.tell("", false)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.CanBuild)
		connect.AssertEqual(t, false, snapshot.Build.AsksTools)
		// nobody was asked
		app.vc.AllowTools(40)
		app.settle()
		connect.AssertEqual(t, "", source.asked())

		app.vc.Build()
		connect.AssertEqual(t, true, app.settle().Build.AsksTools)
		app.vc.DismissTools()
		connect.AssertEqual(t, false, app.settle().Build.AsksTools)
		connect.AssertEqual(t, "", source.asked())

		// a yes to another size is none, and the build is the one that was asked for
		app.vc.AddModules()
		app.settle()
		source.turn(tools(50))
		source.tell("", false)
		app.settle()
		app.vc.AllowTools(40)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Build.AsksTools)
		connect.AssertEqual(t, int64(50), snapshot.Build.ToolsByteCount)
		connect.AssertEqual(t, "", source.asked())
		app.vc.AllowTools(50)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Build.AsksTools)
		connect.AssertEqual(t, "build with modules", source.asked())
	})
}

// Where nothing can be built the page says why, and Build is off. A file that
// another device built still runs.
func TestGoAppADeviceThatCantBuildSaysWhy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{cannotBuildId: SidecarGoAppCannotBuildTools, toolsByteCount: -1}
		})
		defer app.vc.Close()
		// what another device built runs here
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarGoAppCannotBuildTools, snapshot.Build.CannotBuildId)
		connect.AssertEqual(t, false, snapshot.CanBuild)
		connect.AssertEqual(t, true, snapshot.CanRun)
		connect.AssertEqual(t, SidecarGoAppDoRun, snapshot.PrimaryId)
		app.vc.Build()
		app.settle()
		connect.AssertEqual(t, "", source.asked())

		// and nothing does where the engine is too old
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{cannotBuildId: SidecarGoAppCannotBuildEngine, toolsByteCount: -1}
		})
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarGoAppCannotBuildEngine, snapshot.Build.CannotBuildId)
		connect.AssertEqual(t, false, snapshot.CanBuild)
		connect.AssertEqual(t, false, snapshot.CanRun)
		connect.AssertEqual(t, "", snapshot.PrimaryId)
		connect.AssertEqual(t, "", snapshot.BuildPrimaryId)
		app.vc.Run()
		app.vc.Build()
		app.settle()
		connect.AssertEqual(t, "", source.asked())
	})
}

// A page that opens has the compiler made ready, once. Meanwhile nothing waits:
// Build and Run stay, and the person can end it, which stays ended.
func TestGoAppAPageMakesTheCompilerReady(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {})
		defer app.vc.Close()
		app.settle()
		source.change(func(source *testGoAppsSource) { connect.AssertEqual(t, 1, source.prepareCount) })

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{phaseId: SidecarGoAppPhasePrepare, doneCount: 250, totalCount: 1000}
		})
		source.tell(testGoAppKey(1), false)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarGoAppPhasePrepare, snapshot.Build.PhaseId)
		connect.AssertEqual(t, true, snapshot.Build.Preparing)
		connect.AssertEqual(t, int64(250), snapshot.Build.DoneCount)
		connect.AssertEqual(t, true, snapshot.CanBuild)
		connect.AssertEqual(t, true, snapshot.CanRun)
		connect.AssertEqual(t, true, snapshot.CanCancelBuild)
		connect.AssertEqual(t, SidecarGoAppDoRun, snapshot.PrimaryId)
		connect.AssertEqual(t, SidecarGoAppDoRun, snapshot.BuildPrimaryId)

		source.change(func(source *testGoAppsSource) {
			source.did = func(source *testGoAppsSource, act string) {
				source.turnWithLock(func(page *sidecarGoAppPage, app *sidecarGoApp) { page.build = &sidecarGoAppBuild{} })
			}
		})
		app.vc.CancelBuild()
		snapshot = app.settle()
		connect.AssertEqual(t, "cancel build", source.asked())
		connect.AssertEqual(t, SidecarGoAppPhaseNone, snapshot.Build.PhaseId)
		connect.AssertEqual(t, false, snapshot.CanCancelBuild)
		app.vc.Refresh()
		app.settle()
		source.change(func(source *testGoAppsSource) { connect.AssertEqual(t, 1, source.prepareCount) })

		// of a build that waits for it, it is that build's
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.building = true
			page.build = &sidecarGoAppBuild{phaseId: SidecarGoAppPhasePrepare, doneCount: 1, totalCount: 1000}
		})
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Build.Preparing)
		connect.AssertEqual(t, false, snapshot.CanBuild)
		connect.AssertEqual(t, false, snapshot.CanRun)
		connect.AssertEqual(t, true, snapshot.CanCancelBuild)
		connect.AssertEqual(t, "", snapshot.BuildPrimaryId)
	})
}

// Nothing is made ready for a folder with nothing to build, where nothing can be
// built, and where the compiler has to be downloaded first.
func TestGoAppAPageMakesNothingReadyForNoBuild(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, change := range []func(page *sidecarGoAppPage, app *sidecarGoApp){
			func(page *sidecarGoAppPage, app *sidecarGoApp) { page.files = page.files[:1] },
			func(page *sidecarGoAppPage, app *sidecarGoApp) {
				page.build = &sidecarGoAppBuild{cannotBuildId: SidecarGoAppCannotBuildTools}
			},
			func(page *sidecarGoAppPage, app *sidecarGoApp) {
				page.build = &sidecarGoAppBuild{toolsByteCount: 45000000}
			},
			func(page *sidecarGoAppPage, app *sidecarGoApp) { page.build = &sidecarGoAppBuild{toolsByteCount: -1} },
		} {
			app, source := openTestGoApp(t, ownerCtx, change)
			app.settle()
			source.change(func(source *testGoAppsSource) { connect.AssertEqual(t, 0, source.prepareCount) })
			app.vc.Close()
		}
	})
}

// A run that its device made slow says so while it runs, and not after.
func TestGoAppARunThatIsInterpretedSaysThatItIsSlow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			run := testGoAppRun("", SidecarGoAppStateRunning)
			run.slow = true
			app.runs = []*sidecarGoAppRun{run}
		})
		defer app.vc.Close()
		connect.AssertEqual(t, true, app.settle().Runs.Get(0).Slow)
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			run := testGoAppRun("", SidecarGoAppStateFinished)
			run.slow = true
			app.runs = []*sidecarGoAppRun{run}
		})
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, false, app.settle().Runs.Get(0).Slow)
	})
}

// A build that failed keeps the file that was built before it, and Build is the
// page's button again.
func TestGoAppAFailedBuildKeepsTheLastFile(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{faults: []*sidecarGoAppFault{testGoAppFault("main.go", 4)}}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Build.Faulty)
		connect.AssertEqual(t, int64(1650000), snapshot.File.ByteCount)
		connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.BuildPrimaryId)
		connect.AssertEqual(t, SidecarGoAppDoRun, snapshot.PrimaryId)
		connect.AssertEqual(t, 1, snapshot.Faults.Count)
		connect.AssertEqual(t, 0, snapshot.Faults.Groups.Len())
		connect.AssertEqual(t, int64(4), app.holder.rows[0].Line)
		connect.AssertEqual(t, "ur://files.example/apps/notes/main.go", app.holder.rows[0].Address)

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{missingModules: []string{"mod.example/a@v1.0.0", "mod.example/b@v2.0.0"}}
		})
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Build.Faulty)
		connect.AssertEqual(t, 2, snapshot.Build.MissingModules.Len())
		connect.AssertEqual(t, 0, len(app.holder.rows))

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { page.build = &sidecarGoAppBuild{} })
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, SidecarGoAppDoRun, app.settle().BuildPrimaryId)
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { page.build = &sidecarGoAppBuild{sourceMoved: true} })
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.BuildPrimaryId)
		connect.AssertEqual(t, true, snapshot.File.SourceMoved)
	})
}

func TestGoAppFaultsAreGroupedByFileAndSearchedWhenThereAreMany(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		faultsOf := func(count int) []*sidecarGoAppFault {
			faults := []*sidecarGoAppFault{}
			for i := range count {
				// the files take turns, so a group is not a run of the build's own order
				faults = append(faults, testGoAppFault(fmt.Sprintf("file%d.go", i%3), int64(i+1)))
			}
			return faults
		}
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{faults: faultsOf(30)}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSizeMedium, snapshot.Faults.Size)
		connect.AssertEqual(t, 3, snapshot.Faults.Groups.Len())
		connect.AssertEqual(t, SidecarGoAppFaultGroup{Path: "file0.go", Count: 10}, *snapshot.Faults.Groups.Get(0))
		connect.AssertEqual(t, false, snapshot.Faults.CanSearch)
		connect.AssertEqual(t, "file0.go", app.holder.rows[9].Path)
		connect.AssertEqual(t, "file1.go", app.holder.rows[10].Path)

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{faults: faultsOf(300)}
		})
		source.tell(testGoAppKey(1), false)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarSizeLarge, snapshot.Faults.Size)
		connect.AssertEqual(t, true, snapshot.Faults.CanSearch)
		connect.AssertEqual(t, 50, snapshot.Faults.List.Count)
		app.vc.LoadMoreFaults()
		connect.AssertEqual(t, 100, app.settle().Faults.List.Count)

		app.vc.FindFaults("", "file2.go", true)
		snapshot = app.settle()
		connect.AssertEqual(t, 100, snapshot.Faults.Found)
		connect.AssertEqual(t, 300, snapshot.Faults.Count)
		// the other files stay to be picked
		connect.AssertEqual(t, 3, snapshot.Faults.Groups.Len())
		connect.AssertEqual(t, "file2.go", app.holder.rows[0].Path)
		app.vc.FindFaults("FILE1", "", false)
		connect.AssertEqual(t, 100, app.settle().Faults.Found)
		app.vc.FindFaults("nothing of the kind", "", false)
		snapshot = app.settle()
		connect.AssertEqual(t, 0, snapshot.Faults.Found)
		connect.AssertEqual(t, true, snapshot.Faults.CanSearch)

		// the next build's faults are looked at whole again
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { page.build = &sidecarGoAppBuild{} })
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, "", app.settle().Faults.Search)
	})
}

// Two faults at one place are two rows. The core adds a module for every package
// that misses one, so the page names each of them, once, before it asks.
func TestGoAppMissingPackagesCanBeAdded(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		missing := func(path string, line int64, name string) *sidecarGoAppFault {
			fault := testGoAppFault(path, line)
			fault.missingImport = name
			return fault
		}
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{faults: []*sidecarGoAppFault{testGoAppFault("main.go", 4)}}
		})
		defer app.vc.Close()
		connect.AssertEqual(t, 0, app.settle().Build.MissingImports.Len())
		app.vc.AddModules()
		app.settle()
		connect.AssertEqual(t, "", source.asked())

		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{faults: []*sidecarGoAppFault{
				testGoAppFault("main.go", 4), missing("main.go", 4, "mod.example/a/b"), missing("main.go", 5, "mod.example/c"), missing("page.go", 3, "mod.example/a/b"),
			}}
		})
		source.tell(testGoAppKey(1), false)
		snapshot := app.settle()
		connect.AssertEqual(t, 4, len(app.holder.rows))
		connect.AssertNotEqual(t, app.holder.rows[0].Key, app.holder.rows[1].Key)
		connect.AssertEqual(t, []string{"mod.example/a/b", "mod.example/c"}, snapshot.Build.MissingImports.getAll())
		app.vc.AddModules()
		app.settle()
		connect.AssertEqual(t, "build with modules", source.asked())
	})
}

// A file that has not run shows what it may do first, and nothing runs until the
// person confirms the very card they saw.
func TestGoAppTheFirstRunShowsWhatItMayDo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) { app.agentName = "ur.claude.1" })
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.heldReview = &sidecarGoAppReview{digest: "r1", areas: []string{"tls", "models", "quantum"}}
		})
		app.vc.Run()
		snapshot := app.settle()
		connect.AssertEqual(t, "", source.asked())
		connect.AssertEqual(t, "r1", snapshot.Review.Digest)
		connect.AssertEqual(t, "ur.claude.1", snapshot.Review.AgentName)
		connect.AssertEqual(t, false, snapshot.Review.Rebuilt)
		connect.AssertEqual(t, true, snapshot.Review.NeedsBudget)
		connect.AssertEqual(t, SidecarGoAppArea{Id: SidecarGoAppAreaTls}, *snapshot.Review.Areas.Get(0))
		connect.AssertEqual(t, SidecarGoAppArea{Id: SidecarGoAppAreaOther, Name: "quantum"}, *snapshot.Review.Areas.Get(2))

		app.vc.CancelRun()
		connect.AssertEqual(t, true, app.settle().Review == nil)
		app.vc.ConfirmRun("r1")
		app.settle()
		connect.AssertEqual(t, "", source.asked())

		app.vc.Run()
		app.settle()
		app.vc.ConfirmRun("r0")
		snapshot = app.settle()
		connect.AssertEqual(t, "", source.asked())
		connect.AssertEqual(t, SidecarGoAppDoRun, snapshot.FailedId)
		connect.AssertEqual(t, SidecarGoAppErrorChanged, snapshot.ErrorId)
		app.vc.ConfirmRun("r1")
		snapshot = app.settle()
		connect.AssertEqual(t, "run r1 []", source.asked())
		connect.AssertEqual(t, true, snapshot.Review == nil)
		connect.AssertEqual(t, "", snapshot.ErrorId)
	})
}

func TestGoAppAFileThatRanBeforeStartsAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.heldReview = &sidecarGoAppReview{digest: "r1", seen: true}
			source.did = func(source *testGoAppsSource, act string) {
				source.turnWithLock(func(page *sidecarGoAppPage, app *sidecarGoApp) {
					app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
				})
			}
		})
		app.vc.Run()
		snapshot := app.settle()
		connect.AssertEqual(t, "run r1 []", source.asked())
		connect.AssertEqual(t, SidecarGoAppStateRunning, snapshot.StateId)
		connect.AssertEqual(t, SidecarGoAppDoStop, snapshot.PrimaryId)
		connect.AssertEqual(t, false, snapshot.CanRun)
	})
}

// A page that is closed before the card came runs nothing later, though the file
// ran before.
func TestGoAppARunThatWasNotReadInTimeNeverStarts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.heldReview, source.delay = &sidecarGoAppReview{digest: "r1", seen: true}, 5*time.Second
		})
		app.vc.Run()
		time.Sleep(time.Second)
		connect.AssertEqual(t, SidecarGoAppDoRun, app.read().MakingId)
		app.vc.Stop()
		app.settle()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, "", snapshot.MakingId)
		connect.AssertEqual(t, "", source.asked())

		app.vc.Run()
		time.Sleep(time.Second)
		app.vc.CancelRun()
		connect.AssertEqual(t, "", app.settle().MakingId)
		connect.AssertEqual(t, "", source.asked())
	})
}

// After a rebuild the changes show, no earlier permission is ticked, and one that
// was ticked is dropped once the source moved on again.
func TestGoAppARebuiltFileKeepsNoPermissionByItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		reviewOf := func(digest string) *sidecarGoAppReview {
			return &sidecarGoAppReview{
				digest: digest, areas: []string{"evs"}, rebuilt: true,
				changes: []*sidecarGoAppChange{{path: "main.go", kindId: SidecarGoAppChangeChanged, before: "a\nb\nc\n", after: "a\nB\nc\nd\n"}},
				permissions: []*sidecarGoAppPermission{
					{key: "one", area: "evs", thing: "ur://files.example/recipes", accessId: SidecarGoAppAccessRead},
					{key: "two", area: "mail", accessId: SidecarGoAppAccessAllow},
				},
			}
		}
		source.change(func(source *testGoAppsSource) { source.heldReview = reviewOf("r1") })
		app.vc.Run()
		snapshot := app.settle()
		change := snapshot.Review.Changes.Get(0)
		connect.AssertEqual(t, 2, change.AddedCount)
		connect.AssertEqual(t, 1, change.RemovedCount)
		connect.AssertEqual(t, true, change.Lines == nil)
		for _, permission := range snapshot.Review.Permissions.getAll() {
			connect.AssertEqual(t, false, permission.Kept)
		}
		app.vc.OpenChange("main.go", true)
		app.vc.KeepPermission("one", true)
		app.vc.KeepPermission("another", true)
		snapshot = app.settle()
		connect.AssertEqual(t, true, 0 < snapshot.Review.Changes.Get(0).Lines.Len())
		connect.AssertEqual(t, true, snapshot.Review.Permissions.Get(0).Kept)
		connect.AssertEqual(t, false, snapshot.Review.Permissions.Get(1).Kept)

		// built again meanwhile: the core refuses, and the card is another one
		source.change(func(source *testGoAppsSource) {
			source.heldReview, source.actErr = reviewOf("r2"), &sidecarGoAppRefusal{id: SidecarGoAppErrorChanged}
		})
		app.vc.ConfirmRun("r1")
		snapshot = app.settle()
		connect.AssertEqual(t, "run r1 [one]", source.asked())
		connect.AssertEqual(t, SidecarGoAppErrorChanged, snapshot.ErrorId)
		connect.AssertEqual(t, "r2", snapshot.Review.Digest)
		connect.AssertEqual(t, false, snapshot.Review.Permissions.Get(0).Kept)
		source.change(func(source *testGoAppsSource) { source.actErr = nil })
		app.vc.ConfirmRun("r2")
		app.settle()
		connect.AssertEqual(t, "run r1 [one]\nrun r2 []", source.asked())
	})
}

// A card that is read again by itself never starts the run, even once the file is
// one that ran.
func TestGoAppACardReadAgainNeverRunsByItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) { source.heldReview = &sidecarGoAppReview{digest: "r1"} })
		app.vc.Run()
		app.settle()
		app.vc.Stop()
		app.settle()
		source.change(func(source *testGoAppsSource) { source.heldReview = &sidecarGoAppReview{digest: "r1", seen: true} })
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Review == nil)
		connect.AssertEqual(t, "", source.asked())
	})
}

// A card that is read again while the person does something else ends nothing of that,
// and stays closed once its run went through.
func TestGoAppACardReadAgainLeavesWhatIsBeingDone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) { source.heldReview = &sidecarGoAppReview{digest: "r1"} })
		app.vc.Run()
		app.settle()
		app.vc.Stop()
		app.settle()
		source.change(func(source *testGoAppsSource) { source.delay, source.actDelay = 5*time.Second, 20*time.Second })
		app.vc.Start()
		time.Sleep(time.Second)
		app.vc.ConfirmRun("r1")
		// the page and the card have been read again by now, and the run still goes on
		time.Sleep(12 * time.Second)
		connect.AssertEqual(t, SidecarGoAppDoRun, app.read().MakingId)
		snapshot := app.settle()
		connect.AssertEqual(t, "", snapshot.MakingId)
		connect.AssertEqual(t, true, snapshot.Review == nil)
		connect.AssertEqual(t, "run r1 []", source.asked())
	})
}

func TestGoAppAQuestionIsAnsweredAsItWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning), testGoAppRun("nas", SidecarGoAppStateRunning)}
			away := testGoAppUseQuestion("q2")
			away.thisDevice, away.deviceId, away.deviceName = false, "nas", "nas"
			app.runs[1].online = false
			app.questions = []*sidecarGoAppQuestion{testGoAppUseQuestion("q1"), away}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarGoAppStateWaiting, snapshot.StateId)
		connect.AssertEqual(t, "", snapshot.PrimaryId)
		question := snapshot.Questions.Get(0)
		connect.AssertEqual(t, "read_write read deny", strings.Join(question.AccessIds.getAll(), " "))
		connect.AssertEqual(t, true, question.CanAnswer)
		connect.AssertEqual(t, false, snapshot.Questions.Get(1).CanAnswer)
		connect.AssertEqual(t, "nas", snapshot.Questions.Get(1).DeviceName)

		app.vc.Answer("q1", "digest-of-another", SidecarGoAppAccessRead)
		connect.AssertEqual(t, SidecarGoAppErrorChanged, app.settle().ErrorId)
		app.vc.Answer("q3", "digest-q3", SidecarGoAppAccessRead)
		connect.AssertEqual(t, SidecarGoAppErrorGone, app.settle().ErrorId)
		app.vc.Answer("q2", "digest-q2", SidecarGoAppAccessRead)
		connect.AssertEqual(t, SidecarGoAppErrorDeviceOffline, app.settle().ErrorId)
		// not among what it can be answered with
		app.vc.Answer("q1", "digest-q1", SidecarGoAppAccessAllow)
		app.settle()
		connect.AssertEqual(t, "", source.asked())
		app.vc.Answer("q1", "digest-q1", SidecarGoAppAccessRead)
		app.settle()
		connect.AssertEqual(t, "answer q1 digest-q1 read", source.asked())
	})
}

// A publish starts with the members, says when strangers could open it, and is
// sent as the card shows it or not at all.
func TestGoAppAPublishIsForTheMembersUntilThePersonChooses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
			app.questions = []*sidecarGoAppQuestion{testGoAppPublishQuestion()}
		})
		defer app.vc.Close()
		question := app.settle().Questions.Get(0)
		connect.AssertEqual(t, "api.home.ur.example", question.Host)
		connect.AssertEqual(t, SidecarBridgeAudienceMembers, question.AudienceId)
		connect.AssertEqual(t, false, question.Strangers)
		connect.AssertEqual(t, int64(testGoAppDayMillis), question.DurationMillis)
		connect.AssertEqual(t, fmt.Sprint([]int64{testGoAppDayMillis / 24, testGoAppDayMillis, 7 * testGoAppDayMillis}), fmt.Sprint(question.DurationsMillis.getAll()))
		connect.AssertEqual(t, true, question.EndsWithApp)
		connect.AssertEqual(t, true, question.CanRunOn)

		// longer than the network lets it, and an audience it does not offer
		app.vc.SetPublish("p1", "digest-p1", SidecarBridgeAudiencePublic, 30*testGoAppDayMillis)
		app.vc.SetPublish("p1", "digest-p1", SidecarBridgeAudienceLink, testGoAppDayMillis)
		connect.AssertEqual(t, SidecarBridgeAudienceMembers, app.settle().Questions.Get(0).AudienceId)
		app.vc.SetPublish("p1", "digest-p1", SidecarBridgeAudiencePublic, 7*testGoAppDayMillis)
		question = app.settle().Questions.Get(0)
		connect.AssertEqual(t, SidecarBridgeAudiencePublic, question.AudienceId)
		connect.AssertEqual(t, true, question.Strangers)

		// a plain yes says nothing of who may open it
		app.vc.Answer("p1", "digest-p1", SidecarGoAppAccessAllow)
		app.settle()
		app.vc.Publish("p1", "digest-p1", SidecarBridgeAudienceMembers, 7*testGoAppDayMillis)
		connect.AssertEqual(t, SidecarGoAppErrorChanged, app.settle().ErrorId)
		connect.AssertEqual(t, "", source.asked())
		app.vc.Publish("p1", "digest-p1", SidecarBridgeAudiencePublic, 7*testGoAppDayMillis)
		app.settle()
		connect.AssertEqual(t, fmt.Sprintf("answer p1 digest-p1 allow public %d", 7*testGoAppDayMillis), source.asked())
	})
}

// What was chosen for one question is not carried to another in its place.
func TestGoAppAChoiceOfOnePublishIsNotTheNextOnes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
			app.questions = []*sidecarGoAppQuestion{testGoAppPublishQuestion()}
		})
		defer app.vc.Close()
		app.vc.SetPublish("p1", "digest-p1", SidecarBridgeAudiencePublic, testGoAppDayMillis)
		connect.AssertEqual(t, SidecarBridgeAudiencePublic, app.settle().Questions.Get(0).AudienceId)
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			next := testGoAppPublishQuestion()
			next.digest, next.host = "digest-p1-again", "admin.home.ur.example"
			app.questions = []*sidecarGoAppQuestion{next}
		})
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, SidecarBridgeAudienceMembers, app.settle().Questions.Get(0).AudienceId)
		app.vc.Answer("p1", "digest-p1-again", SidecarGoAppAccessDeny)
		app.settle()
		connect.AssertEqual(t, "answer p1 digest-p1-again deny", source.asked())
	})
}

// Once the person chose, the name is this device's own approval to decide, and the
// question takes no other answer.
func TestGoAppAPublishThatWasChosenWaitsForItsApproval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
			app.questions = []*sidecarGoAppQuestion{testGoAppPublishQuestion()}
		})
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) {
			source.did = func(source *testGoAppsSource, act string) {
				source.turnWithLock(func(page *sidecarGoAppPage, app *sidecarGoApp) {
					chosen := testGoAppPublishQuestion()
					chosen.approvalId = "approval-1"
					app.questions = []*sidecarGoAppQuestion{chosen}
				})
			}
		})
		app.vc.Publish("p1", "digest-p1", SidecarBridgeAudienceMembers, testGoAppDayMillis)
		question := app.settle().Questions.Get(0)
		connect.AssertEqual(t, "approval-1", question.ApprovalId)
		connect.AssertEqual(t, false, question.CanAnswer)
		asked := source.asked()
		app.vc.Publish("p1", "digest-p1", SidecarBridgeAudienceMembers, testGoAppDayMillis)
		app.vc.Answer("p1", "digest-p1", SidecarGoAppAccessDeny)
		app.vc.SetPublish("p1", "digest-p1", SidecarBridgeAudiencePublic, testGoAppDayMillis)
		connect.AssertEqual(t, SidecarBridgeAudienceMembers, app.settle().Questions.Get(0).AudienceId)
		connect.AssertEqual(t, asked, source.asked())
	})
}

func TestGoAppStopGoesPastWhatIsBeingDone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning), testGoAppRun("nas", SidecarGoAppStateRunning)}
			app.runs[0].idle = true
			page.permissions = []*sidecarGoAppPermission{{key: "one", area: "evs", accessId: SidecarGoAppAccessRead}}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.WithdrawStops)
		connect.AssertEqual(t, true, snapshot.Runs.Get(0).Idle)
		source.change(func(source *testGoAppsSource) { source.actDelay = 20 * time.Second })
		app.vc.KeepRunning("")
		time.Sleep(time.Second)
		app.vc.Withdraw("one")
		app.vc.StopGoApp("elsewhere")
		app.vc.StopGoApp("nas")
		time.Sleep(time.Second)
		snapshot = app.read()
		connect.AssertEqual(t, "keep \"\"\nstop \"nas\"", source.asked())
		connect.AssertEqual(t, SidecarGoAppDoKeep, snapshot.MakingId)
		connect.AssertEqual(t, true, snapshot.Stopping)
		connect.AssertEqual(t, false, snapshot.CanStop)
		snapshot = app.settle()
		connect.AssertEqual(t, "", snapshot.MakingId)
		connect.AssertEqual(t, false, snapshot.Stopping)
		app.vc.Withdraw("one")
		app.settle()
		connect.AssertEqual(t, "keep \"\"\nstop \"nas\"\nwithdraw one", source.asked())
	})
}

func TestGoAppTheDaysBudgetIsAnAmountOrNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			file := *app.file
			file.areas = []string{"models"}
			app.file = &file
			page.dayBudgetNanoUsd, page.spentTodayNanoUsd = 2_500_000_000, 100
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Spends)
		connect.AssertEqual(t, sidecarUsdText(2_500_000_000), snapshot.DayBudgetUsd)
		for _, usd := range []string{"a lot", "-1", "1e9", "0-0"} {
			app.vc.DismissError()
			app.vc.SetDayBudget(usd)
			connect.AssertEqual(t, SidecarGoAppErrorAmount, app.settle().ErrorId)
		}
		connect.AssertEqual(t, "", source.asked())
		for _, usd := range []string{"1.5", "", "0.00", " 0 "} {
			app.vc.SetDayBudget(usd)
			connect.AssertEqual(t, "", app.settle().ErrorId)
		}
		connect.AssertEqual(t, "budget 1500000000\nbudget 0\nbudget 0\nbudget 0", source.asked())
	})
}

func TestGoAppKeepRunningOnTakesOnlyADeviceThatIsOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
			app.runs[0].endsWithApp = true
			page.dataHere = true
		})
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) { source.heldPlaces = &sidecarGoAppPlaces{digest: "l0"} })
		connect.AssertEqual(t, true, app.settle().CanRunOn)
		app.vc.OpenPlaces(true)
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Places.Read.State)

		source.change(func(source *testGoAppsSource) {
			source.heldPlaces = &sidecarGoAppPlaces{
				digest: "l1", hosts: []string{"api.home.ur.example"},
				places: []*sidecarGoAppPlace{
					{deviceId: "nas", deviceName: "nas", placeId: SidecarGoAppPlaceDevice, online: true},
					{deviceId: "laptop", deviceName: "dana-laptop", placeId: SidecarGoAppPlaceDevice},
					{deviceId: "box", deviceName: "box", placeId: SidecarGoAppPlaceEnclave, online: true, running: true},
				},
			}
			source.did = func(source *testGoAppsSource, act string) {
				source.turnWithLock(func(page *sidecarGoAppPage, app *sidecarGoApp) {
					app.runs = append(app.runs[:1:1], testGoAppRun("nas", SidecarGoAppStateRunning))
				})
			}
		})
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, "api.home.ur.example", snapshot.Places.Hosts.Get(0))
		connect.AssertEqual(t, true, snapshot.Places.DataHere)
		connect.AssertEqual(t, false, snapshot.Places.CanMoveData)
		connect.AssertEqual(t, false, snapshot.Places.CanRunOn)
		app.vc.PickPlace("laptop")
		app.vc.PickPlace("box")
		connect.AssertEqual(t, false, app.settle().Places.CanRunOn)
		app.vc.PickPlace("nas")
		connect.AssertEqual(t, true, app.settle().Places.CanRunOn)
		app.vc.RunOn("laptop", "l1")
		connect.AssertEqual(t, SidecarGoAppErrorChanged, app.settle().ErrorId)
		app.vc.RunOn("nas", "l0")
		app.settle()
		connect.AssertEqual(t, "", source.asked())
		app.vc.RunOn("nas", "l1")
		snapshot = app.settle()
		connect.AssertEqual(t, "run on nas l1", source.asked())
		connect.AssertEqual(t, true, snapshot.Places == nil)
		// this app can close now
		connect.AssertEqual(t, true, snapshot.GoesOnWithout)
		connect.AssertEqual(t, "nas", snapshot.OtherNames.Get(0))
		connect.AssertEqual(t, true, snapshot.DataHere)
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { app.runs = app.runs[:1] })
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, false, app.settle().DataHere)
	})
}

// Another device takes its time, and nothing here waits for it. What it answers
// is said, though the card was closed.
func TestGoAppNothingWaitsForAnotherDeviceToRunIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning), testGoAppRun("nas", SidecarGoAppStateWaiting)}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarGoAppStateRunning, snapshot.StateId)
		connect.AssertEqual(t, true, snapshot.Runs.Get(1).CanStop)
		connect.AssertEqual(t, 0, snapshot.OtherNames.Len())
		source.change(func(source *testGoAppsSource) {
			source.heldPlaces = &sidecarGoAppPlaces{digest: "l1", places: []*sidecarGoAppPlace{
				{deviceId: "nas", deviceName: "nas", placeId: SidecarGoAppPlaceDevice, online: true},
			}}
			source.actDelay, source.actErr = 40*time.Second, &sidecarGoAppRefusal{id: SidecarGoAppErrorNameTaken}
		})
		app.vc.OpenPlaces(true)
		app.settle()
		app.vc.PickPlace("nas")
		app.vc.RunOn("nas", "l1")
		app.vc.RunOn("nas", "l1")
		app.vc.OpenPlaces(false)
		time.Sleep(time.Second)
		snapshot = app.read()
		connect.AssertEqual(t, "nas", snapshot.StartingDeviceId)
		connect.AssertEqual(t, "", snapshot.MakingId)
		connect.AssertEqual(t, true, snapshot.CanBuild)
		connect.AssertEqual(t, false, snapshot.CanRunOn)
		connect.AssertEqual(t, true, snapshot.Places == nil)
		snapshot = app.settle()
		connect.AssertEqual(t, "run on nas l1", source.asked())
		connect.AssertEqual(t, "", snapshot.StartingDeviceId)
		connect.AssertEqual(t, SidecarGoAppDoRunOn, snapshot.FailedId)
		connect.AssertEqual(t, SidecarGoAppErrorNameTaken, snapshot.ErrorId)
	})
}

func TestGoAppShowsTheLogOfTheDeviceItRanOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("nas", SidecarGoAppStateRunning)}
		})
		defer app.vc.Close()
		connect.AssertEqual(t, "nas", app.settle().LogDeviceId)
		source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateStopped), testGoAppRun("nas", SidecarGoAppStateRunning)}
		})
		source.tell(testGoAppKey(1), false)
		connect.AssertEqual(t, "", app.settle().LogDeviceId)
	})
}

// A page in a browser says who can publish instead, and offers nothing it can't: a question to publish doesn't lead to
// another device there. The file itself starts on one from every app (DESIGN-UI T77).
func TestGoAppInAPageCantPublishAndSaysWhoCan(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, _ := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
			app.questions = []*sidecarGoAppQuestion{testGoAppPublishQuestion()}
			page.inPage, page.publishRefused, page.publisherNames = true, true, []string{"nas", "dana-laptop"}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.PublishRefused)
		connect.AssertEqual(t, 2, snapshot.PublisherNames.Len())
		connect.AssertEqual(t, false, snapshot.Questions.Get(0).CanRunOn)
		connect.AssertEqual(t, true, snapshot.CanRunOn)
	})
}

func TestGoAppAnActionThatFailedSaysWhy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		failures := []struct {
			err  error
			id   string
			text string
		}{
			{&sidecarGoAppRefusal{id: SidecarGoAppErrorNewerApp, text: "it needs a newer app"}, SidecarGoAppErrorNewerApp, "it needs a newer app"},
			{&sidecarReadError{offline: true}, SidecarStaleOffline, ""},
			// not the core's own words, so not shown
			{errors.New("internal"), SidecarGoAppErrorFailed, ""},
		}
		for _, failure := range failures {
			source.change(func(source *testGoAppsSource) { source.actErr = failure.err })
			app.vc.Build()
			snapshot := app.settle()
			connect.AssertEqual(t, SidecarGoAppDoBuild, snapshot.FailedId)
			connect.AssertEqual(t, failure.id, snapshot.ErrorId)
			connect.AssertEqual(t, failure.text, snapshot.ErrorText)
			connect.AssertEqual(t, "", snapshot.MakingId)
		}
		app.vc.DismissError()
		connect.AssertEqual(t, "", app.settle().FailedId)
	})
}

// What a Go app or its source says is one line where a line is shown, and nothing
// in it turns the text around.
func TestGoAppTextFromOutsideIsShownAsText(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, _ := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			app.name = "notes\n\u202eexe"
			question := testGoAppUseQuestion("q1")
			question.thing = "one\r\n\u2028two\tthree"
			app.questions = []*sidecarGoAppQuestion{question}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, "notes exe", snapshot.Name)
		connect.AssertEqual(t, "one  two three", snapshot.Questions.Get(0).Thing)
	})
}

func TestGoAppNothingOfItStaysOnceTheMemberLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, nil)
		defer app.vc.Close()
		source.change(func(source *testGoAppsSource) { source.left = true })
		app.vc.Build()
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, "", snapshot.Name)
		connect.AssertEqual(t, true, snapshot.File == nil)
		connect.AssertEqual(t, "", source.asked())
	})
}

// The core has no Go apps yet, and the pages say so.
func TestGoAppsAreNotBuiltYet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		member := newTestGoAppsSource()
		vc := newSidecarGoAppViewController(ownerCtx, sidecarGoAppsNoSource{sidecarViewMember: member}, "ur://files.example/apps/notes", defaultSidecarViewSettings(), defaultSidecarGoAppSettings())
		defer vc.Close()
		vc.Start()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, SidecarViewNotBuilt, snapshot.Read.ErrorId)
		vc.Build()
		vc.Run()
		sidecarViewSettle()
		connect.AssertEqual(t, "", vc.GetSnapshot().MakingId)
	})
}
