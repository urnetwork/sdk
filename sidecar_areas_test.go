//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// An areas listener that runs a function.
type testFuncAreasListener func(areasJson string)

func (self testFuncAreasListener) OnAreasChanged(areasJson string) {
	self(areasJson)
}

// The areas Areas answers, decoded.
func testSidecarAreasOf(t *testing.T, local *Sidecar) *sidecar.SidecarAreasView {
	t.Helper()
	encoded, err := local.Areas()
	if err != nil {
		t.Fatal(err)
	}
	return testDecodeSidecarAreas(t, encoded)
}

// encoded as a view, failing the test where it does not decode.
func testDecodeSidecarAreas(t *testing.T, encoded string) *sidecar.SidecarAreasView {
	t.Helper()
	view := &sidecar.SidecarAreasView{}
	if err := json.Unmarshal([]byte(encoded), view); err != nil {
		t.Fatalf("areas %q: %v", encoded, err)
	}
	return view
}

// A core view whose burner holds state and reason, beside a compute area that is open.
func testSidecarAreasCoreView(state string, reason string) *sidecar.SidecarAreasView {
	return &sidecar.SidecarAreasView{Version: 1, Areas: []*sidecar.SidecarAreaView{
		{Area: sidecar.SidecarAreaBurner, State: state, Reason: reason, Gates: []string{}},
		{Area: sidecar.SidecarAreaCompute, State: sidecar.SidecarAreaOpen, Gates: []string{}},
	}}
}

// Burner's gate is this SDK's mail attachment, which GetMail wraps: open only while it is attached, not_built where
// the SDK builds no mail, off with the attachment's reason otherwise, and a reason of the core's own, as the
// lifecycle's, stays. No other area moves.
func TestSidecarAreasReadBurnerFromTheMailAttachment(t *testing.T) {
	for _, test := range []struct {
		coreState  string
		coreReason string
		mailState  string
		mailReason string
		wantState  string
		wantReason string
	}{
		{sidecar.SidecarAreaOpen, "", sidecarComponentStateAttached, "", sidecar.SidecarAreaOpen, ""},
		{sidecar.SidecarAreaOpen, "", sidecarComponentStateWaiting, "attachment_pending", sidecar.SidecarAreaOff, "attachment_pending"},
		{sidecar.SidecarAreaOff, sidecar.SidecarAreaReasonNotAttached, sidecarComponentStateWaiting, "attachment_pending", sidecar.SidecarAreaOff, "attachment_pending"},
		{sidecar.SidecarAreaOff, sidecar.SidecarAreaReasonNotAttached, sidecarComponentStateRefused, "not_configured", sidecar.SidecarAreaOff, "not_configured"},
		{sidecar.SidecarAreaOff, sidecar.SidecarAreaReasonNotAttached, sidecarComponentStateRefused, "not_built", sidecar.SidecarAreaNotBuilt, "not_built"},
		{sidecar.SidecarAreaOff, "unenrolled", sidecarComponentStateRefused, "not_built", sidecar.SidecarAreaNotBuilt, "not_built"},
		{sidecar.SidecarAreaOff, "unenrolled", sidecarComponentStateWaiting, "attachment_pending", sidecar.SidecarAreaOff, "unenrolled"},
		{sidecar.SidecarAreaOff, "locked", sidecarComponentStateAttached, "", sidecar.SidecarAreaOff, "locked"},
		{sidecar.SidecarAreaOff, sidecar.SidecarAreaReasonClosed, sidecarComponentStateRefused, "closed", sidecar.SidecarAreaOff, sidecar.SidecarAreaReasonClosed},
	} {
		view := sidecarAreasWithMail(testSidecarAreasCoreView(test.coreState, test.coreReason), test.mailState, test.mailReason)
		burner, compute := view.Areas[0], view.Areas[1]
		if burner.State != test.wantState || burner.Reason != test.wantReason {
			t.Fatalf("%+v: burner %+v", test, burner)
		}
		if compute.State != sidecar.SidecarAreaOpen || compute.Reason != "" {
			t.Fatalf("%+v moved compute: %+v", test, compute)
		}
	}
}

