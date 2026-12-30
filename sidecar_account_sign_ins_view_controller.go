//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_account_sign_ins_view_controller.go -- the sign-ins at other companies that go
// with the account (DESIGN 7.5's "Delete my account", DESIGN-COMPUTE §25.7's Leave).
// Their credentials are on the person's own devices alone, so no server can end one and
// nothing can once the account is gone. The question before the deletion lists them, and
// the app ends them by the person's own Leave before it asks for the deletion. Before that
// it asks our servers whether they refuse the deletion, as they do for the last Owner of a
// Team: then none ends. One that its company did not end is named, and the deletion waits
// until the person tries again or goes on without it. A browser ends what it holds a copy
// of; the others it names, as a device does.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// StateId.
const (
	// they are being read, and the question's delete button waits
	SidecarAccountSignInsReading = "reading"
	// there is none: nothing to say
	SidecarAccountSignInsNone = "none"
	// deleting the account ends these first
	SidecarAccountSignInsListed = "listed"
	// they are being ended, by the person's press
	SidecarAccountSignInsEnding = "ending"
	// the person asked for it, and these still stand
	SidecarAccountSignInsNotEnded = "not_ended"
	// they couldn't be read, so nobody can say what would be left standing
	SidecarAccountSignInsUnread = "unread"
)

var errSidecarAccountSignInsPlan = errors.New("the plan of a leave names no connections")

type SidecarAccountSignInsListener interface {
	AccountSignInsChanged()
}

// Whether the account may be deleted now: only then does the app ask for the deletion.
type SidecarAccountSignInsCallback interface {
	Result(mayDelete bool)
}

// One sign-in that the deletion ends.
type SidecarAccountSignIn struct {
	RepoId string `json:"repo_id"`
	// the connection's name, or the company of a plan's login
	Name string `json:"name"`
	// whose sign-in it is there, "" where it isn't known
	Account string `json:"account"`
	// where the person removes the access themselves, as the company ends no single sign-in: an https address, "" for none
	PageUrl string `json:"page_url"`
}

type SidecarAccountSignInList struct {
	exportedList[*SidecarAccountSignIn]
}

// What the question before the deletion says of them. Immutable.
type SidecarAccountSignInsSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarAccountSignIns* value
	StateId string `json:"state_id"`
	// empty while they are read, where there is none and where they couldn't be read
	SignIns *SidecarAccountSignInList `json:"sign_ins"`
	// the question's delete button works: End(false) and, once it says so, the deletion
	CanDelete bool `json:"can_delete"`
	// offer "Delete anyway" beside it: End(true)
	CanDeleteAnyway bool `json:"can_delete_anyway"`
	// for a page, which takes no callback: what EndAll answered last, and how many times it did. The page asks for the
	// deletion once for each answer after its own press that says so, and at no other time
	MayDelete     bool  `json:"may_delete"`
	AnsweredCount int64 `json:"answered_count"`
}

// What stands now, as LeavePlan said it: planJson is what a Leave takes.
type sidecarAccountSignInsRead struct {
	planJson string
	signIns  []SidecarAccountSignIn
}

// The person's connections. Safe for concurrent use.
type sidecarAccountSignInsSource interface {
	sidecarViewMember
	// whether our servers refuse the deletion now, or can't be asked. The app's next request for it answers that, and
	// deletes nothing
	refused(ctx context.Context) bool
	leavePlan() (string, error)
	leave(planJson string, anyway bool) (string, error)
}

// The snapshot's state. Immutable.
type sidecarAccountSignInsState struct {
	stateId string
	read    sidecarAccountSignInsRead
	// see SidecarAccountSignInsSnapshot
	mayDelete     bool
	answeredCount int64
}

// The sign-ins that go with the account. Its methods return at once and are safe for concurrent use.
type SidecarAccountSignInsViewController struct {
	*sidecarView[sidecarAccountSignInsState]
	source sidecarAccountSignInsSource
	reads  sidecarViewAsks
	sends  sidecarViewSends
}

func newSidecarAccountSignInsViewController(ownerCtx context.Context, source sidecarAccountSignInsSource, settings *sidecarViewSettings) *SidecarAccountSignInsViewController {
	self := &SidecarAccountSignInsViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarAccountSignInsState{stateId: SidecarAccountSignInsReading}, sidecarViewHooks[sidecarAccountSignInsState]{
		member: source,
		left: func(state *sidecarAccountSignInsState) {
			state.shows(SidecarAccountSignInsUnread, sidecarAccountSignInsRead{})
			state.mayDelete = false
		},
		start: func() { self.ask(nil) },
	})
	return self
}

