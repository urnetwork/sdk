//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The settings as a test says them, keeping what is written. Safe for concurrent use.
type testSettingsToConfirmSource struct {
	stateLock sync.Mutex
	review    sidecar.MemberSettingsReview
	writes    []string
	writeErr  error
	delay     time.Duration
	changed   func()
}

func (self *testSettingsToConfirmSource) set(change func(source *testSettingsToConfirmSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testSettingsToConfirmSource) read(ctx context.Context) (*sidecarSettingsToConfirmRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	review := self.review
	return &sidecarSettingsToConfirmRead{review: &review, deviceNames: map[string]string{testSettingsDevice.String(): "Old phone"}}, nil
}

func (self *testSettingsToConfirmSource) confirm(ctx context.Context, answers []sidecarSettingToConfirmAnswer) error {
	self.stateLock.Lock()
	review, delay := self.review, self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	still, isChanged := sidecarSettingAnswersOf(&review, answers)
	if isChanged {
		return errSidecarSettingsChanged
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.writeErr != nil {
		return self.writeErr
	}
	written := []string{}
	for _, answer := range still {
		written = append(written, answer.Name+" "+string(answer.Value))
	}
	self.writes = append(self.writes, strings.Join(written, ", "))
	left := []*sidecar.MemberHarnessConfigUnconfirmed{}
	for _, entry := range self.review.Unconfirmed {
		if !strings.Contains(strings.Join(written, ", ")+" ", entry.Name+" ") {
			left = append(left, entry)
		}
	}
	self.review.Unconfirmed = left
	return nil
}

func (self *testSettingsToConfirmSource) listen(changed func()) Sub {
	self.set(func(source *testSettingsToConfirmSource) { source.changed = changed })
	return newSub(func() {})
}

var testSettingsDevice = sidecar.NewId()

func testSettingToConfirm(name string, value string, reason sidecar.MemberSettingReason) *sidecar.MemberHarnessConfigUnconfirmed {
	entry := &sidecar.MemberHarnessConfigUnconfirmed{Name: name, SidecarId: &testSettingsDevice, TimeMillis: 7, Reason: reason}
	if value != "" {
		entry.Value = json.RawMessage(value)
	}
	return entry
}

type testSettingsToConfirmListener func()

func (self testSettingsToConfirmListener) SettingsToConfirmChanged() {
	self()
}

type testSettingsToConfirmScreen struct {
	*SidecarSettingsToConfirmViewController
	t      *testing.T
	source *testSettingsToConfirmSource
	app    *sidecarTestApp[SidecarSettingsToConfirmSnapshot]
}

func openTestSettingsToConfirm(t *testing.T, ownerCtx context.Context, waiting ...*sidecar.MemberHarnessConfigUnconfirmed) *testSettingsToConfirmScreen {
	source := &testSettingsToConfirmSource{review: sidecar.MemberSettingsReview{Unconfirmed: waiting}}
	self := &testSettingsToConfirmScreen{
		SidecarSettingsToConfirmViewController: newSidecarSettingsToConfirmViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarViewSettings()),
		t:                                      t,
		source:                                 source,
	}
	self.app = &sidecarTestApp[SidecarSettingsToConfirmSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarSettingsToConfirmSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarSettingsToConfirmSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testSettingsToConfirmListener(self.app.changed))
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked to write writes and the settings are shown, "<key>=<choice>" each.
func (self *testSettingsToConfirmScreen) shows(settings string, writes ...string) *SidecarSettingsToConfirmSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	snapshot, _ := self.app.lastSnapshot()
	shown := []string{}
	for _, row := range snapshot.Settings.getAll() {
		shown = append(shown, row.Setting.Key+"="+row.Choice)
	}
	if text := strings.Join(shown, ", "); text != settings {
		self.t.Fatalf("it shows %q, not %q", text, settings)
	}
	written := []string{}
	self.source.set(func(source *testSettingsToConfirmSource) { written, source.writes = source.writes, nil })
	if fmt.Sprint(written) != fmt.Sprint(writes) {
		self.t.Fatalf("it wrote %q, not %q", written, writes)
	}
	return snapshot
}

// What is shown is written in one write and once, as it was shown, and only for the revision that the person saw.
func TestSidecarSettingsToConfirmAreKeptAsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		allow := testSettingToConfirm("models.allow", `["small"]`, sidecar.MemberSettingUnread)
		allow.Ask, allow.SidecarId = true, nil
		screen := openTestSettingsToConfirm(t, ownerCtx, testSettingToConfirm("approvals", `{"mode":"ask"}`, sidecar.MemberSettingReset), allow)
		screen.source.set(func(source *testSettingsToConfirmSource) { source.delay = time.Second })
		snapshot := screen.shows("approvals=keep, models.allow=keep")
		if !snapshot.CanConfirm || snapshot.ChosenCount != 2 || !snapshot.ModelsWait || !snapshot.RemoteModelsWait || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("%+v", *snapshot)
		}
		if approvals := snapshot.Settings.Get(0).Setting; approvals.Value.Kind != SidecarSettingValueWord || approvals.Value.Text != "ask" ||
			approvals.DeviceName != "Old phone" || approvals.TimeMillis != 7 || approvals.Theirs != nil || approvals.Waits {
			t.Fatalf("%+v of %+v", *approvals, *approvals.Value)
		}
		screen.Confirm("another")
		screen.shows("approvals=keep, models.allow=keep")
		screen.Confirm(snapshot.Revision)
		screen.Confirm(snapshot.Revision)
		time.Sleep(time.Second / 2)
		screen.Choose("approvals", SidecarSettingChoiceNone)
		if saving := screen.app.read(); !saving.IsSaving || saving.CanConfirm || saving.ChosenCount != 2 {
			t.Fatalf("while it is saved: %+v", *saving)
		}
		snapshot = screen.shows("", `approvals {"mode":"ask"}, models.allow ["small"]`)
		if snapshot.Read.State != SidecarReadEmpty || snapshot.ModelsWait || snapshot.IsSaving || snapshot.Revision != "" || snapshot.CanConfirm {
			t.Fatalf("answered: %+v", *snapshot)
		}
	})
}

