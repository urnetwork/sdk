//go:build !ios_extension && !js

package sdk

// The sign-ins that go with an account, over a source a test answers for.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The connections of a person: each stands until a leave ends it. Used one act at a time.
type testAccountSignIns struct {
	// somebody else is signed in now
	away     bool
	standing []*sidecar.ConnectionDisconnectPlan
	plans    []*sidecar.PlanEndPlan
	// whose company doesn't end it
	refusing []sidecar.Id
	readErr  error
	leaveErr error
	// our servers refuse the deletion, and how often they were asked
	refuses    bool
	askedCount int
	// what each leave was told, "anyway" or ""
	leaves []string
	// run as a leave begins
	leaving func()
}

func (self *testAccountSignIns) current() bool { return !self.away }

func (self *testAccountSignIns) refused(ctx context.Context) bool {
	self.askedCount += 1
	return self.refuses
}

func (self *testAccountSignIns) leavePlan() (string, error) {
	if self.readErr != nil {
		return "", self.readErr
	}
	data, err := json.Marshal(&sidecar.ConnectionLeavePlan{Plans: self.plans, Connections: append([]*sidecar.ConnectionDisconnectPlan{}, self.standing...)})
	return string(data), err
}

func (self *testAccountSignIns) leave(planJson string, anyway bool) (string, error) {
	word := ""
	if anyway {
		word = "anyway"
	}
	self.leaves = append(self.leaves, word)
	if self.leaving != nil {
		self.leaving()
	}
	if self.leaveErr != nil {
		return "", self.leaveErr
	}
	plan := &sidecar.ConnectionLeavePlan{}
	if err := json.Unmarshal([]byte(planJson), plan); err != nil {
		return "", err
	}
	for _, connection := range self.standing {
		if !slices.Contains(plan.RepoIds(), connection.RepoId) {
			return "", errors.New("one more stands")
		}
	}
	self.plans = nil
	refused := false
	self.standing = slices.DeleteFunc(self.standing, func(connection *sidecar.ConnectionDisconnectPlan) bool {
		if slices.Contains(self.refusing, connection.RepoId) && !anyway {
			refused = true
			return false
		}
		return true
	})
	if refused {
		return `{"refusal": {"code": "not_revoked"}, "connections": []}`, nil
	}
	return `{"connections": []}`, nil
}

func testAccountSignIn(label string, account string, pages ...string) *sidecar.ConnectionDisconnectPlan {
	connection := &sidecar.ConnectionDisconnectPlan{RepoId: sidecar.NewId(), Label: label, Account: account}
	for _, page := range pages {
		connection.Pages = append(connection.Pages, &sidecar.ServiceRevocationPage{Url: page})
	}
	return connection
}

type testAccountSignInsCallback func(mayDelete bool)

func (self testAccountSignInsCallback) Result(mayDelete bool) {
	self(mayDelete)
}

// A question that is open over source, and the answers that its presses got.
type testAccountDeletion struct {
	*SidecarAccountSignInsViewController
	answers []bool
}

func openTestAccountDeletion(ctx context.Context, source *testAccountSignIns) *testAccountDeletion {
	self := &testAccountDeletion{SidecarAccountSignInsViewController: newSidecarAccountSignInsViewController(ctx, source, defaultSidecarViewSettings())}
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testAccountDeletion) press(anyway bool) {
	self.End(anyway, testAccountSignInsCallback(func(mayDelete bool) { self.answers = append(self.answers, mayDelete) }))
	sidecarViewSettle()
}

// What it says: the state, the names, and which of the two buttons work.
func (self *testAccountDeletion) says() []string {
	snapshot := self.GetSnapshot()
	said := []string{snapshot.StateId}
	for _, signIn := range snapshot.SignIns.getAll() {
		said = append(said, signIn.Name)
	}
	if snapshot.CanDelete {
		said = append(said, "+delete")
	}
	if snapshot.CanDeleteAnyway {
		said = append(said, "+anyway")
	}
	return said
}

func TestAccountSignInsGoBeforeTheAccount(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testAccountSignIns{
			standing: []*sidecar.ConnectionDisconnectPlan{testAccountSignIn("Calendar", "a@example.com", "http://plain.example", "https://revoke.example/apps")},
			plans:    []*sidecar.PlanEndPlan{{PlanId: "chatgpt", RepoId: sidecar.NewId(), Account: "b@example.com"}},
		}
		question := openTestAccountDeletion(ctx, source)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsListed, "Calendar", "ChatGPT", "+delete"})
		first := question.GetSnapshot().SignIns.Get(0)
		connect.AssertEqual(t, []string{first.Account, first.PageUrl}, []string{"a@example.com", "https://revoke.example/apps"})
		// nothing offered it, so it is a plain press
		question.press(true)
		connect.AssertEqual(t, source.leaves, []string{""})
		connect.AssertEqual(t, question.answers, []bool{true})
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsNone, "+delete"})
	})
}

