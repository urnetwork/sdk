//go:build !ios_extension && !js

// The app's local inference engine handed to the core (DESIGN-COMPUTE §6.5, §15.3; INFER-M11-06, CONTRACTS C-39): the
// adapter sidecar_compute_host.go waits for, which turns the app's gomobile twin of the host into the core's
// SidecarLocalInferenceHost (the root's infer_host.go), JSON text in and out, and makes it the local core's engine, so
// the Bot tab's local models run on the LiteRT-LM the app embeds (DESIGN-UI.md's T screens read them through Models()).
// The twin and the root's interface take the same calls; only the listener's type differs, which its own twin bridges.
//
// The core keeps the model files the app's engine loads under the app's StateDir and pulls them itself (Models().Pull,
// the root's InferPull); the app's host is given only a whole file's path. Where the core cannot take the host, as a
// Sidecar whose state is not on a disk, it keeps none, and its catalog says no local engine runs here. Nothing here runs
// on the remote backend, whose daemon runs its own engine, nor in the VPN extension (owner decision 197).

package sdk

import (
	"github.com/urnetwork/sidecar"
)

func init() {
	sidecarLocalInferenceHostAdapter = adaptSidecarLocalInferenceHost
}

// The engine the app carries for the person's local models (§6.5): LiteRT-LM's C library in the app's bundle, driven by
// the core in the app's own process, so the app writes no engine code. libraryPath is the library's path, on Android its
// bare file name, which the app's loader finds in the package; memoryByteCount is the device's whole memory as the
// platform reports it, which decides the models the device is offered. The library is opened at the first model's load,
// not here; a path at which there is none is refused at once. For the iPhone, the Android app and the macOS apps; refused
// on every other platform, whose app runs its engine in a program of its own. Give it to
// SidecarAppHost.SetLocalInferenceHost.
func NewSidecarLocalEngine(libraryPath string, memoryByteCount int64) (SidecarLocalInferenceHost, error) {
	return NewSidecarLocalEngineOnGpu(&SidecarLocalEngineArgs{LibraryPath: libraryPath, MemoryByteCount: memoryByteCount})
}

// What NewSidecarLocalEngineOnGpu takes.
type SidecarLocalEngineArgs struct {
	// See NewSidecarLocalEngine.
	LibraryPath     string
	MemoryByteCount int64
	// The library's SHA-256 as the app's build pinned it, for a library that is named without its folder; "" elsewhere, where
	// it is read for that.
	LibrarySha256 string
	// The path of Dawn's library, for an engine that computes through WebGPU; "" for one that needs none.
	DawnPath string
	// The graphics chip, as the platform names it, "" for a device without one that the engine computes on, and its driver, or
	// the system's version where the driver comes with the system.
	Gpu       string
	GpuDriver string
}

// NewSidecarLocalEngine for a device whose graphics chip may run the models. The chip has to answer a few fixed questions
// right before it runs a model, and is asked again once its driver or the library is another; the processor runs what it
// doesn't. An app that names no chip has the processor run every model.
func NewSidecarLocalEngineOnGpu(args *SidecarLocalEngineArgs) (SidecarLocalInferenceHost, error) {
	if args == nil {
		args = &SidecarLocalEngineArgs{}
	}
	host, err := sidecar.NewInferBundledHost(&sidecar.InferBundledHostArgs{
		LibraryPath: args.LibraryPath, LibrarySha256: args.LibrarySha256, DawnPath: args.DawnPath,
		MemoryByteCount: args.MemoryByteCount, Gpu: args.Gpu, GpuDriver: args.GpuDriver,
	})
	if err != nil {
		return nil, err
	}
	return &sidecarLocalEngine{SidecarLocalInferenceHost: host}, nil
}

// The core's engine as the app's twin: only the listener's type differs.
type sidecarLocalEngine struct {
	sidecar.SidecarLocalInferenceHost
}

// See SidecarLocalInferenceHost.
func (self *sidecarLocalEngine) Generate(handle int64, requestJson string, listener SidecarLocalInferenceListener) error {
	return self.SidecarLocalInferenceHost.Generate(handle, requestJson, listener)
}

// Hands host to the local core as its local engine; nil takes the core's away. Called outside every lock, as
// setSidecarComputeHost calls every adapter.
func adaptSidecarLocalInferenceHost(local *sidecar.Sidecar, host SidecarLocalInferenceHost) {
	var core sidecar.SidecarLocalInferenceHost
	if host != nil {
		core = &sidecarLocalInferenceHostTwin{host: host}
	}
	// a core that cannot take it keeps none, which its catalog says; the app's setter answers nothing
	local.SetLocalInferenceHost(core)
}

// The app's twin as the core's host: each call passed through, the listener bridged.
type sidecarLocalInferenceHostTwin struct {
	host SidecarLocalInferenceHost
}

// See sidecar.SidecarLocalInferenceHost.
func (self *sidecarLocalInferenceHostTwin) Capabilities() string {
	return self.host.Capabilities()
}

// See sidecar.SidecarLocalInferenceHost.
func (self *sidecarLocalInferenceHostTwin) Load(modelPath string, settingsJson string) (int64, error) {
	return self.host.Load(modelPath, settingsJson)
}

// See sidecar.SidecarLocalInferenceHost: the app's engine calls the twin listener, which calls the core's.
func (self *sidecarLocalInferenceHostTwin) Generate(handle int64, requestJson string, listener sidecar.SidecarLocalInferenceListener) error {
	return self.host.Generate(handle, requestJson, &sidecarLocalInferenceListenerTwin{listener: listener})
}

// See sidecar.SidecarLocalInferenceHost.
func (self *sidecarLocalInferenceHostTwin) Cancel(handle int64) {
	self.host.Cancel(handle)
}

// See sidecar.SidecarLocalInferenceHost.
func (self *sidecarLocalInferenceHostTwin) Unload(handle int64) {
	self.host.Unload(handle)
}

// The core's listener as the app's twin: what the app's engine calls with each event.
type sidecarLocalInferenceListenerTwin struct {
	listener sidecar.SidecarLocalInferenceListener
}

// See SidecarLocalInferenceListener.
func (self *sidecarLocalInferenceListenerTwin) OnEvent(eventJson string) {
	self.listener.OnEvent(eventJson)
}