// Of an unclear setting neither value is chosen for the person, and it stays open while they choose none.
func TestSidecarSettingsToConfirmLeaveAnUnclearOneOpen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		egress := testSettingToConfirm("models.egress", `{"default":"device"}`, sidecar.MemberSettingUnclear)
		egress.Theirs, egress.Ask = json.RawMessage(`{"default":"exit:de"}`), true
		screen := openTestSettingsToConfirm(t, ownerCtx, egress, testSettingToConfirm("models.mcp_mail", `false`, sidecar.MemberSettingWritten))
		snapshot := screen.shows("models.egress=, models.mcp_mail=keep")
		row := snapshot.Settings.Get(0)
		if !row.CanChooseTheirs || snapshot.Settings.Get(1).CanChooseTheirs || snapshot.ModelsWait || !snapshot.RemoteModelsWait || snapshot.ChosenCount != 1 ||
			row.Setting.Theirs.Fields.Get(0).Value != "exit:de" || row.Setting.Value.Fields.Get(0).Name != "default" {
			t.Fatalf("%+v of %+v", *row, *snapshot)
		}
		// theirs is a choice of the unclear one alone
		screen.Choose("models.mcp_mail", SidecarSettingChoiceTheirs)
		screen.Choose("models.mcp_mail", "yes")
		screen.Choose("models.mcp_mail", SidecarSettingChoiceNone)
		if snapshot = screen.shows("models.egress=, models.mcp_mail="); snapshot.CanConfirm {
			t.Fatal("nothing is chosen, and it can be confirmed")
		}
		screen.Choose("models.mcp_mail", SidecarSettingChoiceKeep)
		screen.Confirm(screen.shows("models.egress=, models.mcp_mail=keep").Revision)
		screen.shows("models.egress=", `models.mcp_mail false`)
		screen.Choose("models.egress", SidecarSettingChoiceTheirs)
		screen.Confirm(screen.shows("models.egress=theirs").Revision)
		screen.shows("", `models.egress {"default":"exit:de"}`)
	})
}

