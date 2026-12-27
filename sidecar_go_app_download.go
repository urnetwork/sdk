//go:build !ios_extension && !sidecar_http && !js

// The Go compiler as a download, on Android where the app came without it: from F-Droid and from our own page (sidecar
// go_toolchain_pack.go, DESIGN-COMPUTE.md §58.3). The first build that needs it asks the person, with the size and with who
// made it (SidecarGoAppBuild.AsksTools, ToolsOutsideStore), and the build that waited goes on once it is here.
//
// The app's Go process reads the pack as it reads Google Play's assets: a zip whose entries are the same <name>.z files.
package sdk

import (
	"context"
	"runtime"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/goapp"
)

// The core's download of the compiler: *sidecar.GoToolchain, or a test's.
type goAppToolchainDownload interface {
	GoVersion() string
	PackPath() string
	LeftByteCount() int64
	KeptByteCount() int64
	Fetch(ctx context.Context, progress func(doneByteCount int64, byteCount int64)) error
	Remove(ctx context.Context) error
}

// SetGoAppEngineHost for an app that came without the Go compiler and whose store lets a person download it: Android's
// from F-Droid and from our own page. Google Play and Apple allow no such download, so their apps carry the compiler and
// call SetGoAppEngineHost. host.HasGoToolchain is asked first: one that has it downloads nothing.
func (self *Sidecar) SetGoAppEngineHostWithDownload(host GoAppEngineHost) {
	self.setGoAppEngineHost(host, runtime.GOOS != "ios")
}

// The zip that the app's engine reads the toolchain's files from, each as <name>.z, where it was downloaded; "" while it
// isn't here whole. Asked for each engine that is opened with toolchain set.
func (self *Sidecar) GoToolchainPackPath() string {
	core, _ := self.backends()
	if core == nil {
		return ""
	}
	toolchain, err := core.GoToolchain()
	if err != nil {
		return ""
	}
	return toolchain.PackPath()
}

// SetGoAppEngineHost for an app that may download the Go compiler (Sidecar.SetGoAppEngineHostWithDownload). The app calls one
// of the two, once, as it starts.
func (self *SidecarAppHost) SetGoAppEngineHostWithDownload(engineHost GoAppEngineHost) {
	self.serve(func(services *sidecarAppServices) { services.goAppEngines, services.goAppsDownload = engineHost, true })
}

// Sidecar.GoToolchainPackPath of the Sidecar that the host has open, "" for none. For any thread, also while an engine opens:
// no lock it takes is held then.
func (self *SidecarAppHost) GoToolchainPackPath() string {
	owner := func() *Sidecar {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		// what a Go app keeps running here needs no screen, so the session may not be shown
		if session := self.session; session != nil && session.role != nil {
			return session.role.sidecar()
		}
		return nil
	}()
	if owner == nil {
		return ""
	}
	return owner.GoToolchainPackPath()
}

// A phone's builder that brings the compiler before the first build.
type goAppDownloadBuilder struct {
	*goAppPhoneBuilder
	download goAppToolchainDownload
	// told when what GoAppToolchain answers has changed
	changed func()
}

var _ sidecar.GoAppBuilderPreparer = (*goAppDownloadBuilder)(nil)
var _ sidecar.GoAppBuilderOutsideStore = (*goAppDownloadBuilder)(nil)

// The builder of an app without the compiler: one that downloads it where that is allowed.
func newGoAppDownloadBuilder(builder sidecar.GoAppBuilder, tools *goAppTools, download goAppToolchainDownload, changed func()) sidecar.GoAppBuilder {
	phone, ok := builder.(*goAppPhoneBuilder)
	if !ok || download == nil || download.GoVersion() != goapp.ToolchainGoVersion {
		return builder
	}
	tools.hasToolchain = true
	return &goAppDownloadBuilder{goAppPhoneBuilder: phone, download: download, changed: changed}
}

func openGoAppToolchainDownload(core *sidecar.Sidecar) goAppToolchainDownload {
	toolchain, err := core.GoToolchain()
	if err != nil {
		// a core with no place of its own on the disk
		return nil
	}
	return toolchain
}

// See sidecar.GoAppBuilder.
func (self *goAppDownloadBuilder) GoAppToolchain() (goVersion string, toolsByteCount int64) {
	return self.download.GoVersion(), self.download.LeftByteCount()
}

// See sidecar.GoAppBuilderOutsideStore.
func (self *goAppDownloadBuilder) GoAppToolsOutsideStore() bool {
	return true
}

// See sidecar.GoAppBuilder. The caller has the person's yes to what GoAppToolchain said (sidecar.GoApps.Build has none from
// an agent).
func (self *goAppDownloadBuilder) BuildGoApp(ctx context.Context, run *sidecar.GoAppBuildRun) (*sidecar.GoAppBuilt, error) {
	if 0 < self.download.LeftByteCount() {
		err := self.download.Fetch(ctx, func(doneByteCount int64, byteCount int64) {
			if run.Progress != nil {
				run.Progress(&sidecar.GoAppBuildProgress{Phase: sidecar.GoAppPhaseTools, DoneCount: doneByteCount, TotalCount: byteCount})
			}
		})
		self.changed()
		if err != nil {
			return nil, err
		}
	}
	return self.goAppPhoneBuilder.BuildGoApp(ctx, run)
}

// See sidecar.GoAppBuilderPreparer. What was downloaded needs nothing more.
func (self *goAppDownloadBuilder) PrepareGoApps(ctx context.Context, progress func(progress *sidecar.GoAppBuildProgress)) error {
	return nil
}

// See sidecar.GoAppBuilderPreparer.
func (self *goAppDownloadBuilder) GoAppsKeptByteCount() int64 {
	return self.download.KeptByteCount()
}

// See sidecar.GoAppBuilderPreparer.
func (self *goAppDownloadBuilder) RemoveGoAppsKept() error {
	defer self.changed()
	self.tools.closeIdle()
	return self.download.Remove(context.Background())
}
