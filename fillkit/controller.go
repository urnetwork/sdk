package fillkit

import (
	"cmp"
	"context"
	"crypto/ecdh"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/urnetwork/sidecar/fill"
)

// The bounds of a page.
type controllerSettings struct {
	// The most rows it shows at once, 100: the person types to find the others.
	maxRowCount int
	// How long an unlock holds while the person chooses: 2 minutes. Then the page locks and lets go of the names.
	unlockKeep time.Duration
	// A code that ends sooner than this is not filled, but the next one as it begins: 5 seconds.
	minCodeLeft time.Duration
	// The most letters that a name keeps on its way into the vault.
	maxNameByteCount int
	now              func() time.Time
}

func defaultControllerSettings() *controllerSettings {
	return &controllerSettings{maxRowCount: 100, unlockKeep: 2 * time.Minute, minCodeLeft: 5 * time.Second, maxNameByteCount: 256, now: time.Now}
}

// The page of one request. Every method returns at once and may be called on any thread, and what it changes shows in a
// later Snapshot. Close it once the system took the outcome, or took the page away.
type Controller struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *controllerSettings
	store    *fill.Store
	key      DeviceKey
	request  *Request
	origins  []string

	stateLock sync.Mutex
	listener  Listener
	calls     []func()
	calling   bool
	snapshot  *Snapshot

	// the calls' own, which come one after another
	opened    *fill.OpenedCopy
	closeCopy func()
	// rises with each unlock and each lock, so a late timer or answer of an earlier one changes nothing
	unlockId int
	// the logins and addresses behind the rows
	targets map[string]target
	// what is new: the id that it is saved under, and what was drawn for it
	savedId  fill.Id
	drawn    string
	chosenId string
	typed    bool
}

// What a row stands for.
type target struct {
	login   *fill.Login
	address string
	spare   string
}

// The controller of request. dir is the folder that the app shares with the extension, and stampKey the key that both have
// in the keychain, empty where the app never made one.
func NewController(dir string, stampKey []byte, key DeviceKey, request *Request) *Controller {
	return newController(defaultControllerSettings(), dir, stampKey, key, request)
}

func newController(settings *controllerSettings, dir string, stampKey []byte, key DeviceKey, request *Request) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	self := &Controller{
		ctx: ctx, cancel: cancel, settings: settings, store: fill.NewStore(dir, slices.Clone(stampKey)), key: key, request: request,
		origins: fill.ServiceOrigins(request.services), snapshot: &Snapshot{StateId: StateStarting, Rows: &RowList{}}, savedId: fill.NewId(),
	}
	if request.saveId != "" {
		copy(self.savedId[:], request.saveId)
	}
	self.snapshot.Site = self.site()
	return self
}

// Calls listener after each change of the snapshot, one listener for the page.
func (self *Controller) SetListener(listener Listener) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listener = listener
}

func (self *Controller) GetSnapshot() *Snapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// Shows the first page. One that shows or fills a login asks the person to unlock at once.
func (self *Controller) Start() {
	self.do(func() {
		if self.GetSnapshot().StateId != StateStarting {
			return
		}
		if self.isForApprovalKey() {
			// nobody is asked to unlock for what Burner never has
			self.change(func(next *Snapshot) { next.StateId = StateApprovalKey })
			return
		}
		switch self.request.kindId {
		case RequestSetup:
			if self.ready() {
				self.change(func(next *Snapshot) { next.StateId = StateReady })
			}
		case RequestSave:
			self.startSave()
		case RequestPasskey:
			switch {
			case !self.request.es256:
				self.change(func(next *Snapshot) { next.StateId = StateUnsupported })
			case !fill.CheckRpId(self.request.rpId) || len(self.request.userHandle) == 0:
				self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
			default:
				self.unlock()
			}
		case RequestText:
			self.unlock()
		case RequestLogins, RequestCodes, RequestLogin:
			if len(self.origins) == 0 && self.request.rpId == "" {
				self.change(func(next *Snapshot) { next.StateId = StateNoSite })
				return
			}
			self.unlock()
		default:
			self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
		}
	})
}