func (self *SidecarAccountSignInsViewController) AddListener(listener SidecarAccountSignInsListener) Sub {
	return self.listen(listener.AccountSignInsChanged)
}

// Reads them again: the question opens once more.
func (self *SidecarAccountSignInsViewController) Refresh() {
	self.do(func() {
		if self.current().stateId != SidecarAccountSignInsEnding {
			self.ask(nil)
		}
	})
}

// Ends the sign-ins that the question lists, as the person pressed Delete, and answers whether the account may be deleted
// now: none stands, or the person goes on without them (anyway, which counts only where CanDeleteAnyway offers it). One
// that was not on the list ends nothing and is shown first, whatever the person pressed. Where the deletion is refused
// anyhow, or can't be asked for, none is ended and the answer is true: the deletion that the app then asks for says why the
// account stays. The callback comes at most once, and never after a Stop or a Close: nothing is deleted without it.
func (self *SidecarAccountSignInsViewController) End(anyway bool, callback SidecarAccountSignInsCallback) {
	answer := func(mayDelete bool) {
		if callback != nil {
			callback.Result(mayDelete)
		}
	}
	self.do(func() {
		state := self.current()
		anyway := anyway && state.offersAnyway()
		switch state.stateId {
		case SidecarAccountSignInsNone:
			answer(true)
		case SidecarAccountSignInsUnread:
			if anyway {
				answer(true)
				return
			}
			// what is read now was never shown, so it is shown before it is ended
			self.ask(answer)
		case SidecarAccountSignInsListed, SidecarAccountSignInsNotEnded:
			self.end(state.stateId, state.read, anyway, answer)
		default:
			answer(false)
		}
	})
}

// End for a page, which reads the answer in the snapshot: MayDelete, new with each AnsweredCount.
func (self *SidecarAccountSignInsViewController) EndAll(anyway bool) {
	self.End(anyway, sidecarAccountSignInsAnswer(func(mayDelete bool) {
		self.change(func(state *sidecarAccountSignInsState) {
			state.mayDelete = mayDelete
			state.answeredCount += 1
		})
	}))
}

type sidecarAccountSignInsAnswer func(mayDelete bool)

func (self sidecarAccountSignInsAnswer) Result(mayDelete bool) {
	self(mayDelete)
}

// Reads what stands. answer is told whether there is none, nil for nobody.
func (self *SidecarAccountSignInsViewController) ask(answer func(mayDelete bool)) {
	if answer == nil {
		answer = func(mayDelete bool) {}
	}
	self.show(SidecarAccountSignInsReading, sidecarAccountSignInsRead{})
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (sidecarAccountSignInsRead, error) {
		return self.standing()
	}, func(read sidecarAccountSignInsRead, err error) {
		stateId := SidecarAccountSignInsListed
		switch {
		case err != nil:
			stateId = SidecarAccountSignInsUnread
		case len(read.signIns) == 0:
			stateId = SidecarAccountSignInsNone
		}
		self.show(stateId, read)
		answer(stateId == SidecarAccountSignInsNone)
	})
}

// Ends shown, the sign-ins that stood as shownId.
func (self *SidecarAccountSignInsViewController) end(shownId string, shown sidecarAccountSignInsRead, anyway bool, answer func(mayDelete bool)) {
	self.show(SidecarAccountSignInsEnding, shown)
	type ended struct {
		stateId string
		read    sidecarAccountSignInsRead
		refused bool
	}
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (ended, error) {
		if self.source.refused(ctx) {
			return ended{stateId: shownId, read: shown, refused: true}, nil
		}
		answerJson, err := self.source.leave(shown.planJson, anyway)
		if err == nil && sidecarAccountSignInsEnded(answerJson) {
			return ended{stateId: SidecarAccountSignInsNone}, nil
		}
		left, err := self.standing()
		switch {
		case err != nil:
			// as far as anybody knows they all stand
			return ended{stateId: SidecarAccountSignInsNotEnded, read: shown}, nil
		case len(left.signIns) == 0:
			return ended{stateId: SidecarAccountSignInsNone}, nil
		case !shown.holds(left):
			// one made since refuses the whole act: the person reads the list again
			return ended{stateId: SidecarAccountSignInsListed, read: left}, nil
		}
		return ended{stateId: SidecarAccountSignInsNotEnded, read: left}, nil
	}, func(now ended, err error) {
		if err != nil {
			// somebody else is signed in here now: nothing was ended, and their account is not this question's
			self.show(SidecarAccountSignInsUnread, sidecarAccountSignInsRead{})
			answer(false)
			return
		}
		self.show(now.stateId, now.read)
		answer(now.refused || now.stateId == SidecarAccountSignInsNone || anyway && now.stateId == SidecarAccountSignInsNotEnded)
	})
}

