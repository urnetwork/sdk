//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_git_view_controller.go -- git outside URnetwork, on Settings > Agents
// > Git and sign-ins (DESIGN-THIRD-PASS.md entry 6, §57; owner decisions 1146
// and 1147): the name on the person's commits, their SSH keys, the hosts, and
// the repositories there that their agents may use.
//
// Every change is the person's own act. Adding a repository is one act that may
// ask on its way, one question at a time (SidecarGitAsk): whether this device's
// own connection may reach a port that no way out does, whether a host's key is
// the one its keeper names, and which key opens the repository, or a new one.
// An answer goes on from there. What was confirmed on the way stays, and the
// repository is added last.
//
// A key that is brought in is cleared here once it was read. The app keeps what
// the person typed or picked until SidecarGitNoticeKeySaved, since a key that
// needs its passphrase is brought again with it.

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// What a key made here is called where the person gave no name: its host's page
// shows it.
const sidecarGitKeyName = "URnetwork"

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarGitViewListener interface {
	GitViewChanged()
}

// What a source read. Never changed once made.
type sidecarGitReading struct {
	offId        string
	canChange    bool
	person       *SidecarGitPerson
	suggested    *SidecarGitPerson
	personWanted bool
	keys         []*SidecarGitKey
	hosts        []*SidecarGitHost
	repositories []*SidecarGitRepository
	unreadCount  int
}

// A SidecarGitAskPerson* value.
func (self *sidecarGitReading) askPersonId() string {
	switch {
	case !self.canChange || self.person != nil:
		return SidecarGitAskPersonNone
	case self.personWanted:
		return SidecarGitAskPersonCommit
	case 0 < len(self.repositories):
		return SidecarGitAskPersonRepository
	}
	return SidecarGitAskPersonNone
}

func (self *sidecarGitReading) key(key string) *SidecarGitKey {
	i := slices.IndexFunc(self.keys, func(held *SidecarGitKey) bool { return held.Key == key })
	if key == "" || i < 0 {
		return nil
	}
	return self.keys[i]
}

func (self *sidecarGitReading) host(name string) *SidecarGitHost {
	i := slices.IndexFunc(self.hosts, func(held *SidecarGitHost) bool { return held.Name == name })
	if i < 0 {
		return nil
	}
	return self.hosts[i]
}

func (self *sidecarGitReading) repository(name string) *SidecarGitRepository {
	i := slices.IndexFunc(self.repositories, func(held *SidecarGitRepository) bool { return held.Name == name })
	if i < 0 {
		return nil
	}
	return self.repositories[i]
}

// Where a host stands (sidecarGitCheck.stateId), as the core says it.
const (
	sidecarGitHostKnown     = "known"
	sidecarGitHostNew       = "new"
	sidecarGitHostConfirmed = "confirmed"
	sidecarGitHostChanged   = "changed"
)

type sidecarGitCheck struct {
	stateId string
	// nil for a known host
	shown *SidecarGitFingerprint
}

// How a call of a source went. A refusal is an answer, and an error is an answer
// that was lost.
type sidecarGitEnd struct {
	refusalId string
	// a saved key's row
	key string
	// what the text the person typed names, "" where it doesn't read
	repositoryName string
	hostName       string
	check          *sidecarGitCheck
	// the change is made, and the address it was to have isn't
	addressMissing bool
	// the page as it stands after a change, nil where it wasn't read
	reading *sidecarGitReading
}

