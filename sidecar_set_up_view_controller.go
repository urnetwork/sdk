//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_set_up_view_controller.go -- the first run of Burner, Bot and Storage:
// this device starts the person's network, with a recovery code they wrote down
// first (INTEGRATION.md START-1; sidecar_network_start.go).
//
//   - Nothing happens before "I wrote them down", or "Later", and the presence check
//     between that press and WroteDown or Later: a person who leaves before it
//     changed nothing. The app makes the check, with the device's own lock, and the
//     browser with WebAuthn: no presence key counts before a network has a record, so
//     the core has none to ask.
//   - On the free plan the network's store is this device's own (OwnStore). It is
//     lost with the device, whatever the person wrote down, so "Set up" shows no
//     words and the app checks before it that the person is there. Where the host
//     takes an export back (sidecar_storage_restore_view_controller.go), it offers a
//     code afterwards: with an export the person saved, that brings the store back.
//   - Then the device asks for its network's first record, waits until a log
//     stands, and binds the code, in one pass. The page never says that the code is
//     on before the core read it back from the log.
//   - One device's record wins. The other is told which device was first, by the
//     name the server has for it, and waits to be let in. The code it showed then
//     counts for nothing, and the page says so.
//   - The words are given to the page by Words alone, while it shows them: no
//     snapshot, log or error has them, and they are cleared once they are on, are
//     given up or the page closes.
//   - A pass that was cut goes on by itself, in the core. A page opened meanwhile
//     follows it. Its words are gone, so it ends without a code, and CreateCode
//     shows new ones.
//   - A device that is set up already and has no code opens at its words. One with a
//     code that counts opens at that, and CreateCode makes a new one, which replaces
//     it only once it counts itself. A code that waits for an admin's approval is
//     none that counts: the page opens at that, and says which one does until then.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/glog"
	"github.com/urnetwork/sidecar"
)

// Where the page is (SidecarSetUpSnapshot.StateId).
const (
	// reading whether this person may set up; Offline says that it waits for a connection
	SidecarSetUpReading = "reading"
	// what is set up here, and "Set up"
	SidecarSetUpIntro = "intro"
	// a Team whose Owner has to do it
	SidecarSetUpOwnerFirst = "owner_first"
	// the 12 words, of Words
	SidecarSetUpWords = "words"
	// the record is on its way, or the code
	SidecarSetUpWorking = "working"
	// another device was first: StarterName
	SidecarSetUpOtherFirst = "other_first"
	// it is set up: CodeId says whether the code counts
	SidecarSetUpDone = "done"
)

// Whether the code the page showed counts (SidecarSetUpSnapshot.CodeId).
const (
	// the person chose "Later"
	SidecarSetUpCodeNone = "none"
	SidecarSetUpCodeOn   = "on"
	SidecarSetUpCodeOff  = "off"
	// signed, and not in the log yet: the words stay on the page until it is known
	SidecarSetUpCodeUnknown = "unknown"
	// an Owner or admin has to approve it first. With Replaces the older code counts until then. A page that opens at it
	// is of a code made earlier, and CreateCode makes one in its place
	SidecarSetUpCodeApproval = "approval"
)

// Why a press changed nothing (SidecarSetUpSnapshot.ErrorId).
const (
	SidecarSetUpErrorPresence = "presence"
	// this computer has no way to ask for its unlock, so the network is started and the code is off
	SidecarSetUpErrorNoUnlock = "no_unlock"
	SidecarSetUpErrorOffline  = "offline"
	// a new sign-in is needed
	SidecarSetUpErrorSignIn = "sign_in"
	// a URnetwork app or browser extension on this computer keeps the account's sign-in where other programs read it: the
	// person updates it, and then this works
	SidecarSetUpErrorHostStore = "host_store"
	SidecarSetUpErrorFailed    = "failed"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarSetUpViewListener interface {
	SetUpChanged()
}

// The page as it is now.
type SidecarSetUpSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarSetUp* state, code and error, each "" where none applies
	StateId string `json:"state_id"`
	CodeId  string `json:"code_id"`
	ErrorId string `json:"error_id"`
	// with SidecarSetUpErrorFailed: the limit that refused this device, to be shown in place of ErrorId; nil for none
	Limit *SidecarLimitText `json:"limit"`
	// the phone has no network, or the server didn't answer: it goes on by itself
	Offline bool `json:"offline"`
	// the words are to be drawn: ask Words
	HasWords bool `json:"has_words"`
	// this device is set up already, and the page is its code's
	CodeOnly bool `json:"code_only"`
	// another code counts already, and does until the one shown here counts
	Replaces bool `json:"replaces"`
	// when the code that counts was made, in ms since the epoch, where the page opened on one; 0 where that isn't known
	CodeMadeMs int64 `json:"code_made_ms"`
	// offer CreateCode
	CanCreateCode bool `json:"can_create_code"`
	// the network's store is this device's own, which nothing brings back: check that the person is there before SetUp,
	// which shows no words
	OwnStore bool `json:"own_store"`
	// the device that was first, as the server has it; "" while that isn't known
	StarterName      string `json:"starter_name"`
	StarterSidecarId string `json:"starter_sidecar_id"`
}

