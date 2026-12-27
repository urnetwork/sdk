//go:build !ios_extension && !js

// The app's safety classifier handed to the core (DESIGN-COMPUTE §27.5, §15.3; SAFE-M13-04, CONTRACTS C-39): the
// adapter sidecar_compute_host.go waits for, which turns the app's gomobile twin of the host into the core's
// SidecarSafetyClassifierHost (the root's infer_host.go), JSON text in and out, and makes it the local core's
// classifier runtime (the root's safety_host.go). The core keeps the tokenizer and the views, and fetches the model
// and vocabulary the release pins into the app's StateDir, so the app's reduced ONNX Runtime is given a model file's
// path and windows of token ids and answers two logits a window. With no host, or on the remote backend, whose daemon
// runs its own classifier, every taint-driven approval asks the person (§27.5's falling back). Nothing here runs in the
// VPN extension (owner decision 197).
//
// The apps' Approvals settings and the digest (DESIGN-UI.md's) read the classifier through AutoApprovals()
// (SAFE-M13-10, SAFE-M13-11), never through this seam, which only carries the runtime.

package sdk

import (
	"github.com/urnetwork/sidecar"
)

func init() {
	sidecarSafetyClassifierHostAdapter = adaptSidecarSafetyClassifierHost
}

// The check that Automatic approvals run on in this app (§27.5): ONNX Runtime's C library in the app's bundle, driven by
// the core in the app's own process, so the app writes no code for it but this call. libraryPath is the library's path,
// or on Android its bare file name, which the app's loader finds in the package. An app that links the library into
// itself, as the iPhone's does, gives "" and OrtGetApiBase's address. The library is opened when the first request needs
// it, not here. For the iPhone and iPad, the Android app and the macOS apps; refused on every other platform, whose
// daemon runs its own. Give it to SidecarAppHost.SetSafetyClassifierHost.
func NewSidecarSafetyChecker(libraryPath string, ortGetApiBaseAddress int64) (SidecarSafetyClassifierHost, error) {
	host, err := sidecar.NewSafetyBundledHost(&sidecar.SafetyBundledHostArgs{LibraryPath: libraryPath, ApiBaseAddress: uintptr(ortGetApiBaseAddress)})
	if err != nil {
		return nil, err
	}
	return host, nil
}

// Hands host to the local core as its classifier runtime; nil takes the core's away. Called outside every lock, as
// setSidecarComputeHost calls every adapter.
func adaptSidecarSafetyClassifierHost(local *sidecar.Sidecar, host SidecarSafetyClassifierHost) {
	var core sidecar.SidecarSafetyClassifierHost
	if host != nil {
		core = &sidecarSafetyClassifierHostTwin{host: host}
	}
	// a core that cannot keep the classifier's files still takes the runtime, and each decision asks until it can;
	// the app's setter answers nothing
	local.SetSafetyClassifierHost(core)
}

// The app's twin as the core's host: each call passed through.
type sidecarSafetyClassifierHostTwin struct {
	host SidecarSafetyClassifierHost
}

// See sidecar.SidecarSafetyClassifierHost.
func (self *sidecarSafetyClassifierHostTwin) Load(modelPath string) (int64, error) {
	return self.host.Load(modelPath)
}

// See sidecar.SidecarSafetyClassifierHost.
func (self *sidecarSafetyClassifierHostTwin) Classify(handle int64, idsJson string) (string, error) {
	return self.host.Classify(handle, idsJson)
}

// See sidecar.SidecarSafetyClassifierHost.
func (self *sidecarSafetyClassifierHostTwin) Unload(handle int64) {
	self.host.Unload(handle)
}