func TestAccountStaysWhileASignInStands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		stays, goes := testAccountSignIn("Mail", ""), testAccountSignIn("Calendar", "")
		source := &testAccountSignIns{standing: []*sidecar.ConnectionDisconnectPlan{stays, goes}, refusing: []sidecar.Id{stays.RepoId}}
		question := openTestAccountDeletion(ctx, source)
		question.press(false)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsNotEnded, "Mail", "+delete", "+anyway"})
		question.press(false)
		connect.AssertEqual(t, question.answers, []bool{false, false})
		// offline: what was shown stays, and the person can still go on
		source.leaveErr, source.readErr = errors.New("offline"), errors.New("offline")
		question.press(false)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsNotEnded, "Mail", "+delete", "+anyway"})
		question.press(true)
		connect.AssertEqual(t, question.answers, []bool{false, false, false, true})
		connect.AssertEqual(t, source.leaves, []string{"", "", "", "anyway"})
	})
}

// Whoever can't delete their account keeps their sign-ins, by either button: the app asks for the deletion, whose answer
// says why. Once nothing refuses it any more, the same press ends them.
func TestAccountSignInsStayWhereTheDeletionIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		mail := testAccountSignIn("Mail", "")
		source := &testAccountSignIns{standing: []*sidecar.ConnectionDisconnectPlan{mail}, refuses: true}
		question := openTestAccountDeletion(ctx, source)
		connect.AssertEqual(t, source.askedCount, 0)
		question.press(false)
		connect.AssertEqual(t, []any{len(source.leaves), len(source.standing), source.askedCount}, []any{0, 1, 1})
		connect.AssertEqual(t, question.answers, []bool{true})
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsListed, "Mail", "+delete"})

		source.refuses, source.refusing = false, []sidecar.Id{mail.RepoId}
		question.press(false)
		source.refuses = true
		question.press(true)
		connect.AssertEqual(t, source.leaves, []string{""})
		connect.AssertEqual(t, question.answers, []bool{true, false, true})
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsNotEnded, "Mail", "+delete", "+anyway"})

		source.refuses, source.refusing = false, nil
		question.press(false)
		connect.AssertEqual(t, source.leaves, []string{"", ""})
		connect.AssertEqual(t, question.answers, []bool{true, false, true, true})
	})
}

// One that was made since is read before anything of it is ended, by either button.
func TestAccountSignInMadeSinceIsShownFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		mail := testAccountSignIn("Mail", "")
		source := &testAccountSignIns{standing: []*sidecar.ConnectionDisconnectPlan{mail}, refusing: []sidecar.Id{mail.RepoId}}
		question := openTestAccountDeletion(ctx, source)
		question.press(false)
		source.leaving = func() {
			source.leaving = nil
			source.standing = append(source.standing, testAccountSignIn("Files", ""))
		}
		question.press(true)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsListed, "Mail", "Files", "+delete"})
		connect.AssertEqual(t, question.answers, []bool{false, false})
	})
}

func TestAccountSignInsThatCantBeReadHoldTheDeletion(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testAccountSignIns{readErr: errors.New("no store")}
		question := openTestAccountDeletion(ctx, source)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsUnread, "+delete", "+anyway"})
		// read by the press, they are shown and not ended
		source.readErr = nil
		source.standing = []*sidecar.ConnectionDisconnectPlan{testAccountSignIn("Mail", "")}
		question.press(false)
		connect.AssertEqual(t, question.says(), []string{SidecarAccountSignInsListed, "Mail", "+delete"})
		connect.AssertEqual(t, question.answers, []bool{false})
		connect.AssertEqual(t, len(source.leaves), 0)

		source.standing = nil
		question.Refresh()
		sidecarViewSettle()
		question.press(false)
		connect.AssertEqual(t, question.answers, []bool{false, true})
		source.readErr = errors.New("no store")
		question.Refresh()
		sidecarViewSettle()
		question.press(true)
		connect.AssertEqual(t, question.answers, []bool{false, true, true})
	})
}

// Another person's sign-ins are nobody's to end from a question that was theirs.
func TestAccountSignInsStayOnceSomebodyElseIsSignedIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testAccountSignIns{standing: []*sidecar.ConnectionDisconnectPlan{testAccountSignIn("Mail", "")}}
		question := openTestAccountDeletion(ctx, source)
		source.away = true
		question.press(false)
		connect.AssertEqual(t, len(source.leaves), 0)
		connect.AssertEqual(t, question.GetSnapshot().SignIns.Len(), 0)
		for _, mayDelete := range question.answers {
			connect.AssertEqual(t, mayDelete, false)
		}
	})
}

func TestAccountSignInsAnswerThatIsNoneEndsNothing(t *testing.T) {
	for _, answer := range []string{"", "null", "{}", `{"connections": null}`, `{"refusal": {"code": "x"}, "connections": []}`} {
		if sidecarAccountSignInsEnded(answer) {
			t.Errorf("%q says that all ended", answer)
		}
	}
	if !sidecarAccountSignInsEnded(`{"connections": [], "links": []}`) {
		t.Error("a leave that ended all is not read as one")
	}
	if _, err := sidecarAccountSignInsReadOf(`{}`); err == nil {
		t.Error("a text without connections is read as none")
	}
}