// What the page opens on.
type sidecarSetUpOpening struct {
	// this device stands in its network already: whether a code counts, "" before it does
	code string
	// a code counts, also while another waits for approval, and when it was made, 0 where that isn't known
	counts bool
	madeMs int64
	// this person may start the network
	may      bool
	ownStore bool
}

// What a started network says of its start.
type sidecarSetUpStarted struct {
	// another device started it
	other     bool
	starterId string
	name      string
	ownStore  bool
	// an export and a code bring that store back here
	restores bool
}

// Where the page's calls go. Safe for concurrent use.
type sidecarSetUpSource interface {
	// a SidecarNetworkStart* value
	start() string
	opening(ctx context.Context) (*sidecarSetUpOpening, error)
	// words are the code that bindCode is given next, "" for none
	startNetwork(ctx context.Context, words string) error
	// waits until a log stands: for this device's own, until it stands in it
	awaitStarted(ctx context.Context) (*sidecarSetUpStarted, error)
	// the starting device's name, as the server has it
	starterName(ctx context.Context, sidecarId string) (string, error)
	newWords() ([]string, error)
	// binds the code of words and answers a SidecarSetUpCode* value, read back from the log, with why it is off where
	// the page can say more than that
	bindCode(ctx context.Context, words string) (string, error)
	// waits until the log says whether the code of words counts
	awaitCode(ctx context.Context, words string) (string, error)
	askLog()
	// says that a set-up of this page is at work, until done
	atWork() (done func())
}

type sidecarSetUpState struct {
	step    string
	code    string
	failure string
	// the limit that the last press met, nil for none
	limit *SidecarLimitText

	offline bool
	// the last ask got no answer
	unanswered bool

	words    *sidecarTeamSecret
	codeOnly bool
	ownStore bool
	restores bool
	// a code counts that this page didn't make
	otherCode bool
	// the device was set up before the page opened, so the page is about its code
	stood bool
	// the page opened at a code that waits for approval, and made none since
	foundWaiting bool
	// when the code that the page opened on was made, 0 where that isn't known
	codeMadeMs int64
	started    sidecarSetUpStarted
}

// The controller. Safe for concurrent use.
type SidecarSetUpViewController struct {
	*sidecarView[sidecarSetUpState]
	source sidecarSetUpSource

	// the goroutine's own
	reads      sidecarViewAsks
	names      sidecarViewAsks
	codes      sidecarViewAsks
	askAgainIn time.Duration
	sends      sidecarViewSends
	// since the first set-up that the page began and until it closes, nil before
	closes func()
}

// How long after an ask that got no answer the next one is made: twice as long
// each time.
const (
	sidecarSetUpAskAgainMin = 2 * time.Second
	sidecarSetUpAskAgainMax = time.Minute
)

