//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The crash reports' rules (crash_reports.go, crash_report_view_controller.go;
// owner 2026-12-08: "Store the recent crash reports by default, and then on
// next start if there are any stored, ask the user if they want to send."):
// nothing leaves the device without Send, the prompt shows only when a crash
// report waits, Don't send forgets, the store's bounds hold, a report is never
// asked about twice, and what is sent carries no user data.

// A fixed clock the tests move by hand.
type crashReportTestClock struct {
	lock sync.Mutex
	now  time.Time
}

func (self *crashReportTestClock) Now() time.Time {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.now
}

func (self *crashReportTestClock) Advance(d time.Duration) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.now = self.now.Add(d)
}

// The sender the tests watch: each report's json, and the answer each call
// gets (nil after the scripted ones).
type crashReportTestSender struct {
	lock    sync.Mutex
	sent    [][]byte
	answers []error
}

func (self *crashReportTestSender) send(ctx context.Context, reportJson []byte) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.sent = append(self.sent, append([]byte(nil), reportJson...))
	if 0 < len(self.answers) {
		answer := self.answers[0]
		self.answers = self.answers[1:]
		return answer
	}
	return nil
}

func (self *crashReportTestSender) count() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return len(self.sent)
}

func (self *crashReportTestSender) reports() [][]byte {
	self.lock.Lock()
	defer self.lock.Unlock()
	return append([][]byte(nil), self.sent...)
}

// Settings whose waits fire at once, so that no test depends on time.
func crashReportTestSettings() *crashReportSettings {
	settings := defaultCrashReportSettings()
	settings.after = func(time.Duration) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}
	return settings
}

var crashReportTestNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func newCrashReportTestStore(t *testing.T, settings *crashReportSettings, clock *crashReportTestClock) *CrashReportStore {
	t.Helper()
	return newCrashReportStore(t.TempDir(), EventPlatformIos, settings, clock.Now, connect.DefaultLogger())
}

// A MetricKit diagnostic payload with crashes and hangs whose call stacks
// differ by mark, and the private things a real payload can hold besides
// them: the region, the pid, an exception message, a virtual memory region
// with the app container's path, a termination reason with a path and a uuid,
// a frame's address, and the low power and TestFlight flags.
func crashReportTestPayload(crashCount int, hangCount int, mark int) string {
	frame := func(n int) map[string]any {
		return map[string]any{
			"binaryUUID":                  "3983C40F-EE4F-3AC1-B771-E83A79D9521E",
			"offsetIntoBinaryTextSegment": 7733064 + n + 1000*mark,
			"sampleCount":                 1,
			"binaryName":                  "URnetwork",
			"address":                     int64(4334493712) + int64(n),
			"subFrames": []any{map[string]any{
				"binaryUUID":                  "5D2B8A8B-1B2C-3D4E-5F60-718293A4B5C6",
				"offsetIntoBinaryTextSegment": 2048 + n,
				"sampleCount":                 1,
				"binaryName":                  "libsystem_kernel.dylib",
				"address":                     int64(6442450944) + int64(n),
			}},
		}
	}
	metaData := func(kind string) map[string]any {
		m := map[string]any{
			"appVersion":           "2026.12.8",
			"appBuildVersion":      "1119217940",
			"osVersion":            "iPhone OS 26.2 (23C55)",
			"deviceType":           "iPhone14,5",
			"platformArchitecture": "arm64e",
			"bundleIdentifier":     "network.ur",
			"regionFormat":         "CA",
			"pid":                  4242,
			"isTestFlightApp":      true,
			"lowPowerModeEnabled":  false,
		}
		if kind == "crash" {
			m["exceptionType"] = 1
			m["exceptionCode"] = 0
			m["signal"] = 11
			m["terminationReason"] = "Namespace DYLD, Code 1 Library missing at /private/var/containers/Bundle/Application/1A2B3C4D-5E6F-7081-92A3-B4C5D6E7F809/URnetwork.app/URnetwork"
			m["virtualMemoryRegionInfo"] = "0 is not in any region. __TEXT /private/var/containers/Bundle/Application/1A2B3C4D-5E6F-7081-92A3-B4C5D6E7F809/URnetwork.app/URnetwork"
			m["exceptionReason"] = map[string]any{
				"composedMessage": "user jane@example.com opened /Users/jane/Documents/secret.txt",
				"formatString":    "user %@ opened %@",
				"arguments":       []any{"jane@example.com", "/Users/jane/Documents/secret.txt"},
				"exceptionName":   "NSInvalidArgumentException",
				"className":       "NSException",
				"exceptionType":   "Objective-C exception",
			}
		} else {
			m["hangDuration"] = "3.5 sec"
		}
		return m
	}
	diagnostic := func(kind string, n int) map[string]any {
		return map[string]any{
			"version":            "1.0.0",
			"diagnosticMetaData": metaData(kind),
			"callStackTree": map[string]any{
				"callStackPerThread": kind == "crash",
				"callStacks": []any{
					map[string]any{"threadAttributed": true, "callStackRootFrames": []any{frame(n)}},
					map[string]any{"threadAttributed": false, "callStackRootFrames": []any{frame(n + 1)}},
				},
			},
		}
	}
	payload := map[string]any{
		"timeStampBegin": "2026-12-07 10:00:00",
		"timeStampEnd":   "2026-12-07 10:59:59",
	}
	crashes := []any{}
	for i := 0; i < crashCount; i += 1 {
		crashes = append(crashes, diagnostic("crash", i))
	}
	hangs := []any{}
	for i := 0; i < hangCount; i += 1 {
		hangs = append(hangs, diagnostic("hang", 100+i))
	}
	if 0 < len(crashes) {
		payload["crashDiagnostics"] = crashes
	}
	if 0 < len(hangs) {
		payload["hangDiagnostics"] = hangs
	}
	content, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return string(content)
}

