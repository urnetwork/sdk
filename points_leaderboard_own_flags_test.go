//go:build !ios_extension

package sdk

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Serves one page of the points leaderboard whose `me` carries the network's
// stored opt-in and emoji tag, and the two calls that change them. A page and
// a change can each be held at the server until the test releases it, so a
// test can look at the controller while the change, and then the page after
// it, is out.
type ownFlagsTestServer struct {
	stateLock      sync.Mutex
	public         bool
	emojiTag       string
	failSet        bool
	holdPages      bool
	release        chan struct{}
	holdSets       bool
	releaseSet     chan struct{}
	pagesAnswered  int
	visibilitySets []bool
}

func (self *ownFlagsTestServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stats/points-leaderboard":
			self.stateLock.Lock()
			hold := self.holdPages
			release := self.release
			self.stateLock.Unlock()
			if hold {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			self.stateLock.Lock()
			public := self.public
			emojiTag := self.emojiTag
			self.pagesAnswered += 1
			self.stateLock.Unlock()
			json.NewEncoder(w).Encode(map[string]any{
				"rows":         []any{},
				"total_ranked": 1,
				"me": map[string]any{
					"network_id":                "00000000-0000-0000-0000-000000000099",
					"network_name":              "own-network",
					"emoji_tag":                 emojiTag,
					"total_points":              42,
					"points_leaderboard_public": public,
				},
			})
		case "/network/points-ranking-visibility":
			var args SetPointsLeaderboardPublicArgs
			json.NewDecoder(r.Body).Decode(&args)
			self.waitSetRelease()
			self.stateLock.Lock()
			fail := self.failSet
			self.visibilitySets = append(self.visibilitySets, args.Public)
			if !fail {
				self.public = args.Public
			}
			public := self.public
			self.stateLock.Unlock()
			if fail {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"points_leaderboard_public": public})
		case "/network/emoji":
			var args SetEmojiTagArgs
			json.NewDecoder(r.Body).Decode(&args)
			self.waitSetRelease()
			self.stateLock.Lock()
			fail := self.failSet
			if !fail {
				self.emojiTag = args.EmojiTag
			}
			emojiTag := self.emojiTag
			self.stateLock.Unlock()
			if fail {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"emoji_tag": emojiTag})
		default:
			http.NotFound(w, r)
		}
	})
}

// Holds the next change and the page after it.
func (self *ownFlagsTestServer) hold() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.holdPages = true
	self.release = make(chan struct{})
	self.holdSets = true
	self.releaseSet = make(chan struct{})
}

func (self *ownFlagsTestServer) waitSetRelease() {
	self.stateLock.Lock()
	hold := self.holdSets
	release := self.releaseSet
	self.stateLock.Unlock()
	if hold {
		<-release
	}
}

func (self *ownFlagsTestServer) releaseSets() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.holdSets {
		self.holdSets = false
		close(self.releaseSet)
	}
}

func (self *ownFlagsTestServer) releasePages() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.holdPages {
		self.holdPages = false
		close(self.release)
	}
}

func (self *ownFlagsTestServer) answered() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pagesAnswered
}

// Records what `GetMe` says at every change event.
type ownFlagsRecorder struct {
	vc        *PointsLeaderboardViewController
	stateLock sync.Mutex
	publics   []bool
	emojiTags []string
	changed   chan struct{}
}

func (self *ownFlagsRecorder) PointsLeaderboardChanged() {
	if me := self.vc.GetMe(); me != nil {
		self.stateLock.Lock()
		self.publics = append(self.publics, me.PointsLeaderboardPublic)
		if me.Row != nil {
			self.emojiTags = append(self.emojiTags, me.Row.EmojiTag)
		}
		self.stateLock.Unlock()
	}
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

func (self *ownFlagsRecorder) reset() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.publics = nil
	self.emojiTags = nil
}

func (self *ownFlagsRecorder) seen() ([]bool, []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]bool{}, self.publics...), append([]string{}, self.emojiTags...)
}