func newSidecarSetUpViewController(ctx context.Context, source sidecarSetUpSource, member sidecarViewMember) *SidecarSetUpViewController {
	self := &SidecarSetUpViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarSetUpState{step: SidecarSetUpReading}, sidecarViewHooks[sidecarSetUpState]{
		member: member,
		left: func(state *sidecarSetUpState) {
			state.words.clear()
			*state = sidecarSetUpState{step: SidecarSetUpReading}
		},
		start: func() {
			switch state := self.current(); state.step {
			case SidecarSetUpReading:
				self.read()
			case SidecarSetUpIntro:
				if state.failure == SidecarSetUpErrorSignIn {
					// the person may have signed in again meanwhile
					self.change(func(state *sidecarSetUpState) { state.step, state.failure = SidecarSetUpReading, "" })
					self.read()
				}
			case SidecarSetUpOtherFirst:
				self.readName()
			case SidecarSetUpDone:
				self.followCode()
			}
		},
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarSetUpViewController) AddListener(listener SidecarSetUpViewListener) Sub {
	return self.listen(listener.SetUpChanged)
}

// Whether the phone has no network at all, as the OS says it.
func (self *SidecarSetUpViewController) SetOffline(offline bool) {
	self.do(func() {
		returned := self.current().offline && !offline
		self.change(func(state *sidecarSetUpState) { state.offline = offline })
		if !returned {
			return
		}
		self.source.askLog()
		if self.current().step == SidecarSetUpReading {
			self.read()
		}
	})
}

// Reads whether this person may set up, or goes on with a set-up that was cut.
func (self *SidecarSetUpViewController) read() {
	if self.source.start() == SidecarNetworkStartAsked {
		self.change(func(state *sidecarSetUpState) { state.step, state.code = SidecarSetUpWorking, SidecarSetUpCodeNone })
		self.run(func(ctx context.Context, words *sidecarTeamSecret) error { return nil }, nil)
		return
	}
	self.askAgainIn = 0
	self.readIn(0)
}

func (self *SidecarSetUpViewController) readIn(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecarSetUpOpening, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.opening(ctx)
	}, func(opening *sidecarSetUpOpening, err error) {
		if failure := sidecarSetUpFailureOf(err); failure == SidecarSetUpErrorSignIn {
			self.change(func(state *sidecarSetUpState) {
				state.step, state.failure, state.unanswered = SidecarSetUpIntro, failure, false
			})
			return
		}
		if err != nil {
			self.change(func(state *sidecarSetUpState) { state.unanswered = true })
			self.askAgainIn = min(max(2*self.askAgainIn, sidecarSetUpAskAgainMin), sidecarSetUpAskAgainMax)
			self.readIn(self.askAgainIn)
			return
		}
		self.change(func(state *sidecarSetUpState) {
			state.step, state.unanswered, state.ownStore = SidecarSetUpOwnerFirst, false, opening.ownStore
			state.codeOnly = opening.code != ""
			switch {
			case opening.code != "":
				state.step, state.code, state.stood, state.otherCode = SidecarSetUpDone, opening.code, true, opening.counts
				state.foundWaiting, state.codeMadeMs = opening.code == SidecarSetUpCodeApproval, opening.madeMs
			case opening.may:
				state.step = SidecarSetUpIntro
			default:
				state.failure = ""
			}
		})
		if opening.code == SidecarSetUpCodeNone {
			self.showWords(true)
		}
	})
}

// "Set up": shows the 12 words, which count for nothing yet. With OwnStore it sets up, once the device confirmed that the
// person is there.
func (self *SidecarSetUpViewController) SetUp() {
	self.do(func() {
		state := self.current()
		switch {
		case state.step != SidecarSetUpIntro || state.failure == SidecarSetUpErrorSignIn:
		case state.ownStore:
			self.begin(nil, false)
		default:
			self.showWords(false)
		}
	})
}

// "Create a new one", where CanCreateCode offers it.
func (self *SidecarSetUpViewController) CreateCode() {
	self.do(func() {
		if state := self.current(); state.canCreateCode() {
			self.showWords(true)
		}
	})
}

func (self *sidecarSetUpState) canCreateCode() bool {
	if self.step != SidecarSetUpDone {
		return false
	}
	switch self.code {
	case SidecarSetUpCodeOff:
		return true
	case SidecarSetUpCodeNone:
		// a code brings a store of the device's own back only with an export of it, where the host can take one: elsewhere
		// only the code's own page offers one
		return self.stood || !self.ownStore || self.restores
	case SidecarSetUpCodeOn:
		return self.otherCode
	case SidecarSetUpCodeApproval:
		return self.foundWaiting
	}
	return false
}

func (self *SidecarSetUpViewController) showWords(codeOnly bool) {
	words, err := self.source.newWords()
	self.change(func(state *sidecarSetUpState) {
		state.words.clear()
		state.words, state.codeOnly, state.failure, state.limit = nil, codeOnly, "", nil
		if err != nil || len(words) != 12 {
			state.failure = SidecarSetUpErrorFailed
			return
		}
		state.step, state.words = SidecarSetUpWords, newSidecarTeamSecret([]byte(strings.Join(words, " ")))
	})
}

// The 12 words in their order, while the page shows them, and none otherwise. A secret: the page draws them where no
// screenshot, app switcher or clipboard keeps them.
func (self *SidecarSetUpViewController) Words() *StringList {
	words := NewStringList()
	state, _, _ := self.since(0)
	if state.showsWords() {
		words.addAll(strings.Fields(state.words.text())...)
	}
	return words
}

// The words stay while nobody can say yet whether they count.
func (self *sidecarSetUpState) showsWords() bool {
	return self.step == SidecarSetUpWords || self.step == SidecarSetUpDone && self.code == SidecarSetUpCodeUnknown && self.words != nil
}