var crashReportTestEndMillis = time.Date(2026, 12, 7, 10, 59, 59, 0, time.UTC).UnixMilli()

// A controller on store with the test sender; canSend reads session.
func newCrashReportTestController(store *CrashReportStore, sender *crashReportTestSender, session *bool, sessionLock *sync.Mutex) *CrashReportViewController {
	return newCrashReportViewController(
		context.Background(),
		store,
		store.settings,
		sender.send,
		func() bool {
			sessionLock.Lock()
			defer sessionLock.Unlock()
			return *session
		},
	)
}

// Waits for the controller's goroutines to settle on a snapshot that
// satisfies done.
func waitForCrashReportSnapshot(t *testing.T, vc *CrashReportViewController, done func(*CrashReportSnapshot) bool) *CrashReportSnapshot {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		snapshot := vc.GetSnapshot()
		if done(snapshot) {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("the snapshot never got there: %+v", snapshot)
		}
		time.Sleep(time.Millisecond)
	}
}

// Waits until the start's first pass over the store and its upload are done,
// and no pass runs.
func waitForCrashReportIdle(t *testing.T, vc *CrashReportViewController) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		idle := func() bool {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			return 1 <= vc.refreshPasses && 1 <= vc.uploadPasses && !vc.refreshing && !vc.uploading && !vc.polling
		}()
		if idle {
			// a pass started from a store change may have just begun
			time.Sleep(5 * time.Millisecond)
			vc.stateLock.Lock()
			still := !vc.refreshing && !vc.uploading && !vc.polling
			vc.stateLock.Unlock()
			if still {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the controller never settled")
		}
		time.Sleep(time.Millisecond)
	}
}

func crashReportFiles(t *testing.T, store *CrashReportStore) []string {
	t.Helper()
	entries, err := os.ReadDir(store.dir)
	if err != nil {
		t.Fatal(err)
	}
	files := []string{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), crashReportFileNamePrefix) {
			files = append(files, entry.Name())
		}
	}
	return files
}

// Nothing leaves the device until the user answers Send: not at the start,
// not while the prompt shows, not after Don't send, and not on another start.
func TestCrashReportNothingIsSentWithoutSend(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	if n := store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 1, 0), 0, crashReportTestEndMillis); n != 2 {
		t.Fatalf("kept %d reports, want 2", n)
	}
	sender := &crashReportTestSender{}
	session, sessionLock := true, &sync.Mutex{}

	vc := newCrashReportTestController(store, sender, &session, sessionLock)
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	waitForCrashReportIdle(t, vc)
	if n := sender.count(); n != 0 {
		t.Fatalf("%d reports sent while the prompt waits for an answer", n)
	}
	vc.Close()

	// closed without an answer: the next start asks again, and sends nothing
	vc = newCrashReportTestController(store, sender, &session, sessionLock)
	vc.Start()
	snapshot := waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	if snapshot.ReportCount != 2 {
		t.Fatalf("the prompt asks about %d reports, want 2", snapshot.ReportCount)
	}
	vc.DontSend()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ReportCount == 0 })
	waitForCrashReportIdle(t, vc)
	if n := sender.count(); n != 0 {
		t.Fatalf("%d reports sent after Don't send", n)
	}
	vc.Close()
}

// The prompt shows only when a crash report waits and there is a session: not
// with no report, not for hangs alone, and not signed out until a session
// comes.
func TestCrashReportPromptShowsOnlyWhenACrashReportWaits(t *testing.T) {
	sender := &crashReportTestSender{}
	sessionLock := &sync.Mutex{}

	t.Run("no reports", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
		session := true
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		waitForCrashReportIdle(t, vc)
		if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt || snapshot.ReportCount != 0 {
			t.Fatalf("snapshot with no reports: %+v", snapshot)
		}
	})

	t.Run("hangs alone", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(0, 2, 0), 0, crashReportTestEndMillis)
		session := true
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		snapshot := waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ReportCount == 2 })
		waitForCrashReportIdle(t, vc)
		if snapshot = vc.GetSnapshot(); snapshot.ShowPrompt {
			t.Fatalf("a hang alone asks: %+v", snapshot)
		}
	})

	t.Run("a crash signed out, then signed in", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		settings := crashReportTestSettings()
		// The report count can be visible before the credential poll starts.
		// Keep the session signed out until the poll requests its first timer.
		pollRequested := make(chan time.Duration, 1)
		poll := make(chan time.Time, 1)
		var firstPoll sync.Once
		settings.after = func(interval time.Duration) <-chan time.Time {
			firstPoll.Do(func() { pollRequested <- interval })
			return poll
		}
		store := newCrashReportTestStore(t, settings, clock)
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
		session := false
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		select {
		case interval := <-pollRequested:
			if interval != settings.CredentialPollInterval {
				t.Fatalf("poll interval = %s, want %s", interval, settings.CredentialPollInterval)
			}
		case <-time.After(testingScaled(10 * time.Second)):
			t.Fatal("the signed-out controller never requested a credential poll")
		}
		if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt || snapshot.ReportCount != 1 || snapshot.SendingCount != 0 {
			t.Fatalf("signed-out snapshot: %+v", snapshot)
		}
		sessionLock.Lock()
		session = true
		sessionLock.Unlock()
		// closed and not sent: a controller that first looks for the session
		// after this no longer waits for the poll
		close(poll)
		snapshot := waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
		if snapshot.ReportCount != 1 || snapshot.SendingCount != 0 {
			t.Fatalf("signed-in snapshot: %+v", snapshot)
		}
	})

	t.Run("a crash that comes after the start", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
		session := true
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		waitForCrashReportIdle(t, vc)
		// MetricKit hands the payload over some time after the launch
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	})

	if n := sender.count(); n != 0 {
		t.Fatalf("%d reports sent with no Send", n)
	}
}

