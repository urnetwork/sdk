package fillkit

// What the page shows (Snapshot.StateId).
const (
	// Nothing was asked yet: Start comes first.
	StateStarting = "starting"
	// The person has to unlock, or is being asked now where Unlocking is true.
	StateLocked = "locked"
	// The logins, the codes or the addresses of Rows.
	StateList = "list"
	// A new login for the site.
	StateSignUp = "sign_up"
	// A new passkey, to confirm.
	StatePasskey = "passkey"
	// A password that was typed, to confirm.
	StateSave = "save"
	// Filling is on, and the person can go back to where they were.
	StateReady = "ready"
	// There is no copy of the logins that opens here: the person opens the app once.
	StateNotSetUp = "not_set_up"
	// The app that asks has tied itself to no website, so no login can be told to be for it.
	StateNoSite = "no_site"
	// The site wants a passkey of a kind that isn't made here.
	StateUnsupported = "unsupported"
	// The passkey is an approval key of ur.io's, which stays with the device's own unlock: Burner neither makes nor uses it.
	StateApprovalKey = "approval_key"
	// It is over: Outcome says how.
	StateDone = "done"
)

// What went wrong last (Snapshot.ProblemId), "" for nothing.
const (
	ProblemUnlockCanceled = "unlock_canceled"
	ProblemUnlockLocked   = "unlock_locked_out"
	ProblemUnlockFailed   = "unlock_failed"
	// It was not saved, so nothing was filled.
	ProblemNotSaved = "not_saved"
	// So much waits for the app that nothing more is saved: the person opens the app.
	ProblemFull = "full"
	// The site doesn't take the address or the password as they are typed.
	ProblemNoUsername = "no_username"
	ProblemNoPassword = "no_password"
	// The login that was chosen above the keyboard is gone, or is not this site's any more.
	ProblemLoginGone = "login_gone"
)

// Why Rows is empty (Snapshot.EmptyId).
const (
	EmptyNone = ""
	// Burner has nothing for this site.
	EmptyNothing = "nothing"
	// Nothing matches what was typed.
	EmptySearch = "search"
)

// What a Row fills.
const (
	RowPassword = FillPassword
	RowPasskey  = FillPasskey
	RowCode     = FillCode
	RowAddress  = "address"
	// An address that was made ahead, given out now.
	RowNewAddress = "new_address"
	// A login that a new passkey goes into.
	RowLogin = "login"
	// A login of its own.
	RowNewLogin = "new_login"
)

// One choice. Immutable.
type Row struct {
	// What Choose takes.
	Id     string
	KindId string
	Title  string
	// The account's name or the address, "" for none.
	Detail   string
	Selected bool
}

// Rows in their order. Immutable.
type RowList struct {
	rows []*Row
}

func (self *RowList) Len() int {
	return len(self.rows)
}

// Nil past the end.
func (self *RowList) Get(index int) *Row {
	if index < 0 || len(self.rows) <= index {
		return nil
	}
	return self.rows[index]
}

// The page now. Immutable. Version rises with every change.
type Snapshot struct {
	Version   int64
	StateId   string
	ProblemId string
	// The device is asking the person now.
	Unlocking bool
	// The site or the app that the request is for, as it is shown: a host name, an app's name, or "".
	Site string

	Rows *RowList
	// There are more than Rows shows: the person types to find the others.
	MoreRows bool
	EmptyId  string
	Query    string
	// A new login can be made for this site.
	CanSignUp bool
	// The addresses that the app made ahead are used up: it makes more the next time it is open.
	NoNewAddress bool

	// StateSignUp's and StateSave's fields. Rows holds the addresses that a new login can have.
	Username   string
	Password   string
	CanConfirm bool
	// StatePasskey: the login that is chosen has a passkey of this account, and the new one takes its place.
	Replaces bool
	// A code is a few seconds from its end, and the next one is filled as it begins.
	WaitingForCode bool

	// Set in StateDone.
	Outcome *Outcome
}

// What the extension hands to the system (Outcome.KindId).
const (
	OutcomePassword = "password"
	OutcomePasskey  = "passkey"
	OutcomeCode     = "code"
	OutcomeText     = "text"
	// A new passkey.
	OutcomeRegistered = "registered"
	OutcomeSaved      = "saved"
	// Nothing: ReasonId says why.
	OutcomeCanceled = "canceled"
)

// Why nothing was filled (Outcome.ReasonId), which the extension tells the system in its own words.
const (
	CancelPerson = "person"
	// The site asked for no new passkey where one of these stands.
	CancelExcluded    = "excluded"
	CancelNotFound    = "not_found"
	CancelUnsupported = "unsupported"
	CancelFailed      = "failed"
)

// How a request ended. Only the fields of its kind are set.
type Outcome struct {
	KindId   string
	ReasonId string

	Username string
	Password string
	Code     string
	Text     string

	PasskeyId         []byte
	UserHandle        []byte
	AuthenticatorData []byte
	Signature         []byte
	AttestationObject []byte
	RpId              string
	ClientDataHash    []byte
}