// "I wrote them down", once the device confirmed that the person is there.
func (self *SidecarSetUpViewController) WroteDown() {
	self.goOn(true)
}

// "Later", and "Continue without them" after it: sets up without a code, once the device confirmed that the person is
// there. With CodeOnly it changes nothing and needs no check. The app goes on warning until there is a code.
func (self *SidecarSetUpViewController) Later() {
	self.goOn(false)
}

// The device couldn't confirm that the person is there: nothing changed, and the page says so.
func (self *SidecarSetUpViewController) NotConfirmed() {
	self.do(func() {
		if state := self.current(); state.step == SidecarSetUpWords || state.step == SidecarSetUpIntro && state.ownStore {
			self.change(func(state *sidecarSetUpState) { state.failure = SidecarSetUpErrorPresence })
		}
	})
}

func (self *SidecarSetUpViewController) goOn(withCode bool) {
	self.do(func() {
		state := self.current()
		if state.step != SidecarSetUpWords || state.offline {
			return
		}
		if withCode {
			self.begin(state.words, state.codeOnly)
			return
		}
		state.words.clear()
		if state.codeOnly {
			self.change(func(state *sidecarSetUpState) {
				state.step, state.code, state.words, state.failure = SidecarSetUpDone, SidecarSetUpCodeNone, nil, ""
				switch {
				case state.foundWaiting:
					state.code = SidecarSetUpCodeApproval
				case state.otherCode:
					state.code = SidecarSetUpCodeOn
				}
			})
			return
		}
		self.begin(nil, false)
	})
}

// Starts the network, unless codeOnly says that it stands, and binds the code of words, nil for none.
func (self *SidecarSetUpViewController) begin(words *sidecarTeamSecret, codeOnly bool) {
	self.change(func(state *sidecarSetUpState) {
		state.step, state.words, state.failure, state.foundWaiting, state.codeMadeMs = SidecarSetUpWorking, words, "", false, 0
		state.limit = nil
	})
	self.run(func(ctx context.Context, words *sidecarTeamSecret) error {
		if codeOnly {
			return nil
		}
		return self.source.startNetwork(ctx, words.text())
	}, words)
}

// The network's store refused the first record, or the plan changed to one whose store is this device's own, which the
// person was told nothing of when they asked.
var errSidecarSetUpRefused = errors.New("the network's store takes no log from this device")

// What the pass came to.
type sidecarSetUpEnd struct {
	started *sidecarSetUpStarted
	code    string
	// before anything changed, so the page goes back to the words
	refusal error
	// the network's store takes no log from this device by that ask, so the page asks again whether this person may start it,
	// and says what another plan's store means
	refused bool
	// why the code isn't on
	codeRefusal error
}

// The one pass: begin, then the wait for the log, then the code. It goes on while the page is hidden, and once it closed,
// where nothing of the page hears its end: the words it needs are its own, and go with it.
func (self *SidecarSetUpViewController) run(begin func(ctx context.Context, words *sidecarTeamSecret) error, words *sidecarTeamSecret) {
	own := newSidecarTeamSecret([]byte(words.text()))
	if self.closes == nil {
		self.closes = self.source.atWork()
	}
	done := self.source.atWork()
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarSetUpEnd, error) {
		defer done()
		defer own.clear()
		if err := begin(ctx, own); err != nil && !errors.Is(err, sidecar.ErrSidecarBindingPending) && !errors.Is(err, sidecar.ErrSidecarNetworkStarted) {
			return &sidecarSetUpEnd{refusal: err}, nil
		}
		started, err := self.source.awaitStarted(ctx)
		if errors.Is(err, errSidecarSetUpRefused) {
			return &sidecarSetUpEnd{refused: true}, nil
		}
		if err != nil {
			return nil, err
		}
		end := &sidecarSetUpEnd{started: started, code: SidecarSetUpCodeNone}
		// a code is bound for the member who wrote it down alone
		if text := own.text(); text != "" && !started.other && self.checkMember() {
			end.code, end.codeRefusal = self.source.bindCode(ctx, text)
		}
		return end, nil
	}, func(end *sidecarSetUpEnd, err error) {
		// also where nobody was asked anything
		done()
		if end == nil {
			// the page's Sidecar closed, or another member is signed in and nothing was begun
			own.clear()
			words.clear()
			return
		}
		if end.refused {
			words.clear()
			self.change(func(state *sidecarSetUpState) {
				state.step, state.words, state.failure = SidecarSetUpReading, nil, SidecarSetUpErrorFailed
			})
			self.read()
			return
		}
		if end.refusal != nil {
			self.change(func(state *sidecarSetUpState) {
				state.step, state.failure = SidecarSetUpWords, sidecarSetUpFailureOf(end.refusal)
				if limited := (*sidecarChildMintRefusal)(nil); errors.As(end.refusal, &limited) {
					state.limit = sidecarLimitTextOf(limited.limit, time.Now())
				}
				if state.words == nil {
					// "Later" cleared them, and another press starts over
					state.step = SidecarSetUpIntro
				}
			})
			return
		}
		if end.code != SidecarSetUpCodeUnknown {
			words.clear()
		}
		self.change(func(state *sidecarSetUpState) {
			state.step, state.code, state.started = SidecarSetUpDone, end.code, *end.started
			state.failure, state.ownStore = sidecarSetUpFailureOf(end.codeRefusal), end.started.ownStore
			state.restores = end.started.restores
			if end.started.other {
				state.step = SidecarSetUpOtherFirst
			}
			state.otherCode = state.otherCode && end.code != SidecarSetUpCodeOn
			if end.code != SidecarSetUpCodeUnknown {
				state.words = nil
			}
		})
		if end.started.other {
			self.readName()
		}
		self.followCode()
	})
}