// Asks the person again, after a no.
func (self *Controller) Unlock() {
	self.do(func() {
		if now := self.GetSnapshot(); now.StateId == StateLocked && !now.Unlocking {
			self.unlock()
		}
	})
}

// Narrows the list to what has every word of query.
func (self *Controller) Search(query string) {
	self.do(func() {
		if self.GetSnapshot().StateId == StateList {
			self.change(func(next *Snapshot) { next.Query = query })
			self.showList()
		}
	})
}

// Takes the row that rowId names: it fills, or on the page of a new login or passkey it is only chosen.
func (self *Controller) Choose(rowId string) {
	self.do(func() {
		chosen, ok := self.targets[rowId]
		if !ok || self.opened == nil {
			return
		}
		switch self.GetSnapshot().StateId {
		case StateList:
			kindId, _, _ := strings.Cut(rowId, " ")
			if kindId == RowAddress || kindId == RowNewAddress {
				self.fillAddress(chosen)
				return
			}
			self.fill(kindId, chosen.login)
		case StateSignUp:
			self.chosenId, self.typed = rowId, false
			self.showSignUp()
		case StatePasskey:
			self.chosenId = rowId
			self.showPasskey()
		}
	})
}

// Opens the page of a new login for the site, with a new address and a drawn password.
func (self *Controller) SignUp() {
	self.do(func() {
		if now := self.GetSnapshot(); now.StateId != StateList || !now.CanSignUp {
			return
		}
		self.chosenId, self.typed = "", false
		self.drawn = MakePassword("")
		self.change(func(next *Snapshot) {
			next.StateId, next.ProblemId = StateSignUp, ""
			next.Username, next.Password = "", self.drawn
		})
		self.showSignUp()
	})
}

// Back from the page of a new login to the list.
func (self *Controller) Back() {
	self.do(func() {
		if self.GetSnapshot().StateId == StateSignUp {
			self.change(func(next *Snapshot) {
				next.StateId, next.ProblemId, next.Username, next.Password = StateList, "", "", ""
			})
			self.showList()
		}
	})
}

// The account's name as the person types it, in place of an address.
func (self *Controller) SetUsername(username string) {
	self.do(func() {
		if self.GetSnapshot().StateId == StateSignUp {
			self.chosenId, self.typed = "", true
			self.change(func(next *Snapshot) { next.Username = username })
			self.showSignUp()
		}
	})
}

func (self *Controller) SetPassword(password string) {
	self.do(func() {
		if self.GetSnapshot().StateId == StateSignUp {
			self.change(func(next *Snapshot) { next.Password = password })
			self.showSignUp()
		}
	})
}

// Draws another password.
func (self *Controller) DrawPassword() {
	self.SetPassword(MakePassword(""))
}

// Saves what the page shows and fills it: a new login, a new passkey, or the password that was typed.
func (self *Controller) Confirm() {
	self.do(func() {
		now := self.GetSnapshot()
		if !now.CanConfirm {
			return
		}
		switch now.StateId {
		case StateSignUp:
			self.confirmSignUp(now)
		case StatePasskey:
			self.confirmPasskey()
		case StateSave:
			saved := &fill.Saved{Title: self.short(self.request.title), Username: self.short(self.request.username), Password: self.request.password}
			if self.save(saved) {
				self.end(&Outcome{KindId: OutcomeSaved})
			}
		}
	})
}

// Ends the request with nothing filled.
func (self *Controller) Cancel() {
	self.do(func() {
		reasonId := CancelPerson
		switch now := self.GetSnapshot(); {
		case now.StateId == StateUnsupported, now.StateId == StateApprovalKey:
			reasonId = CancelUnsupported
		case now.StateId == StateNotSetUp, now.StateId == StateNoSite, now.EmptyId == EmptyNothing, now.ProblemId == ProblemLoginGone:
			reasonId = CancelNotFound
		}
		self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: reasonId})
	})
}

// Ends the page and lets go of everything it read.
func (self *Controller) Close() {
	self.do(self.forget)
	self.do(self.cancel)
}

// --- the calls ---