// Don't send forgets the reports, their files too, and MetricKit handing the
// same payload over again keeps nothing and asks nothing.
func TestCrashReportDontSendForgets(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	payload := crashReportTestPayload(1, 1, 0)
	store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis)
	if files := crashReportFiles(t, store); len(files) != 2 {
		t.Fatalf("report files %v, want 2", files)
	}
	sender := &crashReportTestSender{}
	session, sessionLock := true, &sync.Mutex{}
	vc := newCrashReportTestController(store, sender, &session, sessionLock)
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	vc.DontSend()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return !s.ShowPrompt && s.ReportCount == 0 })
	waitForCrashReportIdle(t, vc)
	vc.Close()
	if files := crashReportFiles(t, store); len(files) != 0 {
		t.Fatalf("report files left after Don't send: %v", files)
	}
	pending, approved := store.entries()
	if len(pending) != 0 || len(approved) != 0 {
		t.Fatalf("reports kept after Don't send: %d pending, %d approved", len(pending), len(approved))
	}

	// MetricKit's past payloads at the next launch
	if n := store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis); n != 0 {
		t.Fatalf("the answered payload kept %d reports again", n)
	}
	vc = newCrashReportTestController(store, sender, &session, sessionLock)
	defer vc.Close()
	vc.Start()
	waitForCrashReportIdle(t, vc)
	if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt {
		t.Fatalf("asked twice: %+v", snapshot)
	}
	if n := sender.count(); n != 0 {
		t.Fatalf("%d reports sent", n)
	}
}

// Send sends each report the prompt asked about once, hangs included, then
// forgets them; they are never asked about or sent again.
func TestCrashReportSendSendsOnceThenForgets(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	payload := crashReportTestPayload(1, 1, 0)
	store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis)
	sender := &crashReportTestSender{}
	session, sessionLock := true, &sync.Mutex{}
	vc := newCrashReportTestController(store, sender, &session, sessionLock)
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	vc.Send()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool {
		return !s.ShowPrompt && s.ReportCount == 0 && s.SendingCount == 0
	})
	waitForCrashReportIdle(t, vc)
	if n := sender.count(); n != 2 {
		t.Fatalf("%d reports sent, want the crash and the hang once each", n)
	}
	kinds := []string{}
	for _, reportJson := range sender.reports() {
		var report crashReport
		if err := json.Unmarshal(reportJson, &report); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, report.Kind)
	}
	sort.Strings(kinds)
	if strings.Join(kinds, ",") != "crash,hang" {
		t.Fatalf("sent %v", kinds)
	}
	if files := crashReportFiles(t, store); len(files) != 0 {
		t.Fatalf("report files left after they were sent: %v", files)
	}

	// a second Send in the same start does nothing
	vc.Send()
	vc.Close()

	if n := store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis); n != 0 {
		t.Fatalf("the sent payload kept %d reports again", n)
	}
	vc = newCrashReportTestController(store, sender, &session, sessionLock)
	defer vc.Close()
	vc.Start()
	waitForCrashReportIdle(t, vc)
	if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt {
		t.Fatalf("asked twice: %+v", snapshot)
	}
	if n := sender.count(); n != 2 {
		t.Fatalf("%d reports sent, want 2", n)
	}
}

// After an answer, reports that come in the same start wait for the next
// start's prompt.
func TestCrashReportAnswerHoldsUntilTheNextStart(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
	sender := &crashReportTestSender{}
	session, sessionLock := true, &sync.Mutex{}
	vc := newCrashReportTestController(store, sender, &session, sessionLock)
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	vc.DontSend()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ReportCount == 0 })
	store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 1), 0, crashReportTestEndMillis)
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ReportCount == 1 })
	waitForCrashReportIdle(t, vc)
	if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt {
		t.Fatalf("asked again in the same start: %+v", snapshot)
	}
	vc.Close()

	vc = newCrashReportTestController(store, sender, &session, sessionLock)
	defer vc.Close()
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt && s.ReportCount == 1 })
}