// An unenrolled local Sidecar answers every area in AN-25's order, each built one off with the lifecycle as its
// reason, and storage not_built; the gates are never null.
func TestSidecarAreasFollowTheLocalCore(t *testing.T) {
	world := newTestSidecarWorld(t)
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassAndroid
	settings.Components.Add(SidecarComponentMail)
	local := world.openWith(t, settings, &sidecarLocalOptions{})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")

	encoded, err := local.Areas()
	if err != nil {
		t.Fatal(err)
	}
	view := testDecodeSidecarAreas(t, encoded)
	want := []string{"burner", "bot", "support", "compute", "team", "bridge", "connected_apps", "storage"}
	if view.Version != 1 || len(view.Areas) != len(want) {
		t.Fatalf("areas: %s", encoded)
	}
	for i, area := range view.Areas {
		switch {
		case area.Area != want[i] || area.Gates == nil:
			t.Fatalf("area %d: %+v in %s", i, area, encoded)
		case area.Area == "storage":
			if area.State != "not_built" || area.Reason != "no_accessor" {
				t.Fatalf("storage: %+v", area)
			}
		case area.State != "off" || area.Reason != "unenrolled":
			t.Fatalf("an unenrolled Sidecar's %s: %+v", area.Area, area)
		}
	}
}

// The listener hears the lifecycle's move once for each change of the answer, never an unchanged answer, and its last
// call is the answer Areas then gives.
func TestSidecarAreasListenerHearsTheLifecycle(t *testing.T) {
	world := newTestSidecarWorld(t)
	world.keyStore.setMode(testKeyStoreLocked)
	local := world.open(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateLocked, "")

	told := make(chan string, 16)
	sub := local.AddAreasListener(testFuncAreasListener(func(areasJson string) { told <- areasJson }))
	defer sub.Close()
	before := testSidecarAreasOf(t, local)
	for _, area := range before.Areas {
		if area.State != "not_built" && (area.State != "off" || area.Reason != "locked") {
			t.Fatalf("a locked Sidecar's %s: %+v", area.Area, area)
		}
	}
	last, err := local.Areas()
	if err != nil {
		t.Fatal(err)
	}

	world.keyStore.setMode(testKeyStoreWorking)
	callback, results := testSidecarResultCallback()
	local.Unlock("", callback)
	if result := <-results; !result.Ok {
		t.Fatalf("the unlock: %+v", result)
	}
	deadline := time.After(testSidecarTimeout)
	for {
		select {
		case areasJson := <-told:
			if areasJson == last {
				t.Fatalf("the listener was told an unchanged answer: %s", areasJson)
			}
			last = areasJson
			now, err := local.Areas()
			if err != nil {
				t.Fatal(err)
			}
			if now != areasJson || testAreasHoldReason(testDecodeSidecarAreas(t, areasJson), "locked") {
				continue
			}
			return
		case <-deadline:
			t.Fatalf("the listener did not hear the unlock; it last heard %s", last)
		}
	}
}

// Whether a built area of view is off for reason.
func testAreasHoldReason(view *sidecar.SidecarAreasView, reason string) bool {
	for _, area := range view.Areas {
		if area.State == "off" && area.Reason == reason {
			return true
		}
	}
	return false
}

// A closed Sidecar answers no areas and no counts and reads nothing; a listener added before Close is called no more
// once CloseAndWait returns, and one added after is never called. (A listener added before may be called before Close,
// for a change the opening Sidecar made meanwhile.)
func TestSidecarAreasAndBadgesOfAClosedSidecar(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	var calls atomic.Int32
	areasSub := local.AddAreasListener(testFuncAreasListener(func(string) { calls.Add(1) }))
	badgesSub := local.AddBadgesListener(testFuncBadgesListener(func(string) { calls.Add(1) }))
	world.close(t, local)
	callsAtClose := calls.Load()

	if encoded, err := local.Areas(); err != nil || encoded != `{"v":1,"areas":[]}` {
		t.Fatalf("a closed Sidecar's areas: %s, %v", encoded, err)
	}
	if encoded, err := local.Badges(); err != nil || encoded != `{"v":1}` {
		t.Fatalf("a closed Sidecar's badges: %s, %v", encoded, err)
	}
	afterAreas := local.AddAreasListener(testFuncAreasListener(func(string) { calls.Add(1) }))
	afterBadges := local.AddBadgesListener(testFuncBadgesListener(func(string) { calls.Add(1) }))
	for _, sub := range []Sub{areasSub, badgesSub, afterAreas, afterBadges} {
		sub.Close()
		sub.Close()
	}
	if after := calls.Load() - callsAtClose; after != 0 {
		t.Fatalf("a closed Sidecar called its listeners %d times", after)
	}
	var nilSidecar *Sidecar
	if encoded, err := nilSidecar.Areas(); err != nil || encoded != `{"v":1,"areas":[]}` {
		t.Fatalf("a nil Sidecar's areas: %s, %v", encoded, err)
	}
}