// Runs call after those before it, none once the page is closed.
func (self *Controller) do(call func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil {
		return
	}
	self.calls = append(self.calls, call)
	if !self.calling {
		self.calling = true
		go self.run()
	}
}

func (self *Controller) run() {
	for {
		call := func() func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if len(self.calls) == 0 || self.ctx.Err() != nil {
				self.calls, self.calling = nil, false
				return nil
			}
			call := self.calls[0]
			self.calls = self.calls[1:]
			return call
		}()
		if call == nil {
			return
		}
		call()
	}
}

func (self *Controller) change(set func(next *Snapshot)) {
	listener := func() Listener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		next := *self.snapshot
		set(&next)
		next.Version += 1
		self.snapshot = &next
		return self.listener
	}()
	if listener != nil {
		listener.Changed()
	}
}

// Ends the request. What was read is let go of first.
func (self *Controller) end(outcome *Outcome) {
	if self.GetSnapshot().StateId == StateDone {
		return
	}
	self.forget()
	self.change(func(next *Snapshot) {
		*next = Snapshot{Version: next.Version, StateId: StateDone, Site: next.Site, Rows: &RowList{}, Outcome: outcome}
	})
}

func (self *Controller) forget() {
	self.unlockId += 1
	if self.closeCopy != nil {
		self.closeCopy()
	}
	self.opened, self.closeCopy, self.targets, self.drawn = nil, nil, nil, ""
}

// --- the unlock ---

// The device's key as fill asks it: the first exchange asks the person, and what was saved since opens by the same unlock
// (DeviceKey keeps it for one request).
type exchanger struct {
	key    DeviceKey
	public *ecdh.PublicKey
}

func (self *exchanger) PublicKey() *ecdh.PublicKey { return self.public }
func (self *exchanger) Curve() ecdh.Curve          { return ecdh.P256() }
func (self *exchanger) ECDH(peer *ecdh.PublicKey) ([]byte, error) {
	unlocked := self.key.SharedSecret(peer.Bytes())
	if unlocked == nil {
		return nil, &unlockError{statusId: UnlockFailed}
	}
	if unlocked.StatusId != UnlockOk || len(unlocked.Secret) == 0 {
		return nil, &unlockError{statusId: unlocked.StatusId}
	}
	return unlocked.Secret, nil
}

// The key said no.
type unlockError struct {
	statusId string
}

func (self *unlockError) Error() string {
	return "not unlocked: " + self.statusId
}

// Whether a copy of the app's is there for this device's key, without asking anybody. False shows StateNotSetUp.
func (self *Controller) ready() bool {
	keys, err := self.store.Keys()
	if err != nil || !slices.Equal(keys.Fill, self.key.PublicKey()) {
		self.change(func(next *Snapshot) { next.StateId, next.Unlocking = StateNotSetUp, false })
		return false
	}
	return true
}

func (self *Controller) unlock() {
	if !self.ready() {
		return
	}
	public, err := ecdh.P256().NewPublicKey(self.key.PublicKey())
	if err != nil {
		self.change(func(next *Snapshot) { next.StateId = StateNotSetUp })
		return
	}
	self.unlockId += 1
	unlockId := self.unlockId
	self.change(func(next *Snapshot) { next.StateId, next.Unlocking, next.ProblemId = StateLocked, true, "" })
	// the person may take as long as they need, and can cancel the page meanwhile
	go func() {
		opened, closeCopy, err := self.store.Open(&exchanger{key: self.key, public: public})
		// taken once: by the page, or where the page is gone, by nobody
		var taken sync.Once
		self.do(func() {
			taken.Do(func() {
				switch {
				case self.unlockId != unlockId:
					if err == nil {
						closeCopy()
					}
				case err != nil:
					self.refused(err)
				default:
					self.opened, self.closeCopy = opened, closeCopy
					self.lockAfter(unlockId)
					self.change(func(next *Snapshot) { next.Unlocking = false })
					self.show()
				}
			})
		})
		context.AfterFunc(self.ctx, func() {
			taken.Do(func() {
				if err == nil {
					closeCopy()
				}
			})
		})
	}()
}

