//go:build !ios_extension && !js

package sdk

// The app's classifier twin reaching the core (sidecar_compute_host_safety.go; SAFE-M13-04, CONTRACTS C-39): a test
// app's twin set through the sdk becomes the local core's classifier runtime, its loads, windows and unloads reaching the
// twin as the core's own JSON and its logits coming back; nil takes it away again.

import (
	"context"
	"slices"
	"sync"
	"testing"
)

// A test app's reduced ONNX Runtime: each window answers [0.5, -1.5], and every call is recorded.
type testAppSafetyHost struct {
	stateLock sync.Mutex
	loads     []string
	idsJsons  []string
	unloads   []int64
}

func (self *testAppSafetyHost) Load(modelPath string) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.loads = append(self.loads, modelPath)
	return 7, nil
}

func (self *testAppSafetyHost) Classify(handle int64, idsJson string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.idsJsons = append(self.idsJsons, idsJson)
	return "[[0.5,-1.5]]", nil
}

func (self *testAppSafetyHost) Unload(handle int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.unloads = append(self.unloads, handle)
}

// The recorded calls.
func (self *testAppSafetyHost) seen() ([]string, []string, []int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.loads), slices.Clone(self.idsJsons), slices.Clone(self.unloads)
}

// Set through the sdk, the twin is the local core's classifier runtime; nil takes it away.
func TestSafetyClassifierTwinReachesTheCore(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	host := &testAppSafetyHost{}
	local.SetSafetyClassifierHost(host)
	component, err := local.Core().Safety()
	if err != nil {
		t.Fatal(err)
	}
	runtime := component.Runtime()
	if runtime == nil {
		t.Fatal("the core has no classifier runtime after the twin was set")
	}
	handle, err := runtime.Load(context.Background(), "/state/models/safety/model.onnx")
	if err != nil || handle != 7 {
		t.Fatalf("the load %d, %v", handle, err)
	}
	logits, err := runtime.Classify(context.Background(), handle, [][]int64{{1, 5, 2}})
	if err != nil || len(logits) != 1 || logits[0].Benign != 0.5 || logits[0].Malicious != -1.5 {
		t.Fatalf("the logits %v, %v", logits, err)
	}
	runtime.Unload(handle)
	loads, idsJsons, unloads := host.seen()
	if !slices.Equal(loads, []string{"/state/models/safety/model.onnx"}) || !slices.Equal(idsJsons, []string{"[[1,5,2]]"}) ||
		!slices.Equal(unloads, []int64{7}) {
		t.Errorf("the twin saw loads %v, windows %q, unloads %v", loads, idsJsons, unloads)
	}

	local.SetSafetyClassifierHost(nil)
	if component.Runtime() != nil {
		t.Error("the core kept a runtime after the twin was taken away")
	}
}
