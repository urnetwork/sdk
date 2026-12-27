// Excluded from the iOS network extension with the controller and
// identicon.go, which it tests.

//go:build !ios_extension

package sdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// The identity key screens rendered each identicon on the app's ui thread: the
// Android view model rendered the png in Go and decoded it at every update, on
// the main thread, and a phone missed its input deadline there (Play Android
// vitals anr-9c984be8, `Sdk.renderIdenticonPng` under
// `PostQuantumIdentityViewModel.update`; factury crash/android A22). Apple,
// Windows and Linux rendered on their ui threads too. The controller renders
// now, on its own goroutine, and the apps draw what it rendered.

// A renderer that records each render and holds it until released.
type testing_identiconRenderer struct {
	stateLock sync.Mutex
	keyCounts map[identiconKey]int
	started   chan identiconKey
	release   chan struct{}
	failSizes map[int]bool
}

func newTestingIdenticonRenderer() *testing_identiconRenderer {
	return &testing_identiconRenderer{
		keyCounts: map[identiconKey]int{},
		started:   make(chan identiconKey, 64),
		release:   make(chan struct{}),
		failSizes: map[int]bool{},
	}
}

func (self *testing_identiconRenderer) render(input []byte, size int) ([]byte, error) {
	key := identiconKey{publicKey: string(input), size: size}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.keyCounts[key] += 1
	}()
	self.started <- key
	<-self.release
	if self.failSizes[size] {
		return nil, errors.New("test render failure")
	}
	return testing_identiconPng(input, size), nil
}

func (self *testing_identiconRenderer) count(publicKey []byte, size int) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.keyCounts[identiconKey{publicKey: string(publicKey), size: size}]
}

func testing_identiconPng(publicKey []byte, size int) []byte {
	return []byte(fmt.Sprintf("png %x %d", publicKey, size))
}

// Counts the controller's notifies.
type testing_postQuantumIdentityListener struct {
	changes chan struct{}
}

func (self *testing_postQuantumIdentityListener) ProviderIdentitiesChanged() {
	self.changes <- struct{}{}
}

// How long a test waits for what must happen. Only a broken controller waits
// it out.
const testing_identiconWait = 30 * time.Second

func testing_receive[T any](t *testing.T, c chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(testing_identiconWait):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestPostQuantumIdentityIdenticonRendersOffTheCallersThread(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	renderer := newTestingIdenticonRenderer()
	publicKey := testing_identityKey(0)
	vc := newPostQuantumIdentityViewControllerWithRenderer(ctx, &testing_postQuantumIdentityDevice{
		clientId:  NewId(),
		publicKey: publicKey,
	}, renderer.render)
	defer vc.Close()
	listener := &testing_postQuantumIdentityListener{changes: make(chan struct{}, 64)}
	vc.AddPostQuantumIdentityListener(listener)

	// the ui thread asks while the render is held: the ask returns at once,
	// with nothing yet. A render on the caller's thread holds the ask until
	// the release, which comes only after it returned.
	returned := make(chan []byte, 1)
	go func() {
		returned <- vc.GetIdenticonPng(publicKey, 160)
	}()
	if key := testing_receive(t, renderer.started, "the render to start"); key.size != 160 {
		t.Fatalf("rendered size %d, want 160", key.size)
	}
	if png := testing_receive(t, returned, "the ask to return while the render is held (it rendered on the caller's thread)"); png != nil {
		t.Fatalf("png before the render finished: %q", png)
	}
	// asks during the render queue nothing more for the same raster
	if png := vc.GetIdenticonPng(publicKey, 160); png != nil {
		t.Fatalf("png before the render finished: %q", png)
	}

	close(renderer.release)
	testing_receive(t, listener.changes, "the listeners to be told the raster is ready")
	if png := vc.GetIdenticonPng(publicKey, 160); !bytes.Equal(png, testing_identiconPng(publicKey, 160)) {
		t.Fatalf("png = %q, want the rendered raster", png)
	}
	for range 3 {
		vc.GetIdenticonPng(publicKey, 160)
	}
	if count := renderer.count(publicKey, 160); count != 1 {
		t.Fatalf("rendered %d times, want once per key and size", count)
	}
}

// Many asks at once render each raster once, and the listeners are told once
// the batch is done: a screen re-reads once, and finds every raster. A failed
// render stays nil and is not asked for again.
func TestPostQuantumIdentityIdenticonRendersEachRasterOnceAndTellsPerBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	renderer := newTestingIdenticonRenderer()
	renderer.failSizes[48] = true
	ownKey := testing_identityKey(0)
	providerKey := testing_identityKey(1)
	vc := newPostQuantumIdentityViewControllerWithRenderer(ctx, &testing_postQuantumIdentityDevice{
		clientId:  NewId(),
		publicKey: ownKey,
	}, renderer.render)
	defer vc.Close()
	listener := &testing_postQuantumIdentityListener{changes: make(chan struct{}, 64)}
	vc.AddPostQuantumIdentityListener(listener)

	// the first ask holds the renderer; the rest queue behind it
	vc.GetIdenticonPng(ownKey, 160)
	testing_receive(t, renderer.started, "the first render to start")
	asks := []struct {
		publicKey []byte
		size      int
	}{
		{publicKey: providerKey, size: 80},
		{publicKey: providerKey, size: 56},
		{publicKey: providerKey, size: 48},
		{publicKey: providerKey, size: 80},
		{publicKey: ownKey, size: 160},
	}
	for _, ask := range asks {
		if png := vc.GetIdenticonPng(ask.publicKey, ask.size); png != nil {
			t.Fatalf("png before the render: %q", png)
		}
	}
	// an empty key asks for nothing
	if png := vc.GetIdenticonPng(nil, 80); png != nil {
		t.Fatalf("png for no key: %q", png)
	}

	close(renderer.release)
	testing_receive(t, listener.changes, "the listeners to be told the batch is ready")
	for _, ask := range asks {
		png := vc.GetIdenticonPng(ask.publicKey, ask.size)
		if ask.size == 48 {
			if png != nil {
				t.Errorf("failed render answered %q", png)
			}
		} else if !bytes.Equal(png, testing_identiconPng(ask.publicKey, ask.size)) {
			t.Errorf("png %x %d = %q after the batch's notify", ask.publicKey, ask.size, png)
		}
		if count := renderer.count(ask.publicKey, ask.size); count != 1 {
			t.Errorf("raster %x %d rendered %d times, want once", ask.publicKey, ask.size, count)
		}
	}
	if count := renderer.count(nil, 80); count != 0 {
		t.Fatalf("rendered an empty key")
	}
}

