//go:build sidecar_alone

package alone

// wake_test.go -- a phone that is woken. The two companies that do it are the server's own here (its alone_world_wake_test.go), and
// this harness stands for the phone's system: it gives the app its token, starts it behind the others for each wake, and shows what
// the app gives it.

import (
	"encoding/json"
	"net/url"
	"time"
)

// How long the phone's system lets a woken app run.
const wakeBudget = 25 * time.Second

// The company that wakes this kind of phone, or "" for an app that none wakes.
func (self *App) wakePlatform() string {
	return map[string]string{"ios": "apns", "android": "fcm"}[self.Name]
}

func (self *App) wakeToken() string { return "token-of-" + self.NetworkId }

// The phone's system gives the app its token, as at every start, and the app tells our server.
func (self *App) GiveWakeToken() {
	self.t.Helper()
	if platform := self.wakePlatform(); platform != "" {
		given := struct {
			Message string `json:"message"`
		}{}
		if err := json.Unmarshal(self.must(&request{Op: "act", On: "sidecar", Name: "SetPushToken", Args: []any{platform, self.wakeToken()}}), &given); err != nil || given.Message != "" {
			self.t.Fatalf("%s doesn't register for wakes: %s (%v)", self.Name, given.Message, err)
		}
	}
}

type wake struct {
	Class   string `json:"t"`
	Version string `json:"v"`
}

// Every wake for the phone so far.
func (self *App) wakes() []*wake {
	self.t.Helper()
	return askWorld[[]*wake](self.t, self.world, "/wakes", url.Values{"platform": {self.wakePlatform()}, "token": {self.wakeToken()}})
}

// The app is closed, and something of kind comes. A phone's system starts it behind the others and shows what it says, once, and the
// person taps that: what it leads to. In another app the person opens the app.
func (self *App) AwaitNoticeWhileClosed(kind string) (target string) {
	self.t.Helper()
	return self.awaitNotice(kind).Text("target_id")
}

// As AwaitNoticeWhileClosed, and answers the notice whole; an empty one for an app that none wakes.
func (self *App) awaitNotice(kind string) Snapshot {
	self.t.Helper()
	if self.wakePlatform() == "" {
		self.start()
		self.AwaitOnline()
		return Snapshot{}
	}
	seen, last := self.wakesSeen, "none"
	for end := time.Now().Add(mailTimeout); ; time.Sleep(time.Second) {
		for _, came := range self.wakes()[seen:] {
			seen += 1
			if self.process().hasEnded() {
				self.behind = true
				self.start()
				self.behind = false
			}
			result := self.wake(came)
			last = result.String()
			for _, notice := range result.List("notices") {
				if notice.Text("kind_id") != kind {
					continue
				}
				if !notice.Bool("may_show") {
					self.t.Fatalf("%s may not show the notice that its wake gave it: %s", self.Name, last)
				}
				self.must(&request{Op: "act", On: "app", Name: "NoticeShown", Args: []any{notice.Text("key")}})
				if again := self.wake(came).Row("notices", "key", notice.Text("key")); again != nil {
					self.t.Errorf("%s shows one notice twice: %s", self.Name, again)
				}
				self.wakesSeen = seen
				self.must(&request{Op: "leave", Yes: true})
				self.AwaitOnline()
				return notice
			}
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("%s says nothing of the %s that came while it was closed, after %d wakes, the last: %s", self.Name, kind, seen-self.wakesSeen, last)
		}
	}
}

// The woken app's work: what it would have the system show.
func (self *App) wake(came *wake) (result Snapshot) {
	self.t.Helper()
	self.called("app.Wake")
	if err := json.Unmarshal(self.must(&request{Op: "wake", Args: []any{came.Class, came.Version, wakeBudget.Milliseconds()}}), &result); err != nil {
		self.t.Fatal(err)
	}
	return result
}