// The store keeps at most MaxReportCount reports, the newest, and none older
// than MaxAge; the reports it drops are not kept again.
func TestCrashReportLimitsHold(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	settings := crashReportTestSettings()
	store := newCrashReportTestStore(t, settings, clock)

	// twelve crashes, one payload each, an hour apart: the ten newest stay
	for i := 0; i < 12; i += 1 {
		end := crashReportTestEndMillis - int64(12-i)*time.Hour.Milliseconds()
		if n := store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, i), 0, end); n != 1 {
			t.Fatalf("payload %d kept %d reports", i, n)
		}
	}
	pending, _ := store.entries()
	if len(pending) != settings.MaxReportCount {
		t.Fatalf("%d reports kept, want %d", len(pending), settings.MaxReportCount)
	}
	if files := crashReportFiles(t, store); len(files) != settings.MaxReportCount {
		t.Fatalf("%d report files, want %d", len(files), settings.MaxReportCount)
	}
	oldestKept := crashReportTestEndMillis - 10*time.Hour.Milliseconds()
	for _, entry := range pending {
		if entry.HappenedMillis < oldestKept {
			t.Fatalf("an older report was kept over a newer one: %d", entry.HappenedMillis)
		}
	}
	// a dropped one is not kept again
	if n := store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis-12*time.Hour.Milliseconds()); n != 0 {
		t.Fatalf("a dropped report was kept again: %d", n)
	}

	// one payload with more crashes than the store keeps
	store2 := newCrashReportTestStore(t, settings, clock)
	if n := store2.AddMetricKitDiagnosticPayload(crashReportTestPayload(15, 0, 0), 0, crashReportTestEndMillis); n != settings.MaxReportCount {
		t.Fatalf("one payload kept %d reports, want %d", n, settings.MaxReportCount)
	}

	// older than MaxAge: never kept
	store3 := newCrashReportTestStore(t, settings, clock)
	old := crashReportTestNow.Add(-settings.MaxAge - time.Hour).UnixMilli()
	if n := store3.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, old); n != 0 {
		pending, _ := store3.entries()
		if 0 < len(pending) {
			t.Fatalf("a report older than MaxAge was kept")
		}
	}
	// and a kept one goes once it is older than MaxAge
	store3.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 1), 0, crashReportTestEndMillis)
	clock.Advance(settings.MaxAge + time.Hour)
	if !store3.prune() {
		t.Fatal("the report past MaxAge did not go")
	}
	if pending, _ := store3.entries(); len(pending) != 0 {
		t.Fatalf("%d reports past MaxAge kept", len(pending))
	}
	if files := crashReportFiles(t, store3); len(files) != 0 {
		t.Fatalf("report files past MaxAge: %v", files)
	}
}

// A report is at most ReportMaxByteCount bytes: one larger keeps the threads
// that fit, the one the crash is attributed to first, and says it was
// truncated.
func TestCrashReportSizeIsBounded(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	settings := crashReportTestSettings()
	settings.ReportMaxByteCount = 16 * 1024
	store := newCrashReportTestStore(t, settings, clock)

	// a crash with 200 threads of 40 frames each
	frames := func(thread int) []any {
		var root map[string]any
		var cur map[string]any
		for i := 0; i < 40; i += 1 {
			f := map[string]any{
				"binaryUUID":                  "3983C40F-EE4F-3AC1-B771-E83A79D9521E",
				"offsetIntoBinaryTextSegment": 1000*thread + i,
				"sampleCount":                 1,
				"binaryName":                  "URnetwork",
			}
			if root == nil {
				root = f
			} else {
				cur["subFrames"] = []any{f}
			}
			cur = f
		}
		return []any{root}
	}
	callStacks := []any{}
	for i := 0; i < 200; i += 1 {
		callStacks = append(callStacks, map[string]any{"threadAttributed": i == 150, "callStackRootFrames": frames(i)})
	}
	payload, _ := json.Marshal(map[string]any{
		"crashDiagnostics": []any{map[string]any{
			"diagnosticMetaData": map[string]any{"appVersion": "2026.12.8", "exceptionType": 1, "signal": 11},
			"callStackTree":      map[string]any{"callStackPerThread": true, "callStacks": callStacks},
		}},
	})
	if n := store.AddMetricKitDiagnosticPayload(string(payload), 0, crashReportTestEndMillis); n != 1 {
		t.Fatalf("kept %d reports, want 1", n)
	}
	pending, _ := store.entries()
	content, err := store.read(pending[0].ReportId)
	if err != nil {
		t.Fatal(err)
	}
	if settings.ReportMaxByteCount < len(content) {
		t.Fatalf("the report is %d bytes, over %d", len(content), settings.ReportMaxByteCount)
	}
	var report crashReport
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	if !report.Truncated || len(report.CallStacks) == 0 || !report.CallStacks[0].ThreadAttributed {
		t.Fatalf("the oversized report kept %d stacks, truncated %t", len(report.CallStacks), report.Truncated)
	}
	// whole threads, and as many as fit
	for i, stack := range report.CallStacks {
		if n := crashReportTestDepth(stack.Frames); n != 40 {
			t.Fatalf("stack %d kept %d frames of 40", i, n)
		}
	}
	if room := settings.ReportMaxByteCount - len(content); len(content)/len(report.CallStacks) < room {
		t.Fatalf("%d stacks in %d bytes leave room for another in %d", len(report.CallStacks), len(content), settings.ReportMaxByteCount)
	}

	// one whose attributed thread does not fit is not kept
	small := crashReportTestSettings()
	small.ReportMaxByteCount = 2 * 1024
	if n := newCrashReportTestStore(t, small, clock).AddMetricKitDiagnosticPayload(string(payload), 0, crashReportTestEndMillis); n != 0 {
		t.Fatalf("a report without its attributed thread was kept: %d", n)
	}

	// the frame bounds hold too
	settings2 := crashReportTestSettings()
	settings2.MaxFrameCount = 100
	settings2.MaxCallStackCount = 3
	store2 := newCrashReportTestStore(t, settings2, clock)
	store2.AddMetricKitDiagnosticPayload(string(payload), 0, crashReportTestEndMillis)
	pending, _ = store2.entries()
	content, _ = store2.read(pending[0].ReportId)
	report = crashReport{}
	json.Unmarshal(content, &report)
	frameCount := 0
	var count func(frames []*crashReportFrame)
	count = func(frames []*crashReportFrame) {
		for _, f := range frames {
			frameCount += 1
			count(f.SubFrames)
		}
	}
	for _, stack := range report.CallStacks {
		count(stack.Frames)
	}
	if !report.Truncated || 100 < frameCount || 3 < len(report.CallStacks) || !report.CallStacks[0].ThreadAttributed {
		t.Fatalf("frames %d, stacks %d, truncated %t", frameCount, len(report.CallStacks), report.Truncated)
	}
}