func (self *Controller) refused(err error) {
	var refusal *unlockError
	statusId := UnlockFailed
	if errors.As(err, &refusal) {
		statusId = refusal.statusId
	}
	self.change(func(next *Snapshot) {
		next.Unlocking = false
		switch {
		case refusal == nil || statusId == UnlockNoKey:
			// it opens with no unlock: the app makes another
			next.StateId = StateNotSetUp
		case statusId == UnlockCanceled:
			next.ProblemId = ProblemUnlockCanceled
		case statusId == UnlockLockedOut:
			next.ProblemId = ProblemUnlockLocked
		default:
			next.ProblemId = ProblemUnlockFailed
		}
	})
}

// Locks the page once the unlock is too old. What the person typed goes with it.
func (self *Controller) lockAfter(unlockId int) {
	timer := time.AfterFunc(self.settings.unlockKeep, func() {
		self.do(func() {
			if self.unlockId != unlockId || self.opened == nil {
				return
			}
			self.forget()
			self.change(func(next *Snapshot) {
				*next = Snapshot{Version: next.Version, StateId: StateLocked, Site: next.Site, Rows: &RowList{}}
			})
		})
	})
	context.AfterFunc(self.ctx, func() { timer.Stop() })
}

// The first page after the unlock.
func (self *Controller) show() {
	switch self.request.kindId {
	case RequestLogin:
		self.fillChosen()
	case RequestPasskey:
		if self.holdsExcluded() {
			self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelExcluded})
			return
		}
		self.change(func(next *Snapshot) { next.StateId, next.Username = StatePasskey, self.request.passkeyUser })
		self.showPasskey()
	default:
		self.change(func(next *Snapshot) { next.StateId = StateList })
		self.showList()
	}
}

// --- the list ---

// The page's site as it is shown.
func (self *Controller) site() string {
	host := self.request.rpId
	if 0 < len(self.origins) {
		host = fill.Host(self.origins[0])
	}
	if host == "" {
		return self.request.appName
	}
	if shown, err := idna.Display.ToUnicode(host); err == nil {
		return shown
	}
	return host
}

func (self *Controller) isForSite(login *fill.Login) bool {
	return slices.ContainsFunc(self.origins, func(origin string) bool { return slices.Contains(login.Origins, origin) })
}

// Whether the request is for an approval key alone. ur.io's list still has the passwords that are kept for it.
func (self *Controller) isForApprovalKey() bool {
	return fill.Approves(self.request.rpId) &&
		(self.request.kindId == RequestPasskey || self.request.fillId == FillPasskey || len(self.origins) == 0)
}

// Whether the login's passkey answers the request.
func (self *Controller) passkeyAnswers(login *fill.Login) bool {
	passkey := login.Passkey
	if passkey == nil || fill.Approves(self.request.rpId) || self.request.rpId == "" || passkey.RpId != self.request.rpId || len(self.request.clientDataHash) == 0 {
		return false
	}
	return len(self.request.allowedIds) == 0 ||
		slices.ContainsFunc(self.request.allowedIds, func(id []byte) bool { return string(id) == string(passkey.Id[:]) })
}