// A setting that waits otherwise than it was shown isn't written, nor is any beside it, and a choice holds for what was
// shown alone.
func TestSidecarSettingsToConfirmAreNotWrittenOverAnother(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestSettingsToConfirm(t, ownerCtx, testSettingToConfirm("models.allow", `["small"]`, sidecar.MemberSettingWritten),
			testSettingToConfirm("models.mcp_mail", `false`, sidecar.MemberSettingWritten))
		snapshot := screen.shows("models.allow=keep, models.mcp_mail=keep")
		screen.source.set(func(source *testSettingsToConfirmSource) {
			source.review.Unconfirmed = []*sidecar.MemberHarnessConfigUnconfirmed{testSettingToConfirm("models.allow", `["large"]`, sidecar.MemberSettingUnclear),
				testSettingToConfirm("models.mcp_mail", `false`, sidecar.MemberSettingWritten)}
		})
		screen.Confirm(snapshot.Revision)
		if snapshot = screen.shows("models.allow=, models.mcp_mail=keep"); snapshot.FailedReason != SidecarSettingsToConfirmChanged {
			t.Fatalf("it failed as %q", snapshot.FailedReason)
		}
		for reason, err := range map[string]error{
			SidecarSaveNoKey:                errSidecarPresenceNoSigner,
			SidecarSaveNotConfirmed:         sidecar.ErrSidecarActPresence,
			SidecarSettingsToConfirmOffline: errSidecarRemoteOffline,
			SidecarSettingsToConfirmFailed:  errors.New("another"),
		} {
			screen.source.set(func(source *testSettingsToConfirmSource) { source.writeErr = err })
			screen.Confirm(snapshot.Revision)
			if snapshot = screen.shows("models.allow=, models.mcp_mail=keep"); snapshot.FailedReason != reason || !snapshot.CanConfirm {
				t.Fatalf("%v is told as %+v", err, *snapshot)
			}
		}
	})
}

// What went out of use is told and waits for nothing.
func TestSidecarSettingsNotUsedAreOnlyTold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestSettingsToConfirm(t, ownerCtx)
		if state := screen.shows("").Read.State; state != SidecarReadEmpty {
			t.Fatalf("with nothing it is %q", state)
		}
		screen.source.set(func(source *testSettingsToConfirmSource) {
			source.review.NotUsed = []*sidecar.MemberSettingNotUsed{{Name: "models.default", Value: json.RawMessage(`"small"`), SidecarId: testSettingsDevice, TimeMillis: 3}}
		})
		screen.Retry()
		snapshot := screen.shows("")
		if snapshot.Read.State != SidecarReadContent || snapshot.CanConfirm || snapshot.ModelsWait || snapshot.NotUsed.Len() != 1 {
			t.Fatalf("%+v", *snapshot)
		}
		if row := snapshot.NotUsed.Get(0); row.Key != "models.default" || row.Value.Text != "small" || row.DeviceName != "Old phone" || row.TimeMillis != 3 {
			t.Fatalf("%+v", *row)
		}
	})
}

// The harness of a run that waits for settings, telling in which order it is asked.
type testSettingsRunHarness struct {
	sidecarRunHarness
	calls      []string
	confirmErr error
}

func (self *testSettingsRunHarness) confirmSettings(ctx context.Context, shown []*sidecar.MemberHarnessConfigUnconfirmed) error {
	for _, entry := range shown {
		self.calls = append(self.calls, "confirm "+entry.Name+" "+string(entry.Value))
	}
	return self.confirmErr
}

func (self *testSettingsRunHarness) answerRequest(response *sidecar.HarnessUiResponse) error {
	if response.Cancelled {
		self.calls = append(self.calls, "cancel")
	} else {
		self.calls = append(self.calls, "answer "+*response.Value)
	}
	return nil
}