// The number of frames down the first path of a call stack.
func crashReportTestDepth(frames []*crashReportFrame) int {
	depth := 0
	for 0 < len(frames) {
		depth += 1
		frames = frames[0].SubFrames
	}
	return depth
}

// A call stack of a MetricKit payload: one path of 40 frames, each sampled
// sampleCount times, whose offsets are 1000 times mark and up from the first.
// binaryNames names the first frame's binary and the last's; the rest are the
// app's.
func crashReportTestThread(attributed bool, binaryNames [2]string, mark int, sampleCount int) map[string]any {
	frames := []any{}
	for i := 39; 0 <= i; i -= 1 {
		name := "URnetwork"
		switch i {
		case 0:
			name = binaryNames[0]
		case 39:
			name = binaryNames[1]
		}
		frame := map[string]any{
			"binaryUUID":                  "3983C40F-EE4F-3AC1-B771-E83A79D9521E",
			"offsetIntoBinaryTextSegment": 1000*mark + i,
			"sampleCount":                 sampleCount,
			"binaryName":                  name,
		}
		if 0 < len(frames) {
			frame["subFrames"] = frames
		}
		frames = []any{frame}
	}
	return map[string]any{"threadAttributed": attributed, "callStackRootFrames": frames}
}

// A payload of one diagnostic, under key, with these call stacks.
func crashReportTestStacksPayload(t *testing.T, key string, metaData map[string]any, callStacks []any) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		key: []any{map[string]any{
			"diagnosticMetaData": metaData,
			"callStackTree":      map[string]any{"callStackPerThread": true, "callStacks": callStacks},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

// Keeps the payload's one report in a store with these settings, and reads it
// as it is sent, nil when none was kept.
func keepCrashReportTestPayload(t *testing.T, settings *crashReportSettings, payload string) ([]byte, *crashReport) {
	t.Helper()
	store := newCrashReportTestStore(t, settings, &crashReportTestClock{now: crashReportTestNow})
	if n := store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis); n == 0 {
		return nil, nil
	}
	pending, _ := store.entries()
	content, err := store.read(pending[0].ReportId)
	if err != nil {
		t.Fatalf("a kept report cannot be read, and is never sent (at most %d bytes): %s", settings.ReportMaxByteCount, err)
	}
	if settings.ReportMaxByteCount < len(content) {
		t.Fatalf("the report is %d bytes, over %d", len(content), settings.ReportMaxByteCount)
	}
	var report crashReport
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	return content, &report
}

// The marks of the report's threads (crashReportTestThread), in order.
func crashReportTestMarks(report *crashReport) []uint64 {
	marks := []uint64{}
	for _, stack := range report.CallStacks {
		marks = append(marks, stack.Frames[0].Offset/1000)
	}
	return marks
}

// A hang is the main thread's, and the system may attribute it to the threads
// that ran meanwhile. A report over the size keeps the main thread: without it
// the report of a hang cannot say what hung. The first hang a user sent
// (iOS 27.3 beta) was attributed to four worker threads, and the report held
// only those.
func TestCrashReportOverTheSizeKeepsTheMainThreadOfAHang(t *testing.T) {
	// a hang's stacks have the outermost frame first
	mainThread := [2]string{"dyld", "URnetwork"}
	worker := [2]string{"libsystem_pthread.dylib", "URnetwork"}
	callStacks := []any{}
	for i := 0; i < 100; i += 1 {
		if i == 50 {
			callStacks = append(callStacks, crashReportTestThread(false, mainThread, i, 1))
		} else {
			callStacks = append(callStacks, crashReportTestThread(i == 70 || i == 80, worker, i, 1))
		}
	}
	settings := crashReportTestSettings()
	settings.ReportMaxByteCount = 32 * 1024
	_, report := keepCrashReportTestPayload(t, settings,
		crashReportTestStacksPayload(t, "hangDiagnostics", map[string]any{"hangDuration": "1 sec"}, callStacks))
	if report == nil {
		t.Fatal("the hang was not kept")
	}
	// the main thread, the attributed threads, then the others from the first
	if marks := crashReportTestMarks(report); len(marks) < 4 || !slices.Equal(marks[:4], []uint64{50, 70, 80, 0}) {
		t.Fatalf("the report kept threads %v, want the main thread 50, the attributed 70 and 80, then the others", marks)
	}
	if !report.Truncated {
		t.Fatal("the report does not say that threads were left out")
	}
}

// A crash is the thread's it is attributed to. The main thread comes next, also
// here, where a stack has its outermost frame last.
func TestCrashReportOverTheSizeKeepsTheCrashedThreadThenTheMainThread(t *testing.T) {
	mainThread := [2]string{"libsystem_kernel.dylib", "dyld"}
	worker := [2]string{"libsystem_kernel.dylib", "libsystem_pthread.dylib"}
	callStacks := []any{}
	for i := 0; i < 100; i += 1 {
		if i == 50 {
			callStacks = append(callStacks, crashReportTestThread(false, mainThread, i, 1))
		} else {
			callStacks = append(callStacks, crashReportTestThread(i == 70, worker, i, 1))
		}
	}
	settings := crashReportTestSettings()
	settings.ReportMaxByteCount = 32 * 1024
	_, report := keepCrashReportTestPayload(t, settings,
		crashReportTestStacksPayload(t, "crashDiagnostics", map[string]any{"signal": 11}, callStacks))
	if report == nil {
		t.Fatal("the crash was not kept")
	}
	if marks := crashReportTestMarks(report); len(marks) < 3 || !slices.Equal(marks[:3], []uint64{70, 50, 0}) {
		t.Fatalf("the report kept threads %v, want the attributed 70, the main thread 50, then the others", marks)
	}
}

// The longer a hang, the larger the main thread's tree of samples. One larger
// than the size by itself keeps the branches that hold most of the samples,
// whole down to the innermost frame, instead of the thread or the report going.
func TestCrashReportKeepsTheHeaviestOfAMainThreadOverTheSize(t *testing.T) {
	branches := func(mark int, sampleCount int) []any {
		return crashReportTestThread(false, [2]string{"URnetwork", "libsystem_kernel.dylib"}, mark, sampleCount)["callStackRootFrames"].([]any)
	}
	const heaviest = 7
	subFrames := []any{}
	for i := 0; i < 20; i += 1 {
		if i == heaviest {
			subFrames = append(subFrames, branches(i, 40)...)
		} else {
			subFrames = append(subFrames, branches(i, 3)...)
		}
	}
	mainThread := map[string]any{"threadAttributed": false, "callStackRootFrames": []any{map[string]any{
		"binaryUUID": "5D2B8A8B-1B2C-3D4E-5F60-718293A4B5C6", "binaryName": "dyld",
		"offsetIntoBinaryTextSegment": 1, "sampleCount": 97, "subFrames": subFrames,
	}}}
	// attributed threads with no room left for either
	worker := [2]string{"libsystem_pthread.dylib", "URnetwork"}
	callStacks := []any{crashReportTestThread(true, worker, 30, 1), crashReportTestThread(true, worker, 31, 1), mainThread}

	settings := crashReportTestSettings()
	settings.ReportMaxByteCount = 8 * 1024
	_, report := keepCrashReportTestPayload(t, settings,
		crashReportTestStacksPayload(t, "hangDiagnostics", map[string]any{"hangDuration": "12 sec"}, callStacks))
	if report == nil {
		t.Fatal("the hang was not kept")
	}
	if len(report.CallStacks) == 0 || len(report.CallStacks[0].Frames) != 1 || report.CallStacks[0].Frames[0].BinaryName != "dyld" {
		t.Fatalf("the report's first thread is not the main thread: %d threads", len(report.CallStacks))
	}
	kept := report.CallStacks[0].Frames[0].SubFrames
	if len(kept) != 1 || kept[0].Offset != 1000*heaviest || crashReportTestDepth(kept) != 40 {
		t.Fatalf("the main thread kept %d branches, the first %d frames deep, want the heaviest one's 40", len(kept), crashReportTestDepth(kept))
	}
	if !report.Truncated {
		t.Fatal("the report does not say that frames were left out")
	}
}

// The size is the report's as it is sent, with its id. The threads were
// measured before the store gave the report its id, so a report they filled was
// over the size by it, could not be read again, and was never sent.
func TestCrashReportFilledToTheSizeIsRead(t *testing.T) {
	callStacks := []any{}
	for i := 0; i < 3; i += 1 {
		callStacks = append(callStacks, crashReportTestThread(i == 0, [2]string{"libsystem_kernel.dylib", "libsystem_pthread.dylib"}, 1+i, 1))
	}
	payload := crashReportTestStacksPayload(t, "crashDiagnostics", map[string]any{"signal": 11}, callStacks)
	whole, _ := keepCrashReportTestPayload(t, crashReportTestSettings(), payload)
	if whole == nil {
		t.Fatal("the crash was not kept")
	}
	// every size around the one the whole report fits in
	for byteCount := len(whole) + 8; len(whole)-128 <= byteCount; byteCount -= 1 {
		settings := crashReportTestSettings()
		settings.ReportMaxByteCount = byteCount
		content, report := keepCrashReportTestPayload(t, settings, payload)
		if report == nil {
			t.Fatalf("the crash was not kept in %d bytes", byteCount)
		}
		if fits := len(whole) <= byteCount; fits != (len(content) == len(whole)) {
			t.Fatalf("a report of %d bytes is %d in %d", len(whole), len(content), byteCount)
		}
	}
}

// The server refuses a report whose object, the report and the day it was
// stored, is over 256 KiB, and the app then forgets it. The largest report the
// store keeps fits.
func TestCrashReportAtTheSizeFitsTheServersBound(t *testing.T) {
	const serverMaxReportByteCount = 256 * 1024
	around, err := json.Marshal(map[string]any{"stored_day": "2006-01-02", "report": json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	if n := defaultCrashReportSettings().ReportMaxByteCount + len(around); serverMaxReportByteCount < n {
		t.Fatalf("the largest report is stored in %d bytes, and the server takes %d", n, serverMaxReportByteCount)
	}
}

// A report that says nothing of what happened is not kept, so the user is never
// asked to send it. The rest of its payload is.
func TestCrashReportThatSaysNothingIsNotKept(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	const metaData = `"diagnosticMetaData": {"appVersion": "2026.12.8", "osVersion": "iPhone OS 26.2 (23C55)", "deviceType": "iPhone14,5"}`
	for _, payload := range []string{
		`{"crashDiagnostics": [{}]}`,
		`{"crashDiagnostics": [{` + metaData + `}]}`,
		`{"hangDiagnostics": [{` + metaData + `, "callStackTree": {"callStacks": []}}]}`,
		`{"crashDiagnostics": [{` + metaData + `, "callStackTree": {"callStacks": [{"threadAttributed": true, "callStackRootFrames": []}]}}]}`,
		`{"crashDiagnostics": [{` + metaData + `, "callStackTree": {"callStacks": [{"callStackRootFrames": [{"offsetIntoBinaryTextSegment": 1}]}]}}]}`,
	} {
		if n := store.AddMetricKitDiagnosticPayload(payload, 0, crashReportTestEndMillis); n != 0 {
			t.Errorf("a report that says nothing was kept: %s", payload)
		}
	}
	if n := store.AddMetricKitDiagnosticPayload(`{"crashDiagnostics": [{}, {"diagnosticMetaData": {"signal": 6}}]}`, 0, crashReportTestEndMillis); n != 1 {
		t.Errorf("kept %d of the two reports, want the one that says something", n)
	}
}

// What is sent carries no user data: only the allowed fields, and none of the
// private things the payload held.
func TestCrashReportUploadCarriesNoUserData(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 1, 0), 0, crashReportTestEndMillis)
	sender := &crashReportTestSender{}
	session, sessionLock := true, &sync.Mutex{}
	vc := newCrashReportTestController(store, sender, &session, sessionLock)
	defer vc.Close()
	vc.Start()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
	vc.Send()
	waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.SendingCount == 0 && s.ReportCount == 0 })
	waitForCrashReportIdle(t, vc)
	reports := sender.reports()
	if len(reports) != 2 {
		t.Fatalf("%d reports sent, want 2", len(reports))
	}

	allowed := map[string]bool{
		"report_id": true, "platform": true, "source": true, "kind": true, "day": true,
		"app_version": true, "app_build": true, "os_version": true, "device_type": true,
		"architecture": true, "bundle_id": true, "exception_type": true, "exception_code": true,
		"signal": true, "exception_name": true, "exception_class": true, "termination_reason": true,
		"hang_duration": true, "call_stack_per_thread": true, "call_stacks": true, "truncated": true,
		"thread_attributed": true, "frames": true, "binary_name": true, "binary_uuid": true,
		"offset": true, "sample_count": true, "sub_frames": true,
	}
	var walk func(path string, value any)
	walk = func(path string, value any) {
		switch v := value.(type) {
		case map[string]any:
			for key, child := range v {
				if !allowed[key] {
					t.Errorf("sent a field not in the allow list: %s.%s", path, key)
				}
				walk(path+"."+key, child)
			}
		case []any:
			for i, child := range v {
				walk(fmt.Sprintf("%s[%d]", path, i), child)
			}
		}
	}
	for _, reportJson := range reports {
		var value any
		if err := json.Unmarshal(reportJson, &value); err != nil {
			t.Fatal(err)
		}
		walk("report", value)
		text := string(reportJson)
		for _, private := range []string{
			"jane", "example.com", "secret", "/Users", "/private", "Documents",
			"1A2B3C4D-5E6F-7081-92A3-B4C5D6E7F809", "1A2B3C4D5E6F708192A3B4C5D6E7F809",
			"4242", "4334493712", "6442450944", "\"CA\"", "regionFormat", "pid",
			"lowPower", "TestFlight", "10:59", "composedMessage", "virtualMemoryRegionInfo",
		} {
			if strings.Contains(text, private) {
				t.Errorf("the sent report holds %q: %s", private, text)
			}
		}
		var report crashReport
		json.Unmarshal(reportJson, &report)
		if report.Day != "2026-12-07" || report.Platform != EventPlatformIos || report.AppVersion != "2026.12.8" ||
			report.DeviceType != "iPhone14,5" || len(report.CallStacks) != 2 || report.CallStacks[0].Frames[0].BinaryName != "URnetwork" ||
			report.CallStacks[0].Frames[0].BinaryUuid != "3983C40F-EE4F-3AC1-B771-E83A79D9521E" {
			t.Errorf("the report lost what it is for: %s", reportJson)
		}
		if report.Kind == CrashReportKindCrash && (report.ExceptionName != "NSInvalidArgumentException" || report.Signal == nil || *report.Signal != 11) {
			t.Errorf("the crash lost its exception: %s", reportJson)
		}
	}
	if t.Failed() {
		return
	}

	// what the store keeps on the device is what is sent, nothing more
	store2 := newCrashReportTestStore(t, crashReportTestSettings(), clock)
	store2.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
	entries, err := os.ReadDir(store2.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(store2.dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"jane", "/private", "4242", "\"CA\"", "1A2B3C4D-5E6F"} {
			if strings.Contains(string(content), private) {
				t.Errorf("%s on the device holds %q", entry.Name(), private)
			}
		}
	}
}