func (self *Controller) showList() {
	now := self.GetSnapshot()
	words := strings.Fields(strings.ToLower(now.Query))
	targets := map[string]target{}
	rows := []*Row{}
	more, found := false, false
	add := func(kindId string, key string, title string, detail string, stands target) {
		found = true
		text := strings.ToLower(title + "\n" + detail)
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			return
		}
		if self.settings.maxRowCount <= len(rows) {
			more = true
			return
		}
		row := &Row{Id: kindId + " " + key, KindId: kindId, Title: title, Detail: detail}
		targets[row.Id] = stands
		rows = append(rows, row)
	}
	if self.request.kindId == RequestText {
		self.addAddresses(add, "")
	} else {
		// passkeys first: they need no password and no code
		for _, login := range self.opened.Logins {
			if self.request.kindId == RequestLogins && self.passkeyAnswers(login) {
				add(RowPasskey, login.Id.String(), login.Title, cmp.Or(login.Passkey.UserName, login.Username, login.Address), target{login: login})
			}
		}
		for _, login := range self.opened.Logins {
			if !self.isForSite(login) {
				continue
			}
			switch {
			case self.request.kindId == RequestCodes && login.HasTotp:
				add(RowCode, login.Id.String(), login.Title, cmp.Or(login.Username, login.Address), target{login: login})
			case self.request.kindId == RequestLogins && login.HasPassword:
				add(RowPassword, login.Id.String(), login.Title, cmp.Or(login.Username, login.Address), target{login: login})
			}
		}
	}
	self.targets = targets
	self.change(func(next *Snapshot) {
		next.Rows, next.MoreRows = &RowList{rows: rows}, more
		next.NoNewAddress = self.request.kindId == RequestText && !self.canMakeAddress()
		next.CanSignUp = self.request.kindId == RequestLogins && 0 < len(self.origins)
		next.EmptyId = EmptyNone
		switch {
		case !found:
			next.EmptyId = EmptyNothing
		case len(rows) == 0:
			next.EmptyId = EmptySearch
		}
	})
}

// Whether an address that the app made ahead is left.
func (self *Controller) canMakeAddress() bool {
	return 0 < len(self.opened.Spares) && self.opened.Zone != ""
}

// The addresses that a field can have: a new one first, then those of the member's categories.
func (self *Controller) addAddresses(add func(kindId string, key string, title string, detail string, stands target), site string) {
	if self.canMakeAddress() {
		label := self.opened.Spares[0]
		address := cmp.Or(fill.SiteWord(site), "mail") + "@" + label + "." + self.opened.Zone
		add(RowNewAddress, label, address, "", target{address: address, spare: label})
	}
	for _, address := range self.opened.Addresses {
		add(RowAddress, address, address, "", target{address: address})
	}
}

// --- filling ---

// Fills the one login that was chosen above the keyboard, once its site is found right again.
func (self *Controller) fillChosen() {
	for _, login := range self.opened.Logins {
		if login.Id.String() != self.request.loginId {
			continue
		}
		if self.request.fillId == FillPasskey && self.passkeyAnswers(login) || self.isForSite(login) &&
			(self.request.fillId == FillPassword && login.HasPassword || self.request.fillId == FillCode && login.HasTotp) {
			self.fill(self.request.fillId, login)
			return
		}
	}
	self.change(func(next *Snapshot) { next.StateId, next.ProblemId = StateList, ProblemLoginGone })
	self.showList()
}

func (self *Controller) fill(fillId string, login *fill.Login) {
	secrets, err := self.opened.Secrets(login)
	if err != nil {
		self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
		return
	}
	switch fillId {
	case FillPassword:
		self.end(&Outcome{KindId: OutcomePassword, Username: cmp.Or(login.Username, login.Address), Password: secrets.Password})
	case FillPasskey:
		authenticatorData, signature, err := fill.Assert(secrets.PasskeyKey, login.Passkey.RpId, self.request.clientDataHash, true)
		clear(secrets.PasskeyKey)
		if err != nil {
			self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
			return
		}
		self.end(&Outcome{
			KindId: OutcomePasskey, PasskeyId: slices.Clone(login.Passkey.Id[:]), UserHandle: login.Passkey.UserHandle, RpId: login.Passkey.RpId,
			AuthenticatorData: authenticatorData, Signature: signature, ClientDataHash: self.request.clientDataHash,
		})
	case FillCode:
		self.fillCode(secrets.Totp)
	}
}

func (self *Controller) fillCode(totp *fill.Totp) {
	now := self.settings.now()
	code, until, err := totp.Code(now)
	if err != nil {
		self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
		return
	}
	left := until.Sub(now)
	if self.settings.minCodeLeft <= left || time.Duration(totp.Period)*time.Second <= self.settings.minCodeLeft {
		self.end(&Outcome{KindId: OutcomeCode, Code: code})
		return
	}
	self.change(func(next *Snapshot) { next.WaitingForCode = true })
	unlockId := self.unlockId
	timer := time.AfterFunc(left, func() {
		self.do(func() {
			if self.unlockId != unlockId {
				return
			}
			code, _, err := totp.Code(until)
			if err != nil {
				self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
				return
			}
			self.end(&Outcome{KindId: OutcomeCode, Code: code})
		})
	})
	context.AfterFunc(self.ctx, func() { timer.Stop() })
}

