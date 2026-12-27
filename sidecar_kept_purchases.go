//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_kept_purchases.go -- how the plan sheets and the page of a Team keep a purchase
// that is under way on this device (local_state_kept_purchases.go), so that nothing is
// sold twice when the app ends at any moment:
//
//   - A payment is kept before anything that can take money: a page, an invoice, the
//     store's sheet, or a change that charges at once. What can't be kept isn't opened
//     (SidecarComputeErrorNotKept), and nothing was charged.
//   - It is one payment for the person in a network, however many controllers, windows or
//     tabs there are. One that finds another's under way shows that one and opens
//     nothing.
//   - It goes when its end is known, and not before. One that another controller ended, or
//     the person erased, is not written again.
//
// Each payment has a name of its own, so no controller writes over another's. The controller
// says what is to be kept after each of its actions (keep) and before each step that can
// take money (hold), and reads what an earlier one left (found).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The beginnings of the payments' names, and the names of what there is one of.
const (
	sidecarKeptComputePayment = "compute-"
	sidecarKeptTeamPayment    = "team-"
	sidecarKeptSeats          = "seats"
	sidecarKeptDraft          = "draft"
	sidecarKeptSuggestion     = "suggestion"
	sidecarKeptChange         = "plan-change"
)

var (
	errKeptPurchaseText    = errors.New("the payment can't be written down")
	errKeptPurchaseNowhere = errors.New("there is no place to keep the payment")
)

// A new payment's name.
func newSidecarKeptName(kind string) string {
	name := make([]byte, 16)
	_, _ = rand.Read(name)
	return kind + hex.EncodeToString(name)
}

// What one controller keeps. nil keeps nothing, where nobody is signed in or there is no
// place for it, as in a browser that gives the page no storage: then nothing is sold
// either. For the view's goroutine alone.
type sidecarKeptPurchases struct {
	store    keptPurchaseStore
	owner    keptPurchaseOwner
	memberId string
	// what of it is this controller's, by name, as it was last read or written
	held map[string]string
	// the payments of it that ended somewhere else: they are not written again
	ended map[string]bool
}

// The purchases of the person signed in to api.
func newSidecarKeptPurchases(api *Api) *sidecarKeptPurchases {
	if api == nil {
		return nil
	}
	person := sidecarComputeApiPersonOf(api)
	return newSidecarKeptPurchasesOf(api.keptPurchaseStore(), keptPurchaseOwner{networkId: person.networkId, userId: person.userId}, person.memberId)
}

func newSidecarKeptPurchasesOf(store keptPurchaseStore, owner keptPurchaseOwner, memberId string) *sidecarKeptPurchases {
	if store == nil || !owner.valid() {
		return nil
	}
	return &sidecarKeptPurchases{store: store, owner: owner, memberId: memberId, held: map[string]string{}, ended: map[string]bool{}}
}

// The beginning of what is kept. age is how long after startMillis it says nothing any
// more, 0 for never.
func (self *sidecarKeptPurchases) head(startMillis int64, age time.Duration) keptPurchaseHead {
	head := keptPurchaseHead{}
	if self != nil {
		head.MemberId = self.memberId
	}
	if 0 < age {
		head.UntilMillis = startMillis + age.Milliseconds()
	}
	return head
}

func newSidecarKeptPurchase(value any) keptPurchase {
	encoded, err := json.Marshal(value)
	if err != nil {
		return keptPurchase{}
	}
	return keptPurchase{text: string(encoded)}
}

// What is kept of the person and isn't this controller's: what an earlier one left, or
// another window has. What says nothing any more, of anybody, is removed first.
func (self *sidecarKeptPurchases) found() (map[string]string, error) {
	if self == nil {
		return nil, nil
	}
	nowMillis := time.Now().UnixMilli()
	_ = self.store.erase(func(_ keptPurchaseOwner, _ string, head keptPurchaseHead) bool {
		return 0 < head.UntilMillis && head.UntilMillis < nowMillis
	})
	kept, err := self.store.read(self.owner)
	for name := range kept {
		if _, held := self.held[name]; held || self.ended[name] {
			delete(kept, name)
		}
	}
	return kept, err
}

// Takes what found gave under name as this controller's.
func (self *sidecarKeptPurchases) take(name string, text string) {
	self.held[name] = text
}

// Removes what found gave under name, which says nothing.
func (self *sidecarKeptPurchases) drop(name string) {
	_ = self.store.remove(self.owner, name)
}

// Has now, by name, be all that is kept of this controller's. What can't be written is
// tried again at the next call.
func (self *sidecarKeptPurchases) keep(now map[string]keptPurchase) {
	if self == nil {
		return
	}
	for name := range self.held {
		if _, ok := now[name]; !ok && self.store.remove(self.owner, name) == nil {
			delete(self.held, name)
		}
	}
	for name, purchase := range now {
		if held := self.held[name]; held != purchase.text && purchase.text != "" && !self.ended[name] {
			self.write(name, held, purchase)
		}
	}
}

func (self *sidecarKeptPurchases) write(name string, held string, purchase keptPurchase) {
	ok, err := self.store.swap(self.owner, name, held, purchase)
	if err == nil && !ok {
		// another controller wrote it meanwhile
		kept, readErr := self.store.read(self.owner)
		if readErr != nil {
			return
		}
		if kept[name] == "" && held != "" && sidecarKeptIsPayment(name) {
			self.ended[name] = true
			delete(self.held, name)
			return
		}
		ok, err = self.store.swap(self.owner, name, kept[name], purchase)
	}
	if ok && err == nil {
		self.held[name] = purchase.text
	}
}

func sidecarKeptIsPayment(name string) bool {
	return strings.HasPrefix(name, sidecarKeptComputePayment) || strings.HasPrefix(name, sidecarKeptTeamPayment) || name == sidecarKeptSeats
}

// Keeps a payment before it can take money. False where it must not go on: another
// controller moved this very payment, or has one of the same kind under way, as underWay
// tells from its text. An error where the device can't keep it. In both cases nothing of
// this one stays.
func (self *sidecarKeptPurchases) hold(name string, kind string, purchase keptPurchase, underWay func(text string) bool) (bool, error) {
	if self == nil {
		return false, errKeptPurchaseNowhere
	}
	if purchase.text == "" {
		return false, errKeptPurchaseText
	}
	ok, err := self.store.swap(self.owner, name, self.held[name], purchase)
	if err != nil {
		// what was there stays held, and goes with the payment
		return false, err
	}
	if !ok {
		delete(self.held, name)
		return false, nil
	}
	self.held[name] = purchase.text
	// written first and looked for then, so of two at once at most one goes on
	others, err := self.found()
	if err == nil {
		for other, text := range others {
			if strings.HasPrefix(other, kind) && underWay(text) {
				ok = false
			}
		}
	}
	if err != nil || !ok {
		self.drop(name)
		delete(self.held, name)
		return false, err
	}
	return true, nil
}

// Takes the payment under name, which goes on by itself, for this controller alone. False
// where another one went on with it, or it was erased.
func (self *sidecarKeptPurchases) claim(name string) bool {
	if self == nil || self.held[name] == "" {
		return true
	}
	ok, err := self.store.swap(self.owner, name, self.held[name], keptPurchase{})
	if err != nil {
		return false
	}
	delete(self.held, name)
	if !ok {
		self.ended[name] = true
	}
	return ok
}