// The upload tries each report UploadAttemptCount times; one refused for good
// is forgotten after one try, and one not sent waits for the next start, which
// sends it without asking again.
func TestCrashReportUploadRetries(t *testing.T) {
	transient := errors.New("connection reset")
	refused := &connect.HttpStatusError{StatusCode: http.StatusBadRequest, Status: "400 Bad Request"}
	session, sessionLock := true, &sync.Mutex{}

	t.Run("sent on the third attempt", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
		sender := &crashReportTestSender{answers: []error{transient, transient}}
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
		vc.Send()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.SendingCount == 0 && s.ReportCount == 0 })
		waitForCrashReportIdle(t, vc)
		if n := sender.count(); n != 3 {
			t.Fatalf("%d attempts, want 3", n)
		}
	})

	t.Run("refused", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		store := newCrashReportTestStore(t, crashReportTestSettings(), clock)
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
		sender := &crashReportTestSender{answers: []error{refused}}
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
		vc.Send()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.SendingCount == 0 && s.ReportCount == 0 })
		waitForCrashReportIdle(t, vc)
		if n := sender.count(); n != 1 {
			t.Fatalf("%d attempts at a refused report, want 1", n)
		}
		if files := crashReportFiles(t, store); len(files) != 0 {
			t.Fatalf("a refused report was kept: %v", files)
		}
	})

	t.Run("not sent, then sent at the next start", func(t *testing.T) {
		clock := &crashReportTestClock{now: crashReportTestNow}
		settings := crashReportTestSettings()
		store := newCrashReportTestStore(t, settings, clock)
		store.AddMetricKitDiagnosticPayload(crashReportTestPayload(1, 0, 0), 0, crashReportTestEndMillis)
		answers := []error{}
		for i := 0; i < settings.UploadAttemptCount; i += 1 {
			answers = append(answers, transient)
		}
		sender := &crashReportTestSender{answers: answers}
		vc := newCrashReportTestController(store, sender, &session, sessionLock)
		vc.Start()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.ShowPrompt })
		vc.Send()
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.SendingCount == 1 })
		waitForCrashReportIdle(t, vc)
		if n := sender.count(); n != settings.UploadAttemptCount {
			t.Fatalf("%d attempts, want %d", n, settings.UploadAttemptCount)
		}
		vc.Close()

		vc = newCrashReportTestController(store, sender, &session, sessionLock)
		defer vc.Close()
		vc.Start()
		waitForCrashReportIdle(t, vc)
		waitForCrashReportSnapshot(t, vc, func(s *CrashReportSnapshot) bool { return s.SendingCount == 0 && s.ReportCount == 0 })
		if snapshot := vc.GetSnapshot(); snapshot.ShowPrompt {
			t.Fatalf("asked again about a report the user agreed to send: %+v", snapshot)
		}
		if n := sender.count(); n != settings.UploadAttemptCount+1 {
			t.Fatalf("%d attempts, want %d", n, settings.UploadAttemptCount+1)
		}
	})
}

// A payload that is not one, or too large to read, keeps nothing and never
// panics.
func TestCrashReportBadPayloads(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	settings := crashReportTestSettings()
	settings.PayloadMaxByteCount = 1024
	store := newCrashReportTestStore(t, settings, clock)
	for _, payload := range []string{
		"", "null", "[]", "{", `{"crashDiagnostics": 5}`, `{"crashDiagnostics": [5, "x", null]}`,
		`{"crashDiagnostics": [{"callStackTree": {"callStacks": [{"callStackRootFrames": [{"offsetIntoBinaryTextSegment": "x"}]}]}}]}`,
		strings.Repeat(" ", 2048),
	} {
		store.AddMetricKitDiagnosticPayload(payload, 0, 0)
	}
	// a crash with no frames is still a crash
	if n := store.AddMetricKitDiagnosticPayload(`{"crashDiagnostics": [{"diagnosticMetaData": {"signal": 6}}]}`, 0, 0); n != 1 {
		t.Fatalf("kept %d, want 1", n)
	}
}