// A daemon's areas and counts are read there, and a listener hears the first answer, then a change. One that answers
// neither count, or has no areas, is no answer of nothing: the call refuses, and a listener hears nothing.
func TestSidecarAreasAndBadgesOfADaemon(t *testing.T) {
	var stateLock sync.Mutex
	methodReplies := map[string]string{}
	answer := func(replies map[string]string) {
		stateLock.Lock()
		defer stateLock.Unlock()
		methodReplies = replies
	}
	remote, err := newSidecarRemote(t.Context(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		noStatusPoll: true,
		dial: func(context.Context) (sidecarControlChannel, error) {
			return testAreasChannel(func(method string) (string, bool) {
				stateLock.Lock()
				defer stateLock.Unlock()
				reply, ok := methodReplies[method]
				return reply, ok
			}), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	if encoded, err := remote.Areas(); err != errSidecarRemoteNoMethod || encoded != "" {
		t.Fatalf("an older daemon's areas: %q, %v", encoded, err)
	}
	if encoded, err := remote.Badges(); err == nil || encoded != "" {
		t.Fatalf("a daemon that answers no count: %q", encoded)
	}

	const areasJson = `{"v":1,"areas":[{"area":"bot","state":"open","reason":"","gates":[]}]}`
	const offJson = `{"v":1,"areas":[{"area":"bot","state":"off","reason":"revoked","gates":[]}]}`
	answer(map[string]string{sidecarControlMethodAreas: areasJson, sidecarControlMethodMailUnread: `{"inboxes":3,"complete":true}`})
	if encoded, err := remote.Areas(); err != nil || encoded != areasJson {
		t.Fatalf("areas %q, %v", encoded, err)
	}
	// support that does not read leaves its own count out alone
	const mailBadges = `{"v":1,"burner_unread":3,"burner_unread_complete":true}`
	if encoded, err := remote.Badges(); err != nil || encoded != mailBadges {
		t.Fatalf("badges %q, %v", encoded, err)
	}

	heard := make(chan string, 8)
	hears := func(answer string) { heard <- answer }
	requireHeard := func(want string) {
		t.Helper()
		select {
		case answer := <-heard:
			if answer != want {
				t.Fatalf("heard %q, want %q", answer, want)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatalf("never heard %q", want)
		}
	}
	areas := remote.AddAreasListener(testFuncAreasListener(hears))
	requireHeard(areasJson)
	answer(map[string]string{sidecarControlMethodAreas: offJson})
	remote.events.offer(sidecar.SidecarEvent{Kind: sidecar.SidecarEventState})
	requireHeard(offJson)
	areas.Close()

	answer(map[string]string{
		sidecarControlMethodMailUnread:  `{"inboxes":0,"complete":true}`,
		sidecarControlMethodSupportList: `{"items":[{"entry":"100171","unread_replies":2},{"entry":"100172"}]}`,
	})
	badges := remote.AddBadgesListener(testFuncBadgesListener(hears))
	requireHeard(`{"v":1,"burner_unread":0,"burner_unread_complete":true,"support_unread":2}`)
	badges.Close()
}

// A daemon's session that answers each method's reply, and has no other method.
type testAreasChannel func(method string) (string, bool)

func (self testAreasChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	reply, ok := self(method)
	if !ok {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	return json.Unmarshal([]byte(reply), result)
}

func (self testAreasChannel) close() {}

// The follow tells each change once: nothing for an unchanged or unreadable answer, a change from a wake, from the
// channel taken before the read, or from the interval alone; offers made while one waits coalesce; a listener that
// panics loses only its own call; and nothing is told once its ctx ends.
func TestSidecarAreasFollowTellsEachChangeOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stateLock sync.Mutex
		answer := "a"
		changed := make(chan struct{})
		readCount := 0
		// while set, a read waits for it to close, outside the lock
		var holdRead chan struct{}
		set := func(next string) {
			stateLock.Lock()
			defer stateLock.Unlock()
			answer = next
		}
		moveChanged := func() {
			stateLock.Lock()
			defer stateLock.Unlock()
			close(changed)
			changed = make(chan struct{})
		}
		told := make(chan string, 16)
		var panicNext atomic.Bool
		wake := newSidecarAreasWake()
		follow := &sidecarAreasFollow{
			read: func(ctx context.Context) string {
				stateLock.Lock()
				readCount += 1
				hold := holdRead
				stateLock.Unlock()
				if hold != nil {
					<-hold
				}
				stateLock.Lock()
				defer stateLock.Unlock()
				return answer
			},
			changed: func() <-chan struct{} {
				stateLock.Lock()
				defer stateLock.Unlock()
				return changed
			},
			wake:     wake,
			interval: time.Minute,
			after:    time.After,
			tell: func(answer string) {
				if panicNext.CompareAndSwap(true, false) {
					panic("a listener's fault")
				}
				told <- answer
			},
			told: "a",
		}
		requireTold := func(want ...string) {
			t.Helper()
			synctest.Wait()
			for _, answer := range want {
				select {
				case got := <-told:
					if got != answer {
						t.Fatalf("told %q, want %q", got, answer)
					}
				default:
					t.Fatalf("not told %q", answer)
				}
			}
			select {
			case extra := <-told:
				t.Fatalf("told %q more", extra)
			default:
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			follow.run(ctx)
		}()
		requireTold()

		// a wake with the same answer tells nothing; with a new one, it tells it once
		wake.offer()
		requireTold()
		set("b")
		wake.offer()
		requireTold("b")

		// offers made while a read runs coalesce into one more read, and the answer is told once
		synctest.Wait()
		hold := make(chan struct{})
		stateLock.Lock()
		readsBefore := readCount
		holdRead = hold
		stateLock.Unlock()
		set("c")
		wake.offer()
		// the follow now waits inside its read
		synctest.Wait()
		wake.offer()
		wake.offer()
		stateLock.Lock()
		holdRead = nil
		stateLock.Unlock()
		close(hold)
		requireTold("c")
		stateLock.Lock()
		if reads := readCount - readsBefore; reads != 2 {
			stateLock.Unlock()
			t.Fatalf("two offers during a read read %d times after it", reads-1)
		}
		stateLock.Unlock()

		// the channel taken before the read tells a change no wake tells
		set("d")
		moveChanged()
		requireTold("d")

		// an unreadable answer is never told, and the answer after it is held to the last told
		set("")
		wake.offer()
		requireTold()
		set("d")
		wake.offer()
		requireTold()

		// a panicking listener loses its own call alone
		panicNext.Store(true)
		set("e")
		wake.offer()
		requireTold()
		set("f")
		wake.offer()
		requireTold("f")

		// the interval reads with no hint: the bubble's clock reaches it once everything waits
		set("g")
		if got := <-told; got != "g" {
			t.Fatalf("the interval's read told %q", got)
		}

		// nothing is told once ctx ends
		cancel()
		<-done
		set("h")
		wake.offer()
		requireTold()
	})
}

// A listener that only follows wakes reads nothing until one comes, and the core's state event is the only kind that
// wakes the areas.
func TestSidecarAreasWakeHearsStateEventsAlone(t *testing.T) {
	wake := newSidecarAreasWake()
	stateWake := &sidecarAreasStateWake{wake: wake}
	stateWake.SidecarEventReceived(nil)
	stateWake.SidecarEventReceived(&SidecarEvent{Kind: string(sidecar.SidecarEventMemberAdded)})
	select {
	case <-wake:
		t.Fatal("a member event woke the areas")
	default:
	}
	stateWake.SidecarEventReceived(&SidecarEvent{Kind: string(sidecar.SidecarEventState)})
	stateWake.SidecarEventReceived(&SidecarEvent{Kind: string(sidecar.SidecarEventState)})
	wake.OnComponentsChanged()
	select {
	case <-wake:
	default:
		t.Fatal("a state event did not wake the areas")
	}
	select {
	case <-wake:
		t.Fatal("three offers left more than one waiting")
	default:
	}
}
