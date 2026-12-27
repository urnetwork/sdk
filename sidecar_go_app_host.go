//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// What an app with web engines gives the core for Go apps (sidecar DESIGN-COMPUTE.md section 58, CO-193 and CO-194): an engine
// of its own for each Go app that runs, and one that has the compiler, which stays open for a while after a build since the
// next one usually comes soon. The builder over that engine is the platform's: sidecar_go_app_build.go on a phone, which
// links the core's driver, and sidecar_go_app_build_page.go on ur.io, whose driver runs in an engine too.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// How long the engine that built stays open: the compiler and the library take a good part of a phone's memory.
const goAppToolsIdleTimeout = time.Minute

// The app's web engines for Go apps, nil for none. Called once for a core, as its app starts: from then on the core runs
// here what the person keeps running on this device.
func (self *Sidecar) SetGoAppEngineHost(host GoAppEngineHost) {
	self.setGoAppEngineHost(host, false)
}

// downloads says that an app without the compiler may download it (sidecar_go_app_download.go).
func (self *Sidecar) setGoAppEngineHost(host GoAppEngineHost, downloads bool) {
	core, _ := self.backends()
	if core == nil {
		return
	}
	goApps, err := core.GoApps()
	if err != nil {
		// a closed Sidecar's, which runs nothing any more
		return
	}
	if host == nil {
		goApps.SetHost(&sidecar.GoAppsHost{EndsWithApp: true, InPage: goAppsInPage})
		return
	}
	tools := newGoAppTools(host, goAppToolsIdleTimeout)
	context.AfterFunc(self.ctx, connect.AddMemoryShedder(tools.kept.clear))
	builder := newGoAppWebBuilder(tools, core.OpenGoModuleSession, goApps.BuilderChanged)
	if downloads && !tools.hasToolchain {
		builder = newGoAppDownloadBuilder(builder, tools, openGoAppToolchainDownload(core), goApps.BuilderChanged)
	}
	goApps.SetHost(&sidecar.GoAppsHost{
		Engine:      &goAppWebRunner{host: host},
		Builder:     builder,
		EndsWithApp: true,
		InPage:      goAppsInPage,
		// CanMoveData stays false: no app can move a network's whole storage to another device yet
	})
}

// Runs Go apps, each in an engine of its own. The pipe between the file and its app is this engine's messages: a web view's
// on a phone, a MessagePort's on ur.io.
type goAppWebRunner struct {
	host GoAppEngineHost
}

// See sidecar.GoAppEngine.
func (self *goAppWebRunner) RunGoApp(ctx context.Context, run *sidecar.GoAppEngineRun) (*sidecar.GoAppEnd, error) {
	engine := openGoAppWebEngine(self.host, false)
	defer engine.close()
	end, err := engine.runApp(ctx, &goAppRun{
		file: run.File, args: run.Args, pipeAreas: run.Areas, pipe: run.Pipe,
		maxMemoryByteCount: run.MaxMemoryByteCount, maxFileByteCount: run.MaxFileByteCount,
		started: run.Started,
		output: func(stream int, content []byte, droppedByteCount int64) {
			if run.Output != nil {
				run.Output(stream == 2, content, droppedByteCount)
			}
		},
	})
	switch {
	case ctx.Err() != nil:
		return &sidecar.GoAppEnd{Reason: sidecar.GoAppEndStopped}, nil
	case err != nil:
		return nil, err
	}
	// the page's words for an end are the core's
	return &sidecar.GoAppEnd{Reason: end.reason, ExitCode: end.exitCode, Code: end.code, Message: end.message}, nil
}

// The engine with the compiler: opened when a build needs it, shared by the builds that are out, and closed a while after
// the last. What builds keep between them outlives it.
type goAppTools struct {
	host        GoAppEngineHost
	idleTimeout time.Duration
	kept        *goAppKeptFiles
	// false in an app that came without the compiler
	hasToolchain bool

	// what the last engine said of the toolchain. A lock of its own, held for no call: the core asks with one of its own held
	knownLock sync.Mutex
	// still to be downloaded, below zero while nobody knows
	missingByteCount int64
	// see sidecar.GoAppBuilderLimit
	cannotBuildCode string

	stateLock sync.Mutex
	engine    *goAppWebEngine
	holdCount int
	idleTimer *time.Timer
}

func newGoAppTools(host GoAppEngineHost, idleTimeout time.Duration) *goAppTools {
	return &goAppTools{
		host: host, idleTimeout: idleTimeout, hasToolchain: host.HasGoToolchain(), missingByteCount: -1,
		kept: &goAppKeptFiles{maxByteCount: goAppKeptMaxByteCount, nameFiles: map[string][]byte{}},
	}
}

// The engine, for as long as the caller doesn't release it. One that ended is replaced.
func (self *goAppTools) hold() (engine *goAppWebEngine, release func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.idleTimer != nil {
		self.idleTimer.Stop()
		self.idleTimer = nil
	}
	if self.engine != nil && self.engine.hasEnded() {
		// it may be the sdk that gave it up, and then the app's web view is still there
		self.engine.close()
		self.engine = nil
	}
	if self.engine == nil {
		self.engine = openGoAppWebEngine(self.host, true)
	}
	self.holdCount += 1
	held := self.engine
	return held, sync.OnceFunc(func() { self.release(held) })
}

func (self *goAppTools) release(held *goAppWebEngine) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.learn(held)
	self.holdCount -= 1
	if self.holdCount == 0 {
		self.idleTimer = time.AfterFunc(self.idleTimeout, self.closeIdle)
	}
}