// The rasters of a key the device no longer lists are dropped at the next
// change, so the cache follows the identities the screens show; the device's
// own and the listed providers' stay.
func TestPostQuantumIdentityIdenticonPrunesKeysTheDeviceNoLongerLists(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	renderer := newTestingIdenticonRenderer()
	close(renderer.release)
	ownKey := testing_identityKey(0)
	keptKey := testing_identityKey(1)
	droppedKey := testing_identityKey(2)
	providerIdentities := NewProviderIdentityList()
	providerIdentities.Add(&ProviderIdentity{ClientId: NewId(), PublicKey: keptKey})
	providerIdentities.Add(&ProviderIdentity{ClientId: NewId(), PublicKey: droppedKey})
	device := &testing_postQuantumIdentityDevice{
		clientId:           NewId(),
		publicKey:          ownKey,
		providerIdentities: providerIdentities,
	}
	vc := newPostQuantumIdentityViewControllerWithRenderer(ctx, device, renderer.render)
	defer vc.Close()
	listener := &testing_postQuantumIdentityListener{changes: make(chan struct{}, 64)}
	vc.AddPostQuantumIdentityListener(listener)

	vc.GetIdenticonPng(ownKey, 160)
	vc.GetIdenticonPng(keptKey, 80)
	vc.GetIdenticonPng(droppedKey, 80)
	for vc.GetIdenticonPng(ownKey, 160) == nil || vc.GetIdenticonPng(keptKey, 80) == nil || vc.GetIdenticonPng(droppedKey, 80) == nil {
		testing_receive(t, listener.changes, "the rasters to render")
	}

	// the dropped provider leaves; the change is re-emitted at once
	nextProviderIdentities := NewProviderIdentityList()
	nextProviderIdentities.Add(&ProviderIdentity{ClientId: NewId(), PublicKey: keptKey})
	device.providerIdentities = nextProviderIdentities
	vc.ProviderIdentitiesChanged()
	testing_receive(t, listener.changes, "the change to be re-emitted")
	// the controller prunes before it renders what is asked after the change
	vc.GetIdenticonPng(keptKey, 40)
	for vc.GetIdenticonPng(keptKey, 40) == nil {
		testing_receive(t, listener.changes, "the raster asked after the change")
	}

	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		for _, key := range []identiconKey{
			{publicKey: string(ownKey), size: 160},
			{publicKey: string(keptKey), size: 80},
			{publicKey: string(keptKey), size: 40},
		} {
			if _, ok := vc.identiconKeyRenders[key]; !ok {
				t.Errorf("raster %x %d dropped", key.publicKey, key.size)
			}
		}
		if _, ok := vc.identiconKeyRenders[identiconKey{publicKey: string(droppedKey), size: 80}]; ok {
			t.Error("the raster of a key the device no longer lists was kept")
		}
	}()
}

// The controller renders the same bytes as RenderIdenticonPng: the identicons
// look the same as when the apps rendered them.
func TestPostQuantumIdentityIdenticonIsTheCanonicalRaster(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	publicKey := testing_identityKey(3)
	vc := newPostQuantumIdentityViewController(ctx, &testing_postQuantumIdentityDevice{
		clientId:  NewId(),
		publicKey: publicKey,
	})
	defer vc.Close()
	listener := &testing_postQuantumIdentityListener{changes: make(chan struct{}, 64)}
	vc.AddPostQuantumIdentityListener(listener)

	expected, err := RenderIdenticonPng(publicKey, 80)
	if err != nil {
		t.Fatal(err)
	}
	png := vc.GetIdenticonPng(publicKey, 80)
	for png == nil {
		testing_receive(t, listener.changes, "the raster to render")
		png = vc.GetIdenticonPng(publicKey, 80)
	}
	if !bytes.Equal(png, expected) {
		t.Fatal("the controller's raster is not RenderIdenticonPng's")
	}
}