// Reads the name of the device that was first, until the server says it.
func (self *SidecarSetUpViewController) readName() {
	starterId := self.current().started.starterId
	if starterId == "" || self.current().started.name != "" {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.names, func(ctx context.Context) (string, error) {
		for wait := time.Duration(0); ; wait = min(max(2*wait, sidecarSetUpAskAgainMin), sidecarSetUpAskAgainMax) {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return "", err
			}
			if name, err := self.source.starterName(ctx, starterId); err == nil && name != "" {
				return name, nil
			}
		}
	}, func(name string, err error) {
		self.change(func(state *sidecarSetUpState) { state.started.name = name })
	})
}

// Follows a code that is signed and not in the log yet.
func (self *SidecarSetUpViewController) followCode() {
	state := self.current()
	if state.step != SidecarSetUpDone || state.code != SidecarSetUpCodeUnknown {
		return
	}
	words := state.words
	sidecarViewAsk(self.sidecarView, &self.codes, func(ctx context.Context) (string, error) {
		return self.source.awaitCode(ctx, words.text())
	}, func(code string, err error) {
		if err != nil || code == SidecarSetUpCodeUnknown {
			return
		}
		words.clear()
		self.change(func(state *sidecarSetUpState) {
			state.code, state.words, state.otherCode = code, nil, state.otherCode && code != SidecarSetUpCodeOn
		})
	})
}

// Ends the page, with the words it holds.
func (self *SidecarSetUpViewController) Close() {
	self.do(func() {
		self.current().words.clear()
		// here, on the goroutine that has it: Close goes on before this has run
		if closes := self.closes; closes != nil {
			self.closes = nil
			closes()
		}
	})
	self.sidecarView.Close()
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarSetUpViewController) GetSnapshot() *SidecarSetUpSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSetUpSnapshot{
		Version:       version,
		StateId:       state.step,
		ErrorId:       state.failure,
		Offline:       state.offline || state.unanswered,
		HasWords:      state.showsWords(),
		CodeOnly:      state.codeOnly,
		Replaces:      state.otherCode && (state.step != SidecarSetUpDone || state.code != SidecarSetUpCodeOn),
		CanCreateCode: state.canCreateCode(),
		OwnStore:      state.ownStore,
		CodeMadeMs:    state.codeMadeMs,
	}
	if state.failure == SidecarSetUpErrorFailed {
		snapshot.Limit = state.limit
	}
	switch state.step {
	case SidecarSetUpDone:
		snapshot.CodeId = state.code
	case SidecarSetUpOtherFirst:
		snapshot.StarterName, snapshot.StarterSidecarId = state.started.name, state.started.starterId
	}
	return snapshot
}

// Why a call changed nothing, where the page can say more than that the server didn't answer.
type sidecarSetUpFailure struct {
	// a SidecarSetUpError* value
	id  string
	err error
}

func (self *sidecarSetUpFailure) Error() string {
	return self.err.Error()
}

func (self *sidecarSetUpFailure) Unwrap() error {
	return self.err
}

