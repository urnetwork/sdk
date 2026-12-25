//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_end.go -- "Done with this login" on a category's screen
// (DESIGN-UI.md UI-157): unsubscribe from the site's own lists, burn the address
// and put the login in Trash for 30 days, on one sheet and after one unlock.
//
//   - The sheet says before the tap which of the three it will do. EndLogin names
//     the version of it that the person read, and does nothing for another.
//   - A step that failed says so. A failed unsubscribe doesn't stop the burn; a
//     burn that fails keeps the login, and the same button goes on from there.
//   - An act that runs goes on when the sheet closes or the screen hides.
//   - Trash shows a login's name and address alone. Put back asks for no unlock.

// The unlock for the end of a login (SidecarMailUnlock.Secret), beside the ones
// that show a secret. Keep it untyped so gomobile exports it on every app
// platform.
const SidecarMailSecretEnd = "end"

// Where a step of SidecarMailLoginEnd stands. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailEndWaiting = "waiting"
	SidecarMailEndWorking = "working"
	SidecarMailEndDone    = "done"
	SidecarMailEndFailed  = "failed"
	// there is nothing to do for it, and no line of it is drawn
	SidecarMailEndSkipped = "skipped"
)

// Why the site's list wasn't left (SidecarMailLoginEnd.UnsubscribeReasonId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the site said no
	SidecarMailEndReasonRefused = "refused"
	// it was asked and gave no answer: it may have happened
	SidecarMailEndReasonNoAnswer = "no_answer"
	// nothing left this device
	SidecarMailEndReasonOffline = "offline"
)

// The sheet that ends one login: before the tap what it will do, and from then on
// what each step came to.
type SidecarMailLoginEnd struct {
	EntryId string `json:"entry_id"`
	// rises where what the person reads here changed, for EndLogin
	Version int64 `json:"version"`
	// of what it will do
	Read *SidecarReadState `json:"read"`
	// what the login is called, "" for one with no name
	Site string `json:"site"`
	// its page, for Open; "" where it has none
	SiteUrl string `json:"site_url"`
	Address string `json:"address"`
	// the other logins that use the address, which then stays; empty for none
	KeptFor *StringList `json:"kept_for"`
	// the lists of the site's own that it leaves
	ListCount int `json:"list_count"`
	// EndLogin works: before the tap, and again after a step that failed
	CanEnd bool `json:"can_end"`
	// each a SidecarMailEnd* value, in this order
	Unsubscribe string `json:"unsubscribe"`
	Burn        string `json:"burn"`
	Delete      string `json:"delete"`
	// a SidecarMailEndReason* value, "" where the unsubscribe didn't fail
	UnsubscribeReasonId string `json:"unsubscribe_reason_id"`
	// of the whole act, none before the tap
	Task *SidecarMailTask `json:"task"`
}

// A login in Trash.
type SidecarMailTrashedLogin struct {
	// the vault entry's id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// "" for one with none
	Name    string `json:"name"`
	Address string `json:"address"`
	// when it is deleted for good
	EndsMillis int64 `json:"ends_millis"`
	// PutBack works
	CanPutBack bool `json:"can_put_back"`
}

func (self *SidecarMailTrashedLogin) rowKey() string {
	return self.Key
}

func (self *SidecarMailTrashedLogin) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailTrashedLoginList struct {
	exportedList[*SidecarMailTrashedLogin]
}

func NewSidecarMailTrashedLoginList() *SidecarMailTrashedLoginList {
	return &SidecarMailTrashedLoginList{
		exportedList: *newExportedList[*SidecarMailTrashedLogin](),
	}
}

// Opens the sheet for a login and reads what ending it will do; again to read it
// again. Only for one whose CanEnd is true.
func (self *SidecarMailCategoryViewController) ReviewEnd(entryId string) {
}

// Ends the login, as the person confirmed it on the sheet with this version. For
// another version it only reads the sheet again. After a failure it goes on with
// what is left.
func (self *SidecarMailCategoryViewController) EndLogin(entryId string, version int64) {
}

// Closes the sheet. An act that runs goes on.
func (self *SidecarMailCategoryViewController) CloseEnd() {
}

// Takes a login out of Trash. Its address stays burned.
func (self *SidecarMailCategoryViewController) PutBack(entryId string) {
}