// A run is told that its settings are confirmed only once they are. Stop and Cancel save nothing.
func TestSidecarRunSettingsAreKeptBeforeTheRunGoesOn(t *testing.T) {
	setting := testSettingToConfirm("models.tee_only", `true`, sidecar.MemberSettingWritten)
	asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{Id: "a", Method: sidecar.HarnessUiSelect, Title: "Confirm your model settings",
		Options: []string{sidecar.HarnessSettingsConfirmed, sidecar.HarnessSettingsStop}, Purpose: sidecar.HarnessUiPurposeSettings,
		Facts: &sidecar.HarnessUiFacts{Settings: []*sidecar.MemberHarnessConfigUnconfirmed{setting}, SettingsDevice: &testSettingsDevice}})
	if asked == nil || asked.purpose != SidecarRunPurposeSettings || asked.options[0].Choice != SidecarRunChoiceConfirmSettings || asked.options[1].Choice != SidecarRunChoiceStop {
		t.Fatalf("it is asked as %+v", asked)
	}
	for _, test := range []struct {
		option     string
		confirmErr error
		calls      string
		reason     string
	}{
		{option: sidecar.HarnessSettingsConfirmed, calls: "confirm models.tee_only true, answer confirmed"},
		{option: sidecar.HarnessSettingsStop, calls: "answer stop"},
		{calls: "cancel"},
		{option: sidecar.HarnessSettingsConfirmed, confirmErr: errSidecarPresenceNoSigner, calls: "confirm models.tee_only true", reason: SidecarSaveNoKey},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			harness := &testSettingsRunHarness{confirmErr: test.confirmErr}
			answers := &sidecarRunRequestsHarnessSource{harness: func() (sidecarRunHarness, error) { return harness, nil }}
			screen := openTestRunRequests(t, ownerCtx, asked)
			sidecarViewSettle()
			request := screen.app.read().Requests.Get(0)
			if request.Untrusted || request.Settings.Len() != 1 || request.Settings.Get(0).Value.Kind != SidecarSettingValueOn || request.Settings.Get(0).DeviceId != testSettingsDevice.String() {
				t.Fatalf("it is shown as %+v", *request)
			}
			screen.SidecarRunRequestsViewController.source = &testSettingsRunSource{testRunRequestsSource: screen.source, answers: answers}
			if test.option == "" {
				screen.Cancel("a")
			} else {
				screen.Choose("a", test.option)
			}
			sidecarViewSettle()
			if calls := strings.Join(harness.calls, ", "); calls != test.calls {
				t.Fatalf("%q: %q, not %q", test.option, calls, test.calls)
			}
			requests := screen.app.read().Requests
			if (requests.Len() == 1) != (test.reason != "") || requests.Len() == 1 && requests.Get(0).FailedReason != test.reason {
				t.Fatalf("%q leaves %d requests", test.option, requests.Len())
			}
		})
	}
}

// A test's requests, answered through the harness.
type testSettingsRunSource struct {
	*testRunRequestsSource
	answers *sidecarRunRequestsHarnessSource
}

func (self *testSettingsRunSource) answer(ctx context.Context, id string, answer *sidecarRunRequestAnswer) error {
	return self.answers.answer(ctx, id, answer)
}

// A value that went through an event is the same one, however it is written.
func TestSidecarSettingAnswersAreOfWhatStillWaits(t *testing.T) {
	review := &sidecar.MemberSettingsReview{Unconfirmed: []*sidecar.MemberHarnessConfigUnconfirmed{
		testSettingToConfirm("models.allow", "[ \"a<b\" ]", sidecar.MemberSettingWritten),
		testSettingToConfirm("models.tee_only", "true", sidecar.MemberSettingWritten),
		testSettingToConfirm("models.residency", "", sidecar.MemberSettingUnread),
	}}
	answers := []sidecarSettingToConfirmAnswer{}
	for name, value := range map[string]string{"models.allow": `["a\u003cb"]`, "models.tee_only": "false", "models.residency": "", "models.tiers": `["tee"]`} {
		answers = append(answers, sidecarSettingToConfirmAnswer{shown: testSettingToConfirm(name, value, sidecar.MemberSettingWritten)})
	}
	still, isChanged := sidecarSettingAnswersOf(review, answers)
	written := map[string]string{}
	for _, answer := range still {
		written[answer.Name] = string(answer.Value)
	}
	if !isChanged || fmt.Sprint(written) != "map[models.allow:[ \"a<b\" ] models.residency:]" {
		t.Fatalf("changed %t, written %v", isChanged, written)
	}
}