func waitForOwnFlags(t *testing.T, recorder *ownFlagsRecorder, condition func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !condition() {
		select {
		case <-recorder.changed:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("timeout waiting for the leaderboard state")
		}
	}
}

func newOwnFlagsTest(t *testing.T) (*ownFlagsTestServer, *PointsLeaderboardViewController, *ownFlagsRecorder) {
	t.Helper()
	server := &ownFlagsTestServer{emojiTag: "🐬"}
	ctx, api := newTestApi(t, server.handler())
	// before the server closes, which waits for the requests it holds
	t.Cleanup(server.releasePages)
	t.Cleanup(server.releaseSets)
	// the two changes administer the network: they need its credential
	api.SetByJwt("synthetic-own-flags-network-token")
	vc := NewPointsLeaderboardViewControllerWithApi(ctx, api)
	t.Cleanup(vc.Close)
	recorder := &ownFlagsRecorder{vc: vc, changed: make(chan struct{}, 1)}
	sub := vc.AddPointsLeaderboardListener(recorder)
	t.Cleanup(sub.Close)

	vc.Start()
	waitForOwnFlags(t, recorder, func() bool { return vc.GetMe() != nil && !vc.IsLoading() })
	return server, vc, recorder
}

// Gets one api answer.
type setPublicAnswer struct {
	answers chan error
}

func (self *setPublicAnswer) Result(result *SetPointsLeaderboardPublicResult, err error) {
	self.answers <- err
}

type setEmojiTagAnswer struct {
	answers chan error
}

func (self *setEmojiTagAnswer) Result(result *SetEmojiTagResult, err error) {
	self.answers <- err
}