func (self *goAppTools) learn(held *goAppWebEngine) {
	self.knownLock.Lock()
	defer self.knownLock.Unlock()
	switch byteCount := held.toolsByteCount(); {
	case held.isUnsupported():
		self.cannotBuildCode = sidecar.GoAppCannotBuildEngine
	case byteCount == goAppToolsNone:
		self.cannotBuildCode = sidecar.GoAppCannotBuildTools
	case 0 <= byteCount && !held.hasEnded():
		self.missingByteCount, self.cannotBuildCode = byteCount, ""
	}
}

func (self *goAppTools) closeIdle() {
	idle := func() *goAppWebEngine {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if 0 < self.holdCount {
			return nil
		}
		engine := self.engine
		self.engine = nil
		return engine
	}()
	if idle != nil {
		idle.close()
	}
}

// What is still to be downloaded before the first build, as the last engine said it; below zero before one did.
func (self *goAppTools) toolsByteCount() int64 {
	self.knownLock.Lock()
	defer self.knownLock.Unlock()
	return self.missingByteCount
}

// See sidecar.GoAppBuilderLimit.
func (self *goAppTools) cannotBuild() string {
	if !self.hasToolchain {
		return sidecar.GoAppCannotBuildTools
	}
	self.knownLock.Lock()
	defer self.knownLock.Unlock()
	return self.cannotBuildCode
}

// The toolchain's list of itself.
func (self *goAppTools) readManifest(ctx context.Context) ([]byte, error) {
	var manifest []byte
	err := self.use(func(engine *goAppWebEngine) (err error) {
		manifest, err = engine.readToolchainFile(ctx, "manifest.json")
		return err
	})
	return manifest, err
}

func (self *goAppTools) runTool(ctx context.Context, tool *goAppTool) (*goAppToolResult, error) {
	var result *goAppToolResult
	err := self.use(func(engine *goAppWebEngine) (err error) {
		result, err = engine.runTool(ctx, tool)
		return err
	})
	return result, err
}

// Runs run with the engine. Another build's stop closes it under those that wait for their turn, and they get the next one.
func (self *goAppTools) use(run func(engine *goAppWebEngine) error) error {
	for {
		err := func() error {
			engine, release := self.hold()
			defer release()
			return run(engine)
		}()
		if !errors.Is(err, errGoAppEngineStopped) {
			return err
		}
	}
}

// What builds keep for the next one while the app is open: downloaded modules and compiled packages, by name. Over
// maxByteCount, or a quarter of the Go memory that the app allows itself, the longest unused goes, and all of it where the
// system is short of memory. The driver checks a module against go.sum again, and a compiled package's name
// covers all that it was made from. Safe for concurrent use.
type goAppKeptFiles struct {
	maxByteCount int64

	stateLock sync.Mutex
	byteCount int64
	nameFiles map[string][]byte
	// the last used is last
	names []string
}

func (self *goAppKeptFiles) get(name string) ([]byte, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	content, ok := self.nameFiles[name]
	if ok {
		self.names = append(slices.DeleteFunc(self.names, func(other string) bool { return other == name }), name)
	}
	return content, ok
}

func (self *goAppKeptFiles) put(name string, content []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeWithLock(name)
	// read each time: the app may set its limit later than this was made
	maxByteCount := min(self.maxByteCount, debug.SetMemoryLimit(-1)/4)
	if maxByteCount < int64(len(content)) {
		return
	}
	for 0 < len(self.names) && maxByteCount < self.byteCount+int64(len(content)) {
		self.removeWithLock(self.names[0])
	}
	self.nameFiles[name] = content
	self.names = append(self.names, name)
	self.byteCount += int64(len(content))
}

func (self *goAppKeptFiles) clear() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.nameFiles)
	self.names, self.byteCount = nil, 0
}

func (self *goAppKeptFiles) removeWithLock(name string) {
	content, ok := self.nameFiles[name]
	if !ok {
		return
	}
	delete(self.nameFiles, name)
	self.names = slices.DeleteFunc(self.names, func(other string) bool { return other == name })
	self.byteCount -= int64(len(content))
}

// See goapp.CompileCache.
func (self *goAppKeptFiles) GetCompiled(key string) ([]byte, bool) {
	return self.get("compiled/" + key)
}

// See goapp.CompileCache.
func (self *goAppKeptFiles) PutCompiled(key string, archive []byte) {
	self.put("compiled/"+key, archive)
}

// See goapp.ModuleStore.
func (self *goAppKeptFiles) ReadModuleFile(_ context.Context, name string) ([]byte, error) {
	content, ok := self.get("modules/" + name)
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return content, nil
}

// See goapp.ModuleStore.
func (self *goAppKeptFiles) WriteModuleFile(_ context.Context, name string, content []byte) error {
	self.put("modules/"+name, content)
	return nil
}

// The paths of a tool's files are the engine's from the top, and the driver's from the folder it works in.
func goAppEnginePath(path string) string {
	return "/" + path
}

func goAppDriverPath(path string) string {
	return strings.TrimPrefix(path, "/")
}

// The toolchain's programs, as cmd/gotoolchain names their files: the compiler and the linker in one, which is called by
// the name go-tool, and the driver for ur.io.
const (
	goAppToolModule   = "go-tool.wasm"
	goAppToolName     = "go-tool"
	goAppDriverModule = "go-build.wasm"
)
