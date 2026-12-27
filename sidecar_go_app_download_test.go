//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/goapp"
)

type testingGoAppDownload struct {
	leftByteCount int64
	fetchErr      error
	fetchCount    int
	removeCount   int
}

func (self *testingGoAppDownload) GoVersion() string    { return goapp.ToolchainGoVersion }
func (self *testingGoAppDownload) PackPath() string     { return "" }
func (self *testingGoAppDownload) LeftByteCount() int64 { return self.leftByteCount }
func (self *testingGoAppDownload) KeptByteCount() int64 { return 100 - self.leftByteCount }

func (self *testingGoAppDownload) Fetch(ctx context.Context, progress func(doneByteCount int64, byteCount int64)) error {
	self.fetchCount += 1
	if self.fetchErr != nil {
		return self.fetchErr
	}
	progress(100, 100)
	self.leftByteCount = 0
	return nil
}

func (self *testingGoAppDownload) Remove(ctx context.Context) error {
	self.removeCount += 1
	self.leftByteCount = 100
	return nil
}

// Android's app from F-Droid came without the compiler: it says how much the first build brings and that its store hasn't
// checked it, brings it in that build and in no later one, and builds with it. The person can remove it.
func TestGoAppPhoneBuilderDownloadsTheToolchain(t *testing.T) {
	host := &testingGoAppHost{withoutToolchain: true, page: testingGoAppToolPage(t, map[string]int{})}
	tools, download, changedCount := newGoAppTools(host, time.Hour), &testingGoAppDownload{leftByteCount: 100}, 0
	builder := newGoAppDownloadBuilder(newGoAppWebBuilder(tools, testingNoModuleSession, func() {}), tools, download, func() { changedCount += 1 })
	if goVersion, byteCount := builder.GoAppToolchain(); goVersion != goapp.ToolchainGoVersion || byteCount != 100 {
		t.Errorf("the toolchain is %s with %d bytes to come", goVersion, byteCount)
	}
	if code := builder.(sidecar.GoAppBuilderLimit).GoAppCannotBuild(); code != "" {
		t.Errorf("it can't build: %q", code)
	}
	if !builder.(sidecar.GoAppBuilderOutsideStore).GoAppToolsOutsideStore() {
		t.Error("nothing says that the store hasn't checked it")
	}
	source := fstest.MapFS{
		"go.mod":  {Data: []byte("module app\n\ngo 1.27\n")},
		"main.go": {Data: []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println() }\n")},
	}
	download.fetchErr = errors.New("no connection")
	if _, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: source}); !errors.Is(err, download.fetchErr) || host.engine != nil {
		t.Fatalf("without the compiler the build gave %v, an engine %v", err, host.engine != nil)
	}
	download.fetchErr = nil
	phases := []string{}
	for range 2 {
		built, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: source, Progress: func(progress *sidecar.GoAppBuildProgress) {
			if progress.Phase == sidecar.GoAppPhaseTools {
				phases = append(phases, progress.Phase)
			}
		}})
		if err != nil || string(built.File) != testingGoAppFileBytes {
			t.Fatalf("built %+v, %v", built, err)
		}
	}
	if download.fetchCount != 2 || len(phases) != 1 || changedCount != 2 {
		t.Errorf("%d downloads, %d told, %d changes", download.fetchCount, len(phases), changedCount)
	}
	preparer := builder.(sidecar.GoAppBuilderPreparer)
	if preparer.GoAppsKeptByteCount() != 100 {
		t.Errorf("it takes %d bytes", preparer.GoAppsKeptByteCount())
	}
	if err := preparer.RemoveGoAppsKept(); err != nil || download.removeCount != 1 || changedCount != 3 {
		t.Errorf("the removal: %v, %d, %d changes", err, download.removeCount, changedCount)
	}
}