// The error's id, "" for none.
func sidecarSetUpFailureOf(err error) string {
	var failure *sidecarSetUpFailure
	switch {
	case err == nil:
		return ""
	case errors.As(err, &failure):
		return failure.id
	case errors.Is(err, sidecar.ErrSidecarActPresence):
		return SidecarSetUpErrorPresence
	case sidecarHostStoreRefused(err):
		return SidecarSetUpErrorHostStore
	case errors.Is(err, sidecar.ErrSidecarEnrollNotAdminRefused), errors.Is(err, sidecar.ErrSidecarOtherMember), errors.Is(err, sidecar.ErrSidecarNetworkStartStore):
		return SidecarSetUpErrorFailed
	}
	return SidecarSetUpErrorOffline
}

// What only the host of the page has: an app (sidecar_set_up_view_source.go), or ur.io's page Worker
// (sidecar_set_up_view_source_js.go).
type sidecarSetUpHost interface {
	mayStart(ctx context.Context) (bool, error)
	// keySha256 names the code that is bound next, as the log will; nil for none
	startNetwork(ctx context.Context, keySha256 []byte) error
	starterName(ctx context.Context, sidecarId string) (string, error)
	// nil where the core asks the person nothing
	presenceCheck() sidecar.SidecarPresenceCheck
	// whether a person gets a store of the device's own back here from an export and their code
	// (sidecar_storage_restore_view_controller.go)
	restoresExport() bool
}

// What the page reads and does on the device's core at one moment: in this process, or over ur daemon
// (sidecar_set_up_view_source_daemon.go).
type sidecarSetUpCore interface {
	// the hash of the code that counts, nil for none; known only on a device that stands in its network
	recoveryKey() (keySha256 []byte, known bool)
	// whether a newer code of the person's waits for approval
	recoveryKeyWaits() bool
	// when the code that counts was made, in ms since the epoch, 0 for none and while that isn't known
	recoveryKeyMadeMs() int64
	// where the first record goes, "" while the plan isn't known, and whether that store takes it now
	startStore() (mode sidecar.StorageMode, open bool)
	// the device that started the network, "" while that isn't known, and whether it is another one
	starter() (sidecarId string, other bool)
	startRefused() bool
	// where the device stands with the network's start, a SidecarNetworkStart* value
	networkStart() string
	bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, check sidecar.SidecarPresenceCheck) (*sidecar.RecoveryRotation, error)
	askLog()
}

// The core in this process.
type sidecarSetUpLocalCore struct {
	owner *Sidecar
	local *sidecar.Sidecar
}

func (self *sidecarSetUpLocalCore) recoveryKey() ([]byte, bool) {
	return self.local.CurrentRecoveryKey()
}

func (self *sidecarSetUpLocalCore) recoveryKeyWaits() bool {
	return len(self.local.WaitingRecoveryKey()) != 0
}

func (self *sidecarSetUpLocalCore) recoveryKeyMadeMs() int64 {
	if madeAt, ok := self.local.RecoveryCodeMade(); ok {
		return madeAt.UnixMilli()
	}
	return 0
}

func (self *sidecarSetUpLocalCore) startStore() (sidecar.StorageMode, bool) {
	return self.local.NetworkStartStore()
}

func (self *sidecarSetUpLocalCore) starter() (string, bool) {
	return self.owner.networkStarter(self.local)
}

func (self *sidecarSetUpLocalCore) startRefused() bool {
	return self.local.NetworkStartRefused()
}

func (self *sidecarSetUpLocalCore) networkStart() string {
	return string(self.local.NetworkStart())
}

func (self *sidecarSetUpLocalCore) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, check sidecar.SidecarPresenceCheck) (*sidecar.RecoveryRotation, error) {
	rotation, err := self.local.BindRecoveryCode(ctx, code, false, sidecar.SidecarActConfirmed, check)
	// "done" says that the words let the person back in
	self.local.AwaitRecoveryWraps(ctx, rotation)
	return rotation, err
}

func (self *sidecarSetUpLocalCore) askLog() {
	self.local.AskNetworkLog()
}

// The page's calls on the device's core.
type sidecarSetUpCoreSource struct {
	sidecarSetUpHost
	owner *Sidecar
	// the core as it is now
	core func(ctx context.Context) (sidecarSetUpCore, error)
	// how often a wait reads the core
	pollInterval time.Duration
	// how long a binding goes on, with what it asks of the person
	bindTimeout time.Duration
}

func newSidecarSetUpCoreSource(owner *Sidecar, host sidecarSetUpHost) *sidecarSetUpCoreSource {
	return &sidecarSetUpCoreSource{sidecarSetUpHost: host, owner: owner, pollInterval: 500 * time.Millisecond, bindTimeout: sidecarSetUpBindWait,
		core: func(ctx context.Context) (sidecarSetUpCore, error) {
			local, _ := owner.backends()
			if local == nil {
				return nil, sidecar.ErrSidecarClosed
			}
			return &sidecarSetUpLocalCore{owner: owner, local: local}, nil
		},
	}
}