// The root cause of the switch snapping back on all four apps: after the opt-in
// was stored, Refresh's first change event carried the `me` from before the
// change, so for one round trip the switch showed the old value. The value set
// shows from the tap, through the refresh, until a page asked after the change
// lands.
func TestPointsLeaderboardSetPublicHoldsUntilFreshPage(t *testing.T) {
	server, vc, recorder := newOwnFlagsTest(t)
	if vc.GetMe().PointsLeaderboardPublic {
		t.Fatal("the network starts opted out")
	}

	// the change, and then the page after it, stay at the server until released
	server.hold()
	recorder.reset()
	answer := &setPublicAnswer{answers: make(chan error, 1)}
	if !vc.SetPublic(true, answer) {
		t.Fatal("SetPublic was refused")
	}
	if !vc.GetMe().PointsLeaderboardPublic || !vc.IsSettingPublic() {
		t.Fatalf("from the tap: public %v setting %v", vc.GetMe().PointsLeaderboardPublic, vc.IsSettingPublic())
	}
	// one change at a time
	if vc.SetPublic(false, answer) {
		t.Fatal("a second SetPublic went out while one was in flight")
	}
	server.releaseSets()
	select {
	case err := <-answer.answers:
		if err != nil {
			t.Fatalf("set public: %s", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer to SetPublic")
	}

	// the refresh is out and held: `me` from before the change must not show
	waitForOwnFlags(t, recorder, func() bool { return vc.IsLoading() })
	if !vc.GetMe().PointsLeaderboardPublic || vc.IsSettingPublic() {
		t.Fatalf("while the refresh is out: public %v setting %v", vc.GetMe().PointsLeaderboardPublic, vc.IsSettingPublic())
	}

	server.releasePages()
	waitForOwnFlags(t, recorder, func() bool { return !vc.IsLoading() && 2 <= server.answered() })
	if !vc.GetMe().PointsLeaderboardPublic {
		t.Fatal("after the fresh page: opted out")
	}
	publics, _ := recorder.seen()
	for i, public := range publics {
		if !public {
			t.Fatalf("change event %d showed the old opt-in (snap back): %v", i, publics)
		}
	}
	vc.stateLock.Lock()
	override := vc.publicOverride
	vc.stateLock.Unlock()
	if override != nil {
		t.Fatal("the fresh page did not hand the opt-in back to `me`")
	}
}

// A change the server did not store puts the server's value back.
func TestPointsLeaderboardSetPublicFailureRestores(t *testing.T) {
	server, vc, recorder := newOwnFlagsTest(t)
	server.stateLock.Lock()
	server.failSet = true
	server.stateLock.Unlock()

	answer := &setPublicAnswer{answers: make(chan error, 1)}
	vc.SetPublic(true, answer)
	select {
	case err := <-answer.answers:
		if err == nil {
			t.Fatal("the failed set reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer to SetPublic")
	}
	waitForOwnFlags(t, recorder, func() bool { return !vc.IsSettingPublic() })
	if vc.GetMe().PointsLeaderboardPublic {
		t.Fatal("a failed set left the switch on")
	}
}

// The emoji tag follows the same rule: the new tag shows from the save through
// the refresh, and a failed save puts the stored one back.
func TestPointsLeaderboardSetEmojiTagHoldsUntilFreshPage(t *testing.T) {
	server, vc, recorder := newOwnFlagsTest(t)
	if tag := vc.GetMe().Row.EmojiTag; tag != "🐬" {
		t.Fatalf("starting tag %q", tag)
	}

	server.hold()
	recorder.reset()
	answer := &setEmojiTagAnswer{answers: make(chan error, 1)}
	if !vc.SetEmojiTag("🦊", answer) {
		t.Fatal("SetEmojiTag was refused")
	}
	if tag := vc.GetMe().Row.EmojiTag; tag != "🦊" || !vc.IsSavingEmojiTag() {
		t.Fatalf("from the save: tag %q saving %v", tag, vc.IsSavingEmojiTag())
	}
	server.releaseSets()
	select {
	case err := <-answer.answers:
		if err != nil {
			t.Fatalf("set emoji tag: %s", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer to SetEmojiTag")
	}
	waitForOwnFlags(t, recorder, func() bool { return vc.IsLoading() })
	if tag := vc.GetMe().Row.EmojiTag; tag != "🦊" {
		t.Fatalf("while the refresh is out: tag %q", tag)
	}
	server.releasePages()
	waitForOwnFlags(t, recorder, func() bool { return !vc.IsLoading() && 2 <= server.answered() })
	_, emojiTags := recorder.seen()
	for i, tag := range emojiTags {
		if tag != "🦊" {
			t.Fatalf("change event %d showed the old tag: %v", i, emojiTags)
		}
	}

	server.stateLock.Lock()
	server.failSet = true
	server.stateLock.Unlock()
	vc.SetEmojiTag("🐙", answer)
	select {
	case err := <-answer.answers:
		if err == nil {
			t.Fatal("the failed save reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer to SetEmojiTag")
	}
	if tag := vc.GetMe().Row.EmojiTag; tag != "🦊" {
		t.Fatalf("a failed save must put the stored tag back: %q", tag)
	}
}

// An app with no device while signed in opens the board on its api, and the
// switch works there.
func TestPointsLeaderboardApiOpenerSetsPublic(t *testing.T) {
	server := &ownFlagsTestServer{emojiTag: "🐬"}
	_, api := newTestApi(t, server.handler())
	api.SetByJwt("synthetic-own-flags-network-token")
	vc := api.OpenPointsLeaderboardViewController()
	t.Cleanup(vc.Close)
	recorder := &ownFlagsRecorder{vc: vc, changed: make(chan struct{}, 1)}
	sub := vc.AddPointsLeaderboardListener(recorder)
	t.Cleanup(sub.Close)

	vc.Start()
	waitForOwnFlags(t, recorder, func() bool { return vc.GetMe() != nil && !vc.IsLoading() })
	answer := &setPublicAnswer{answers: make(chan error, 1)}
	if !vc.SetPublic(true, answer) {
		t.Fatal("SetPublic was refused")
	}
	select {
	case err := <-answer.answers:
		if err != nil {
			t.Fatalf("set public: %s", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer to SetPublic")
	}
	waitForOwnFlags(t, recorder, func() bool { return !vc.IsLoading() && 2 <= server.answered() })
	if !vc.GetMe().PointsLeaderboardPublic {
		t.Fatal("the switch did not stay on")
	}
}