func (self *Controller) fillAddress(chosen target) {
	if chosen.spare != "" && !self.save(&fill.Saved{Address: chosen.address, Spare: chosen.spare}) {
		return
	}
	self.end(&Outcome{KindId: OutcomeText, Text: chosen.address})
}

// --- a new login ---

func (self *Controller) showSignUp() {
	targets := map[string]target{}
	rows := []*Row{}
	self.addAddresses(func(kindId string, key string, title string, detail string, stands target) {
		row := &Row{Id: kindId + " " + key, KindId: kindId, Title: title, Detail: detail}
		if self.settings.maxRowCount <= len(rows) {
			return
		}
		targets[row.Id] = stands
		rows = append(rows, row)
	}, fill.Host(self.origins[0]))
	if self.chosenId == "" && !self.typed && 0 < len(rows) {
		self.chosenId = rows[0].Id
	}
	for _, row := range rows {
		row.Selected = row.Id == self.chosenId
	}
	self.targets = targets
	self.change(func(next *Snapshot) {
		if chosen, ok := targets[self.chosenId]; ok {
			next.Username = chosen.address
		}
		next.Rows, next.MoreRows, next.EmptyId = &RowList{rows: rows}, false, EmptyNone
		next.ProblemId, next.NoNewAddress = "", !self.canMakeAddress()
		switch {
		case strings.TrimSpace(next.Username) == "":
			next.ProblemId = ProblemNoUsername
		case next.Password == "":
			next.ProblemId = ProblemNoPassword
		}
		next.CanConfirm = next.ProblemId == ""
	})
}

func (self *Controller) confirmSignUp(now *Snapshot) {
	saved := &fill.Saved{Username: self.short(strings.TrimSpace(now.Username)), Password: now.Password}
	if chosen, ok := self.targets[self.chosenId]; ok {
		saved.Address, saved.Spare = chosen.address, chosen.spare
	}
	if self.save(saved) {
		self.end(&Outcome{KindId: OutcomePassword, Username: saved.Username, Password: saved.Password})
	}
}

// Keeps saved for the app, under this request's id. Nothing is filled that was not kept: a site would know a password that
// the person has nowhere.
func (self *Controller) save(saved *fill.Saved) bool {
	saved.Id, saved.Made = self.savedId, self.settings.now().UnixMilli()
	if saved.Spare != "" {
		// the id that the vault gives the login of this label, so a passkey for it can name it at once
		saved.Id = fill.LabelId(saved.Spare)
	}
	if saved.Origin == "" && 0 < len(self.origins) {
		saved.Origin = self.origins[0]
	}
	if saved.Title == "" && saved.Origin == "" {
		saved.Title = self.short(self.request.appName)
	}
	err := self.store.Save(saved)
	if err == nil {
		return true
	}
	self.change(func(next *Snapshot) {
		next.ProblemId = ProblemNotSaved
		if errors.Is(err, fill.ErrSavedFull) {
			next.ProblemId = ProblemFull
		}
	})
	return false
}

// text within what the vault keeps of a name, whole letters.
func (self *Controller) short(text string) string {
	for end := min(len(text), self.settings.maxNameByteCount); 0 < end; end -= 1 {
		if end == len(text) || utf8.RuneStart(text[end]) {
			return strings.ToValidUTF8(text[:end], "")
		}
	}
	return ""
}

func (self *Controller) startSave() {
	if !self.ready() {
		return
	}
	self.change(func(next *Snapshot) {
		next.StateId, next.Username, next.Password = StateSave, self.request.username, self.request.password
		if next.Password == "" {
			next.ProblemId = ProblemNoPassword
		}
		next.CanConfirm = next.Password != ""
	})
}

// --- a new passkey ---