// Where the page is read and changed. Every change is the person's own. Safe
// for concurrent use.
type sidecarGitSource interface {
	git(ctx context.Context) (*sidecarGitReading, error)
	// runs changed, on any goroutine, after this device changed what git answers.
	// Another device's change isn't told
	follow(changed func()) Sub
	setPerson(ctx context.Context, person *SidecarGitPerson) (*sidecarGitEnd, error)
	// where the network's own address email stands, a SidecarGitAddress* value
	address(ctx context.Context, email string) (string, error)
	makeAddress(ctx context.Context, email string) error
	// replacesKey is the key it takes the place of, "" for a further one. private
	// nil makes one; the caller clears it and passphrase
	saveKey(ctx context.Context, replacesKey string, name string, private []byte, passphrase []byte) (*sidecarGitEnd, error)
	removeKey(ctx context.Context, key string) (*sidecarGitEnd, error)
	// text is a host's name or a repository's address, as typed
	checkHost(ctx context.Context, text string, ownConnection bool) (*sidecarGitEnd, error)
	confirmHost(ctx context.Context, text string, shown *SidecarGitFingerprint, ownConnection bool) (*sidecarGitEnd, error)
	removeHost(ctx context.Context, name string) (*sidecarGitEnd, error)
	// key "" keeps the repository's key, else takes the one of its host's others,
	// else the only one
	allowRepository(ctx context.Context, text string, key string) (*sidecarGitEnd, error)
	// address is of one on the list; its key stays
	setRepositoryCloud(ctx context.Context, address string, allowed bool) (*sidecarGitEnd, error)
	removeRepository(ctx context.Context, name string) (*sidecarGitEnd, error)
}

// Something being added, over its questions. Never changed once made.
type sidecarGitAdding struct {
	// a SidecarGitAct* value, and the row that shows it, "" for none
	actId  string
	actKey string
	// a SidecarGitNotice* value for its end
	noticeId string
	// a host or a repository's address, as typed, and what it names once a source
	// has read it
	text           string
	repositoryName string
	hostName       string
	// the key that opens it, "" for none chosen, and whether it was made or
	// brought on the way
	key    string
	newKey bool
	// the person allowed this device's own connection
	ownConnection bool
	// the host was looked at, so a refusal for it isn't asked about again
	hostStands bool
}

// What the notice names.
func (self *sidecarGitAdding) name() string {
	switch {
	case self.actId == SidecarGitActAddRepository && self.repositoryName != "":
		return self.repositoryName
	case self.actId == SidecarGitActAddHost && self.hostName != "":
		return self.hostName
	}
	return self.text
}

type sidecarGitNotice struct {
	id          string
	name        string
	hostName    string
	refusalId   string
	fingerprint *SidecarGitFingerprint
	newKey      string
}

type sidecarGitState struct {
	read    sidecarRead
	reading sidecarGitReading
	// a SidecarGitAddress* value, for the address it was read of
	addressId    string
	addressEmail string

	actId  string
	actKey string
	// what waits for ask's answer, nil for nothing
	adding *sidecarGitAdding
	ask    *SidecarGitAsk
	notice sidecarGitNotice
}

// The controller of the page's git. Safe for concurrent use.
type SidecarGitViewController struct {
	*sidecarView[sidecarGitState]
	source sidecarGitSource

	// the goroutine's own
	reader    *sidecarReader[sidecarGitState, *sidecarGitReading]
	addresses sidecarViewAsks
	acts      sidecarViewSends
}

// Git outside URnetwork, for the member signed in to api. It ends with Close, or
// with the Sidecar.
func (self *Sidecar) OpenGitViewController(api *Api) *SidecarGitViewController {
	return self.openGit(self.ctx, api)
}

// ctx is the one that its acts reach the core with.
func (self *Sidecar) openGit(ctx context.Context, api *Api) *SidecarGitViewController {
	return newSidecarGitViewController(ctx, newSidecarViewMember(self, api), &sidecarGitHostsSource{owner: self}, defaultSidecarViewSettings())
}

func newSidecarGitViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarGitSource, settings *sidecarViewSettings) *SidecarGitViewController {
	self := &SidecarGitViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarGitState{}, sidecarViewHooks[sidecarGitState]{
		member: member,
		left: func(state *sidecarGitState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			self.keep(source.follow(func() {
				self.do(func() { self.reader.ask(false) })
			}))
			self.reader.ask(false)
		},
		forget: func(state *sidecarGitState) {
			if state.read.hidden != "" {
				state.reading = sidecarGitReading{}
				state.addressId, state.addressEmail = SidecarGitAddressUnknown, ""
				state.adding, state.ask = nil, nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarGitState, *sidecarGitReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarGitState) *sidecarRead { return &state.read },
		read:   source.git,
		set: func(state *sidecarGitState, reading *sidecarGitReading) bool {
			state.reading = *reading
			// the hosts that come with the app are always there
			return false
		},
		done: func(err error) { self.readAddress() },
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarGitViewController) AddListener(listener SidecarGitViewListener) Sub {
	return self.listen(listener.GitViewChanged)
}

// Reads the page again: the person's Retry or pull.
func (self *SidecarGitViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The address that is offered, while the person has none or has that one; "" for
// none to speak of.
func (self *sidecarGitReading) offeredEmail() string {
	if !self.canChange || self.suggested == nil || self.person != nil && !strings.EqualFold(self.person.Email, self.suggested.Email) {
		return ""
	}
	return self.suggested.Email
}

// Reads where the offered address stands, unless it receives mail already. The
// page doesn't wait for it.
func (self *SidecarGitViewController) readAddress() {
	state := self.current()
	email := state.reading.offeredEmail()
	if email == state.addressEmail && (email == "" || state.addressId == SidecarGitAddressThere) {
		return
	}
	if email != state.addressEmail {
		self.addresses.drop()
		self.change(func(state *sidecarGitState) { state.addressId, state.addressEmail = SidecarGitAddressUnknown, email })
	}
	if email == "" || self.addresses.asking() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.addresses, func(ctx context.Context) (string, error) {
		return self.source.address(ctx, email)
	}, func(addressId string, err error) {
		if err == nil {
			self.change(func(state *sidecarGitState) { state.addressId = addressId })
		}
	})
}

// Whether the person can begin a change now.
func (self *sidecarGitState) canAct() bool {
	return self.actId == SidecarGitActNone && self.read.hidden == "" && self.reading.canChange
}

// Runs one call of the person's off the goroutine, then ended with its answer.
// Nobody knows what became of one whose answer was lost: the notice says so, and
// the page is read again.
func (self *SidecarGitViewController) act(actId string, actKey string, name string, call func(ctx context.Context) (*sidecarGitEnd, error), ended func(end *sidecarGitEnd)) {
	self.change(func(state *sidecarGitState) {
		state.notice = sidecarGitNotice{}
		state.actId, state.actKey = actId, actKey
	})
	sidecarViewSend(self.sidecarView, &self.acts, call, func(end *sidecarGitEnd, err error) {
		self.change(func(state *sidecarGitState) {
			state.actId, state.actKey = SidecarGitActNone, ""
			if end != nil && end.reading != nil {
				state.reading = *end.reading
			}
		})
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		if err != nil || end == nil {
			self.finish(sidecarGitNotice{id: SidecarGitNoticeCheck, name: name})
		} else {
			ended(end)
		}
		if end == nil || end.reading == nil || self.reader.asks.asking() {
			self.reader.ask(false)
		}
	})
}

// Ends an act and what it asked with a notice.
func (self *SidecarGitViewController) finish(notice sidecarGitNotice) {
	self.change(func(state *sidecarGitState) {
		state.adding, state.ask = nil, nil
		state.notice = notice
	})
}

// What ends an act that asks nothing: with notice, or with why it was refused.
func (self *SidecarGitViewController) finishAs(notice sidecarGitNotice) func(end *sidecarGitEnd) {
	return func(end *sidecarGitEnd) {
		if end.refusalId != SidecarGitRefusedNone {
			notice = sidecarGitNotice{id: SidecarGitNoticeRefused, name: notice.name, refusalId: end.refusalId}
		}
		self.finish(notice)
	}
}

// Saves the name and address on the person's commits, and makes the address in
// Burner where makesAddress says so. Only the one that is offered, and that is
// free (AddressId), can be made.
func (self *SidecarGitViewController) SetPerson(name string, email string, makesAddress bool) {
	self.do(func() {
		state := self.current()
		if !state.canAct() {
			return
		}
		person := &SidecarGitPerson{Name: strings.TrimSpace(name), Email: strings.TrimSpace(email)}
		offered := state.reading.suggested
		makesAddress = makesAddress && offered != nil && strings.EqualFold(offered.Email, person.Email) && state.addressId == SidecarGitAddressFree
		self.act(SidecarGitActSetPerson, "", person.Name, func(ctx context.Context) (*sidecarGitEnd, error) {
			end, err := self.source.setPerson(ctx, person)
			if err == nil && end != nil && end.refusalId == SidecarGitRefusedNone && makesAddress {
				// the name stands without it
				end.addressMissing = self.source.makeAddress(ctx, person.Email) != nil
			}
			return end, err
		}, func(end *sidecarGitEnd) {
			notice := sidecarGitNotice{id: SidecarGitNoticePersonSaved, name: person.Name}
			if end.addressMissing {
				notice.id = SidecarGitNoticePersonNoAddress
			}
			self.finishAs(notice)(end)
			self.readAddress()
		})
	})
}

// Makes a key on this device and gives it to the person's others. replacesKey is
// the row it takes the place of on all of them, "" for a further one, which also
// answers SidecarGitAskNoKey.
func (self *SidecarGitViewController) MakeKey(replacesKey string, name string) {
	self.do(func() {
		self.saveKey(replacesKey, name, nil, nil)
	})
}

// Takes a key that the person has: its private file, whole, and its passphrase,
// empty for none, which is used once and not kept. Both are cleared before this
// returns, and the copies made of them once the key was read. See MakeKey for
// the rest.
func (self *SidecarGitViewController) BringKey(replacesKey string, name string, privateKey []byte, passphrase []byte) {
	// gomobile lends the bytes for the call alone
	privateCopy, passphraseCopy := bytes.Clone(privateKey), bytes.Clone(passphrase)
	if len(passphraseCopy) == 0 {
		// none, which a key that has one is refused for by its own name
		passphraseCopy = nil
	}
	clear(privateKey)
	clear(passphrase)
	forget := func() {
		clear(privateCopy)
		clear(passphraseCopy)
	}
	if self.ctx.Err() != nil {
		forget()
		return
	}
	self.do(func() {
		switch byteCount := len(privateCopy); {
		case !self.current().canAct():
			forget()
		case byteCount == 0 || sidecar.DefaultGitHostSettings().KeyByteCount < byteCount:
			// an empty one would be a wish for a new key
			forget()
			self.change(func(state *sidecarGitState) {
				state.notice = sidecarGitNotice{id: SidecarGitNoticeRefused, refusalId: SidecarGitRefusedKeyNotPrivate}
			})
		default:
			self.saveKey(replacesKey, name, privateCopy, passphraseCopy)
			// after the save, also one that never ran because the member left
			self.acts.add(forget)
		}
	})
}

func (self *SidecarGitViewController) saveKey(replacesKey string, name string, private []byte, passphrase []byte) {
	state := self.current()
	replaced := state.reading.key(replacesKey)
	if !state.canAct() || replacesKey != "" && (replaced == nil || replaced.Unread) {
		return
	}
	name = strings.TrimSpace(name)
	notice := sidecarGitNotice{id: SidecarGitNoticeKeySaved}
	switch {
	case replaced != nil:
		notice.id = SidecarGitNoticeKeyReplaced
		if name == "" {
			name = replaced.Name
		}
	case name == "" && private == nil:
		name = sidecarGitKeyName
	}
	notice.name = name
	adding := state.adding
	if replaced != nil || state.ask == nil || state.ask.Id != SidecarGitAskNoKey {
		adding = nil
	}
	self.act(SidecarGitActSaveKey, replacesKey, name, func(ctx context.Context) (*sidecarGitEnd, error) {
		return self.source.saveKey(ctx, replacesKey, name, private, passphrase)
	}, func(end *sidecarGitEnd) {
		switch {
		case end.refusalId != SidecarGitRefusedNone:
			// what waits for a key still does: another try may follow
			self.change(func(state *sidecarGitState) {
				state.notice = sidecarGitNotice{id: SidecarGitNoticeRefused, name: name, refusalId: end.refusalId}
			})
		case adding != nil:
			next := *adding
			next.key, next.newKey = end.key, true
			self.allow(&next)
		default:
			notice.newKey = end.key
			self.finish(notice)
		}
	})
}

// Removes a key from every device of the person, one this version can't read
// too. The page said first which repositories stop opening, and that the host
// still has its public half.
func (self *SidecarGitViewController) RemoveKey(key string) {
	self.do(func() {
		state := self.current()
		held := state.reading.key(key)
		if held == nil || !state.canAct() {
			return
		}
		self.act(SidecarGitActRemoveKey, key, held.Name, func(ctx context.Context) (*sidecarGitEnd, error) {
			return self.source.removeKey(ctx, key)
		}, self.finishAs(sidecarGitNotice{id: SidecarGitNoticeKeyRemoved, name: held.Name}))
	})
}

// Adds a host by its name, with its port where that isn't SSH's own, or by the
// address of a repository there. For one on the list that needs this device's
// own connection it asks for that again.
func (self *SidecarGitViewController) AddHost(host string) {
	self.do(func() {
		if host := strings.TrimSpace(host); host != "" && self.current().canAct() {
			self.checkHost(&sidecarGitAdding{actId: SidecarGitActAddHost, noticeId: SidecarGitNoticeHostAdded, text: host})
		}
	})
}

// Lets the person's agents use a repository, by its address. key is the row of
// the key that opens it, "" for the one its host's others use, else the only
// one.
func (self *SidecarGitViewController) AddRepository(address string, key string) {
	self.do(func() {
		if address := strings.TrimSpace(address); address != "" && self.current().canAct() {
			self.allow(&sidecarGitAdding{actId: SidecarGitActAddRepository, noticeId: SidecarGitNoticeRepositoryAdded, text: address, key: key})
		}
	})
}

// Gives a repository on the list another key, by the key's row.
func (self *SidecarGitViewController) SetRepositoryKey(name string, key string) {
	self.do(func() {
		state := self.current()
		repository, held := state.reading.repository(name), state.reading.key(key)
		if repository == nil || held == nil || held.Unread || !state.canAct() {
			return
		}
		self.allow(&sidecarGitAdding{
			actId: SidecarGitActAddRepository, actKey: name, noticeId: SidecarGitNoticeRepositoryKey, text: repository.Address, key: key,
		})
	})
}

// Goes on with adding after a call of it, whose answer says what the person's
// text names.
func (self *SidecarGitViewController) add(adding *sidecarGitAdding, call func(ctx context.Context) (*sidecarGitEnd, error), ended func(adding *sidecarGitAdding, end *sidecarGitEnd)) {
	// what it asked before is answered
	self.change(func(state *sidecarGitState) { state.adding, state.ask = nil, nil })
	self.act(adding.actId, adding.actKey, adding.name(), call, func(end *sidecarGitEnd) {
		next := *adding
		if end.repositoryName != "" {
			next.repositoryName = end.repositoryName
		}
		if end.hostName != "" {
			next.hostName = end.hostName
		}
		ended(&next, end)
	})
}

func (self *SidecarGitViewController) refuse(adding *sidecarGitAdding, refusalId string, shown *SidecarGitFingerprint) {
	self.finish(sidecarGitNotice{id: SidecarGitNoticeRefused, name: adding.name(), refusalId: refusalId, fingerprint: shown})
}

// Asks the person something on adding's way.
func (self *SidecarGitViewController) askFor(adding *sidecarGitAdding, askId string, shown *SidecarGitFingerprint) {
	ask := &SidecarGitAsk{Id: askId, HostName: adding.hostName, Fingerprint: shown}
	if adding.actId == SidecarGitActAddRepository {
		ask.RepositoryName = adding.repositoryName
	}
	self.change(func(state *sidecarGitState) { state.adding, state.ask = adding, ask })
}

// Looks at the host of what is added: the next question, or what comes after.
func (self *SidecarGitViewController) checkHost(adding *sidecarGitAdding) {
	self.add(adding, func(ctx context.Context) (*sidecarGitEnd, error) {
		return self.source.checkHost(ctx, adding.text, adding.ownConnection)
	}, func(adding *sidecarGitAdding, end *sidecarGitEnd) {
		check := end.check
		switch {
		case end.refusalId == SidecarGitRefusedOwnConnection && !adding.ownConnection:
			self.askFor(adding, SidecarGitAskOwnConnection, nil)
		case end.refusalId != SidecarGitRefusedNone:
			self.refuse(adding, end.refusalId, nil)
		case check == nil:
			self.refuse(adding, SidecarGitRefusedFailed, nil)
		case check.stateId == sidecarGitHostChanged:
			self.refuse(adding, SidecarGitRefusedHostChanged, check.shown)
		case check.stateId == sidecarGitHostConfirmed && adding.ownConnection:
			// the key is the one they confirmed before, and their yes to the connection
			// alone is new
			self.confirmHost(adding, check.shown)
		case check.stateId == sidecarGitHostKnown, check.stateId == sidecarGitHostConfirmed:
			next := *adding
			if next.actId == SidecarGitActAddHost {
				next.noticeId = SidecarGitNoticeHostIsThere
			}
			self.hostStands(&next)
		case check.stateId == sidecarGitHostNew && check.shown != nil:
			self.askFor(adding, SidecarGitAskHostKey, check.shown)
		default:
			// a state of a newer core's
			self.refuse(adding, SidecarGitRefusedFailed, nil)
		}
	})
}

func (self *SidecarGitViewController) confirmHost(adding *sidecarGitAdding, shown *SidecarGitFingerprint) {
	self.add(adding, func(ctx context.Context) (*sidecarGitEnd, error) {
		return self.source.confirmHost(ctx, adding.text, shown, adding.ownConnection)
	}, func(adding *sidecarGitAdding, end *sidecarGitEnd) {
		if end.refusalId != SidecarGitRefusedNone {
			self.refuse(adding, end.refusalId, nil)
			return
		}
		self.hostStands(adding)
	})
}

// Goes on once the host stands: with its repository, or that was all.
func (self *SidecarGitViewController) hostStands(adding *sidecarGitAdding) {
	if adding.actId == SidecarGitActAddRepository {
		next := *adding
		next.hostStands = true
		self.allow(&next)
		return
	}
	self.finish(sidecarGitNotice{id: adding.noticeId, name: adding.name()})
}

// Puts the repository on the list, or asks for what it lacks.
func (self *SidecarGitViewController) allow(adding *sidecarGitAdding) {
	self.add(adding, func(ctx context.Context) (*sidecarGitEnd, error) {
		return self.source.allowRepository(ctx, adding.text, adding.key)
	}, func(adding *sidecarGitAdding, end *sidecarGitEnd) {
		switch {
		case end.refusalId == SidecarGitRefusedNone:
			notice := sidecarGitNotice{id: adding.noticeId, name: adding.name()}
			if adding.newKey {
				notice.newKey, notice.hostName = adding.key, adding.hostName
			}
			self.finish(notice)
		case !adding.hostStands && (end.refusalId == SidecarGitRefusedHostUnknown || end.refusalId == SidecarGitRefusedOwnConnection):
			self.checkHost(adding)
		case end.refusalId == SidecarGitRefusedNoKey && adding.key == "":
			self.askFor(adding, SidecarGitAskNoKey, nil)
		case end.refusalId == SidecarGitRefusedWhichKey && adding.key == "":
			self.askFor(adding, SidecarGitAskKey, nil)
		default:
			self.refuse(adding, end.refusalId, nil)
		}
	})
}

// Goes on with what waits for the answer to askId. next is a copy to set the
// answer in.
func (self *SidecarGitViewController) answer(askId string, goOn func(next *sidecarGitAdding, ask *SidecarGitAsk)) {
	self.do(func() {
		state := self.current()
		if state.ask == nil || state.adding == nil || state.ask.Id != askId || !state.canAct() {
			return
		}
		next := *state.adding
		goOn(&next, state.ask)
	})
}

// The person's yes to this device's own connection for hostName, as Ask showed
// it.
func (self *SidecarGitViewController) AllowOwnConnection(hostName string) {
	self.answer(SidecarGitAskOwnConnection, func(next *sidecarGitAdding, ask *SidecarGitAsk) {
		if ask.HostName == hostName {
			next.ownConnection = true
			self.checkHost(next)
		}
	})
}

// The person compared the host's key with the one its keeper names: fingerprint
// is the text Ask showed.
func (self *SidecarGitViewController) ConfirmHost(fingerprint string) {
	self.answer(SidecarGitAskHostKey, func(next *sidecarGitAdding, ask *SidecarGitAsk) {
		if ask.Fingerprint != nil && ask.Fingerprint.Text == fingerprint {
			self.confirmHost(next, ask.Fingerprint)
		}
	})
}

// The person chose the key that opens the repository, by its row.
func (self *SidecarGitViewController) ChooseKey(key string) {
	self.answer(SidecarGitAskKey, func(next *sidecarGitAdding, ask *SidecarGitAsk) {
		if held := self.current().reading.key(key); held != nil && !held.Unread {
			next.key = key
			self.allow(next)
		}
	})
}

// Leaves the question and adds nothing more. A host that was confirmed on the
// way stays.
func (self *SidecarGitViewController) CancelAsk() {
	self.do(func() {
		self.change(func(state *sidecarGitState) {
			if state.actId == SidecarGitActNone {
				state.adding, state.ask = nil, nil
			}
		})
	})
}

// Forgets a host that the person added, with its key and what was allowed for
// it. Its repositories stay on the list and don't open. The page said so first.
func (self *SidecarGitViewController) RemoveHost(name string) {
	self.do(func() {
		state := self.current()
		if held := state.reading.host(name); held == nil || held.Known || !state.canAct() {
			return
		}
		self.act(SidecarGitActRemoveHost, name, name, func(ctx context.Context) (*sidecarGitEnd, error) {
			return self.source.removeHost(ctx, name)
		}, self.finishAs(sidecarGitNotice{id: SidecarGitNoticeHostRemoved, name: name}))
	})
}

// Lets the person's agents on their cloud computers use a repository on the list
// too, or not any more. A push still asks. The row says how it stands.
func (self *SidecarGitViewController) SetRepositoryCloudComputers(name string, allowed bool) {
	self.do(func() {
		state := self.current()
		repository := state.reading.repository(name)
		if repository == nil || repository.CloudComputers == allowed || !state.canAct() {
			return
		}
		self.act(SidecarGitActSetRepositoryCloud, name, name, func(ctx context.Context) (*sidecarGitEnd, error) {
			return self.source.setRepositoryCloud(ctx, repository.Address, allowed)
		}, self.finishAs(sidecarGitNotice{}))
	})
}

// Takes a repository off the list. A copy in a session that is open stays there
// until the session is closed or deleted, which the page said first.
func (self *SidecarGitViewController) RemoveRepository(name string) {
	self.do(func() {
		state := self.current()
		if state.reading.repository(name) == nil || !state.canAct() {
			return
		}
		self.act(SidecarGitActRemoveRepository, name, name, func(ctx context.Context) (*sidecarGitEnd, error) {
			return self.source.removeRepository(ctx, name)
		}, self.finishAs(sidecarGitNotice{id: SidecarGitNoticeRepositoryRemoved, name: name}))
	})
}

// The notice was seen.
func (self *SidecarGitViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarGitState) { state.notice = sidecarGitNotice{} })
	})
}