func (self *sidecarSetUpCoreSource) atWork() (done func()) {
	return self.owner.setUps.begin()
}

func (self *sidecarSetUpCoreSource) start() string {
	return self.owner.GetNetworkStart()
}

func (self *sidecarSetUpCoreSource) startNetwork(ctx context.Context, words string) error {
	if words == "" {
		return self.sidecarSetUpHost.startNetwork(ctx, nil)
	}
	keySha256, err := sidecarSetUpKeySha256(words)
	if err != nil {
		return err
	}
	return self.sidecarSetUpHost.startNetwork(ctx, keySha256)
}

// Asks until ok, at pollInterval.
func (self *sidecarSetUpCoreSource) await(ctx context.Context, ok func(core sidecarSetUpCore) bool) error {
	for {
		core, err := self.core(ctx)
		if err != nil {
			return err
		}
		if ok(core) {
			return nil
		}
		if err := sidecarViewWait(ctx, self.pollInterval); err != nil {
			return err
		}
	}
}

// As await, and goes on over a core that doesn't answer, as while ur begins again: the network's start was asked for, and
// what the wait is for comes all the same. It ends without it only with ctx, or with the page's own Sidecar.
func (self *sidecarSetUpCoreSource) awaitThrough(ctx context.Context, ok func(core sidecarSetUpCore) bool) error {
	for {
		err := self.await(ctx, ok)
		if err == nil || ctx.Err() != nil || sidecarSetUpClosed(err) {
			return err
		}
		if err := sidecarViewWait(ctx, self.pollInterval); err != nil {
			return err
		}
	}
}

// Whether the page's own Sidecar closed, which answers nothing any more.
func sidecarSetUpClosed(err error) bool {
	return errors.Is(err, sidecar.ErrSidecarClosed) || errors.Is(err, errSidecarRemoteClosed)
}

// How long one look waits for where this device would start the network. The page then says that it waits, and looks again.
const sidecarSetUpStoreWait = 30 * time.Second

func (self *sidecarSetUpCoreSource) opening(ctx context.Context) (*sidecarSetUpOpening, error) {
	core, err := self.core(ctx)
	if err != nil {
		return nil, err
	}
	opening := &sidecarSetUpOpening{}
	opening.code, opening.counts = sidecarSetUpCodeOf(core)
	opening.madeMs = core.recoveryKeyMadeMs()
	if opening.code == "" {
		if opening.may, err = self.mayStart(ctx); err != nil || !opening.may {
			return opening, err
		}
	}
	// a new enrollment learns its plan a moment later, and its own store opens after that. In a network that stands nothing
	// starts, also where its log comes only now
	ctx, cancel := context.WithTimeout(ctx, sidecarSetUpStoreWait)
	defer cancel()
	err = self.await(ctx, func(core sidecarSetUpCore) bool {
		if opening.code == "" {
			opening.code, opening.counts = sidecarSetUpCodeOf(core)
			opening.madeMs = core.recoveryKeyMadeMs()
		}
		mode, open := core.startStore()
		opening.ownStore = mode == sidecar.StorageModeIsland
		return mode != "" && (open || !opening.ownStore || opening.code != "")
	})
	return opening, err
}

// Where the person's code is in the network this device stands in, "" while it stands in none, and whether one counts.
func sidecarSetUpCodeOf(core sidecarSetUpCore) (code string, counts bool) {
	key, known := core.recoveryKey()
	switch {
	case !known:
		return "", false
	case core.recoveryKeyWaits():
		return SidecarSetUpCodeApproval, key != nil
	case key == nil:
		return SidecarSetUpCodeNone, false
	}
	return SidecarSetUpCodeOn, true
}

func (self *sidecarSetUpCoreSource) awaitStarted(ctx context.Context) (*sidecarSetUpStarted, error) {
	started, asked, refused := &sidecarSetUpStarted{}, false, false
	err := self.awaitThrough(ctx, func(core sidecarSetUpCore) bool {
		sidecarId, other := core.starter()
		if sidecarId == "" {
			start := core.networkStart()
			asked = asked || start == SidecarNetworkStartAsked
			// an ask that counted and counts for nothing now starts no log, however long the page waits
			refused = core.startRefused() || asked && start == SidecarNetworkStartAbsent
			return refused
		}
		started.starterId, started.other = sidecarId, other
		mode, _ := core.startStore()
		started.ownStore = mode == sidecar.StorageModeIsland
		started.restores = started.ownStore && self.restoresExport()
		if other {
			return true
		}
		// its own log lets this device in with its first record
		_, known := core.recoveryKey()
		return known
	})
	if refused && err == nil {
		err = errSidecarSetUpRefused
	}
	return started, err
}