func (self *SidecarAccountSignInsViewController) show(stateId string, read sidecarAccountSignInsRead) {
	self.change(func(state *sidecarAccountSignInsState) {
		state.shows(stateId, read)
	})
}

func (self *sidecarAccountSignInsState) shows(stateId string, read sidecarAccountSignInsRead) {
	self.stateId, self.read = stateId, read
}

func (self *SidecarAccountSignInsViewController) standing() (sidecarAccountSignInsRead, error) {
	planJson, err := self.source.leavePlan()
	if err != nil {
		return sidecarAccountSignInsRead{}, err
	}
	return sidecarAccountSignInsReadOf(planJson)
}

func (self *SidecarAccountSignInsViewController) GetSnapshot() *SidecarAccountSignInsSnapshot {
	state, version, _ := self.since(0)
	signIns := &SidecarAccountSignInList{exportedList: *newExportedList[*SidecarAccountSignIn]()}
	for _, signIn := range state.read.signIns {
		signIns.addAll(&signIn)
	}
	return &SidecarAccountSignInsSnapshot{
		Version:         version,
		StateId:         state.stateId,
		SignIns:         signIns,
		CanDelete:       state.stateId != SidecarAccountSignInsReading && state.stateId != SidecarAccountSignInsEnding,
		CanDeleteAnyway: state.offersAnyway(),
		MayDelete:       state.mayDelete,
		AnsweredCount:   state.answeredCount,
	}
}

func (self *sidecarAccountSignInsState) offersAnyway() bool {
	return self.stateId == SidecarAccountSignInsNotEnded || self.stateId == SidecarAccountSignInsUnread
}

// Whether each of other was shown too.
func (self sidecarAccountSignInsRead) holds(other sidecarAccountSignInsRead) bool {
	return !slices.ContainsFunc(other.signIns, func(signIn SidecarAccountSignIn) bool {
		return !slices.ContainsFunc(self.signIns, func(shown SidecarAccountSignIn) bool { return shown.RepoId == signIn.RepoId })
	})
}

// The sign-ins of a LeavePlan, the connections before the plans' logins.
func sidecarAccountSignInsReadOf(planJson string) (sidecarAccountSignInsRead, error) {
	plan := &sidecar.ConnectionLeavePlan{}
	if err := json.Unmarshal([]byte(planJson), plan); err != nil {
		return sidecarAccountSignInsRead{}, err
	}
	if plan.Connections == nil {
		return sidecarAccountSignInsRead{}, errSidecarAccountSignInsPlan
	}
	read := sidecarAccountSignInsRead{planJson: planJson}
	for _, connection := range plan.Connections {
		signIn := SidecarAccountSignIn{
			RepoId: connection.RepoId.String(), Name: sidecarShownText(connection.Label), Account: sidecarShownText(connection.Account),
		}
		for _, page := range connection.Pages {
			if signIn.PageUrl == "" && strings.HasPrefix(page.Url, "https://") {
				signIn.PageUrl = page.Url
			}
		}
		read.signIns = append(read.signIns, signIn)
	}
	for _, plan := range plan.Plans {
		read.signIns = append(read.signIns, SidecarAccountSignIn{
			RepoId: plan.RepoId.String(), Name: sidecarModelProviderName(plan.PlanId), Account: sidecarShownText(plan.Account),
		})
	}
	return read, nil
}

// Whether a Leave's answer says that it ended all it listed. A text that is no such answer never does.
func sidecarAccountSignInsEnded(answerJson string) bool {
	var answer struct {
		Refusal     json.RawMessage `json:"refusal"`
		Connections json.RawMessage `json:"connections"`
	}
	if err := json.Unmarshal([]byte(answerJson), &answer); err != nil {
		return false
	}
	stands := func(raw json.RawMessage) bool { return len(raw) != 0 && string(raw) != "null" }
	return !stands(answer.Refusal) && stands(answer.Connections)
}