// Whether a login has one of the passkeys that must not stand.
func (self *Controller) holdsExcluded() bool {
	return slices.ContainsFunc(self.opened.Logins, func(login *fill.Login) bool {
		return login.Passkey != nil && login.Passkey.RpId == self.request.rpId &&
			slices.ContainsFunc(self.request.excludedIds, func(id []byte) bool { return string(id) == string(login.Passkey.Id[:]) })
	})
}

// Whether login has a passkey of the very account that the new one is for, whose place the new one takes: a site keeps one
// for each account and authenticator (WebAuthn §6.3.2).
func (self *Controller) replaces(login *fill.Login) bool {
	return login != nil && login.Passkey != nil && login.Passkey.RpId == self.request.rpId &&
		string(login.Passkey.UserHandle) == string(self.request.userHandle)
}

// The logins that the passkey can go into: the one whose passkey it replaces, else those of the site without a passkey, the
// one of the same name first; and a login of its own.
func (self *Controller) showPasskey() {
	targets := map[string]target{}
	rows := []*Row{}
	add := func(kindId string, login *fill.Login) {
		row := &Row{Id: kindId, KindId: kindId, Title: self.site(), Detail: self.request.passkeyUser}
		if login != nil {
			row = &Row{Id: kindId + " " + login.Id.String(), KindId: kindId, Title: login.Title, Detail: cmp.Or(login.Username, login.Address)}
		}
		targets[row.Id] = target{login: login}
		rows = append(rows, row)
	}
	replacing, others := (*fill.Login)(nil), []*fill.Login{}
	for _, login := range self.opened.Logins {
		if self.replaces(login) {
			replacing = login
			break
		}
		if login.Passkey == nil && fill.HoldsRpId(login.Origins, self.request.rpId) {
			others = append(others, login)
		}
	}
	if replacing != nil {
		add(RowLogin, replacing)
	} else {
		sameName := func(login *fill.Login) int {
			if name := self.request.passkeyUser; name != "" && (login.Username == name || login.Address == name) {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(others, func(a *fill.Login, b *fill.Login) int { return sameName(a) - sameName(b) })
		same := 0 < len(others) && sameName(others[0]) == 0
		for _, login := range others[:min(len(others), self.settings.maxRowCount-1)] {
			add(RowLogin, login)
		}
		add(RowNewLogin, nil)
		if self.chosenId == "" && !same {
			self.chosenId = RowNewLogin
		}
	}
	if _, ok := targets[self.chosenId]; !ok {
		self.chosenId = rows[0].Id
	}
	for _, row := range rows {
		row.Selected = row.Id == self.chosenId
	}
	self.targets = targets
	self.change(func(next *Snapshot) {
		next.Rows, next.CanConfirm, next.Replaces = &RowList{rows: rows}, true, replacing != nil
	})
}

func (self *Controller) confirmPasskey() {
	made, err := fill.NewPasskey()
	if err != nil {
		self.end(&Outcome{KindId: OutcomeCanceled, ReasonId: CancelFailed})
		return
	}
	defer clear(made.PrivateKey)
	saved := &fill.Saved{Username: self.short(self.request.passkeyUser), Origin: "https://" + self.request.rpId, Passkey: &fill.SavedPasskey{
		LoginPasskey: fill.LoginPasskey{RpId: self.request.rpId, Id: made.Id, UserHandle: self.request.userHandle, UserName: self.short(self.request.passkeyUser)},
		PrivateKey:   made.PrivateKey,
	}}
	if login := self.targets[self.chosenId].login; login != nil {
		saved.LoginId, saved.Passkey.Replace = login.Id, self.replaces(login)
	}
	// kept before the site hears of it: a passkey that only the site knows locks the person out
	if !self.save(saved) {
		return
	}
	authenticatorData, attestationObject := made.Register(self.request.rpId, true)
	self.end(&Outcome{
		KindId: OutcomeRegistered, PasskeyId: slices.Clone(made.Id[:]), RpId: self.request.rpId, ClientDataHash: self.request.clientDataHash,
		AuthenticatorData: authenticatorData, AttestationObject: attestationObject,
	})
}