func (self *sidecarSetUpCoreSource) newWords() ([]string, error) {
	code, err := sidecar.NewRecoveryCode(rand.Reader)
	if err != nil {
		return nil, err
	}
	defer code.Erase()
	return code.Words()
}

// A binding can wait for the log's keys, which come a moment after the log.
const sidecarSetUpBindWait = time.Minute

// It waits for the device's own client first, this long at most: what is asked on the one that started the network ends
// with that one.
const sidecarSetUpGoesBackWait = 20 * time.Second

func (self *sidecarSetUpCoreSource) bindCode(ctx context.Context, words string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, self.bindTimeout)
	defer cancel()
	begun := time.Now()
	for {
		core, err := self.core(ctx)
		if err != nil && !sidecarSetUpClosed(err) && self.bindsLater(ctx, begun) {
			// ur begins again
			continue
		}
		if err != nil {
			glog.Infof("[set up]nothing is there to bind the code: %s", err)
			return SidecarSetUpCodeOff, nil
		}
		if _, known := core.recoveryKey(); (core.networkStart() == SidecarNetworkStartReturn || !known) && time.Since(begun) < sidecarSetUpGoesBackWait && self.bindsLater(ctx, begun) {
			continue
		}
		code, err := sidecar.ParseRecoveryCode(words)
		if err != nil {
			return SidecarSetUpCodeOff, nil
		}
		rotation, err := core.bindRecoveryCode(ctx, code, self.presenceCheck())
		code.Erase()
		switch {
		case rotation != nil && len(rotation.ProposalId) != 0:
			return SidecarSetUpCodeApproval, nil
		case rotation != nil && (err == nil || errors.Is(err, sidecar.ErrSidecarActPending)):
			return self.awaitCodeFor(ctx, words, 10*time.Second), nil
		case errors.Is(err, sidecar.ErrRecoveryBindingNotReady), errors.Is(err, sidecar.ErrSidecarActNoAuthority):
			if !self.bindsLater(ctx, begun) {
				glog.Infof("[set up]the code couldn't be bound yet: %s", err)
				return SidecarSetUpCodeOff, nil
			}
			continue
		}
		// it binds nothing, unless its answer was lost, which only the log can say
		if self.awaitCodeFor(ctx, words, 2*time.Second) == SidecarSetUpCodeOn {
			return SidecarSetUpCodeOn, nil
		}
		if errors.Is(err, sidecar.ErrSidecarActPresence) {
			return SidecarSetUpCodeOff, err
		}
		glog.Infof("[set up]the code wasn't bound: %v", err)
		return SidecarSetUpCodeOff, nil
	}
}

// Waits for the next try of a binding that begun counts from, false once it was tried for long enough.
func (self *sidecarSetUpCoreSource) bindsLater(ctx context.Context, begun time.Time) bool {
	return sidecarViewWait(ctx, self.pollInterval) == nil && time.Since(begun) < sidecarSetUpBindWait
}

// What the log says of the code of words within wait: on, or unknown.
func (self *sidecarSetUpCoreSource) awaitCodeFor(ctx context.Context, words string, wait time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if code, err := self.awaitCode(ctx, words); err == nil {
		return code
	}
	return SidecarSetUpCodeUnknown
}

func (self *sidecarSetUpCoreSource) awaitCode(ctx context.Context, words string) (string, error) {
	keySha256, err := sidecarSetUpKeySha256(words)
	if err != nil {
		return "", err
	}
	return SidecarSetUpCodeOn, self.awaitThrough(ctx, func(core sidecarSetUpCore) bool {
		current, _ := core.recoveryKey()
		return bytes.Equal(current, keySha256)
	})
}

// The hash by which the log names the code of words.
func sidecarSetUpKeySha256(words string) ([]byte, error) {
	code, err := sidecar.ParseRecoveryCode(words)
	if err != nil {
		return nil, err
	}
	defer code.Erase()
	keys, err := code.Keys()
	if err != nil {
		return nil, err
	}
	defer keys.Erase()
	return sidecar.RecoveryKeySha256(keys.SigningPublicKey()), nil
}

func (self *sidecarSetUpCoreSource) askLog() {
	go func() {
		if core, err := self.core(self.owner.ctx); err == nil {
			core.askLog()
		}
	}()
}