// The page now.
func (self *SidecarGitViewController) GetSnapshot() *SidecarGitSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, whole, whatever version is held: its lists are short.
func (self *SidecarGitViewController) GetSnapshotSince(version int64) *SidecarGitSnapshot {
	now, nowVersion, _ := self.since(version)
	reading, notice := &now.reading, &now.notice
	snapshot := &SidecarGitSnapshot{
		Version:           nowVersion,
		Read:              now.read.snapshot(),
		OffId:             reading.offId,
		CanChange:         reading.canChange,
		Person:            reading.person,
		Suggested:         reading.suggested,
		AddressId:         now.addressId,
		AskPersonId:       reading.askPersonId(),
		Keys:              NewSidecarGitKeyList(),
		Hosts:             NewSidecarGitHostList(),
		Repositories:      NewSidecarGitRepositoryList(),
		UnreadCount:       reading.unreadCount,
		ActId:             now.actId,
		ActKey:            now.actKey,
		Ask:               now.ask,
		NoticeId:          notice.id,
		NoticeName:        sidecarShownName(notice.name),
		NoticeHostName:    notice.hostName,
		RefusalId:         notice.refusalId,
		NoticeFingerprint: notice.fingerprint,
		NewKey:            reading.key(notice.newKey),
	}
	snapshot.Keys.addAll(reading.keys...)
	snapshot.Hosts.addAll(reading.hosts...)
	snapshot.Repositories.addAll(reading.repositories...)
	return snapshot
}
