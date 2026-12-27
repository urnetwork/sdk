//go:build !sidecar_page

package sdk

// local_state_kept_purchases.go -- where this device keeps the purchases that are
// under way, and what was left of the plan sheets with them. The plan sheets and the
// page of a Team write and read it (sidecar_kept_purchases.go), and no app does.
//
// It is kept by the network and the person, their user id, as the sign-in names both.
// The same person is found again before their Sidecar opens and after it, and when the
// network becomes a Team, for their user id stays. A membership is new at each join, so
// it is no part of whose it is: it is beside it, for the erase of what one membership
// left on a phone.
//
// Each thing has a file of its own in the network space's local state, whole or not
// there. A payment is on the disk when its write returns, since a page or a store's
// sheet opens after it. A sign-out keeps the files: a payment that may have charged is
// not forgotten by it. They go when the payment's end is known, when the network or the
// account is deleted, and when the person erases this device's data. ur.io keeps the
// same in the browser (local_state_kept_purchases_js.go).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
)

// The files' names: this, the network, the user and the thing's own name, with a dot
// between them. No id and no name has one.
const keptPurchaseFilePrefix = ".kept_purchase."

// The network of an account or a Team that was deleted takes nothing any more.
var errKeptPurchaseEnded = errors.New("the network was deleted, and nothing is kept for it")

// Whose purchases they are.
type keptPurchaseOwner struct {
	networkId string
	userId    string
}

func (self keptPurchaseOwner) valid() bool {
	for _, id := range []string{self.networkId, self.userId} {
		if parsed, err := connect.ParseId(id); err != nil || parsed.String() != id {
			return false
		}
	}
	return true
}

// Whether it is owner, or the person of every network where it names none.
func (self keptPurchaseOwner) names(owner keptPurchaseOwner) bool {
	return self.userId == owner.userId && (self.networkId == "" || self.networkId == owner.networkId)
}

// One thing that is kept.
type keptPurchase struct {
	// JSON that begins with a keptPurchaseHead, "" for nothing
	text string
	// it is no payment: it survives the app's end, and may be lost with the power
	draft bool
	// it goes on by itself after a sign-in, so on ur.io it is the tab's alone: two tabs
	// never go on with one payment
	tab bool
}

// What each kept text says of itself.
type keptPurchaseHead struct {
	// the person's membership when it was written, their user id in a network of their own
	MemberId string `json:"member_id"`
	// from when it says nothing any more, 0 for never
	UntilMillis int64 `json:"until_millis"`
}

func keptPurchaseHeadOf(text string) keptPurchaseHead {
	head := keptPurchaseHead{}
	_ = json.Unmarshal([]byte(text), &head)
	return head
}

// Safe for concurrent use.
type keptPurchaseStore interface {
	// What is kept of owner, by name.
	read(owner keptPurchaseOwner) (map[string]string, error)
	// Keeps now under name in the place of was, "" for nothing. False, with nothing
	// changed, where something else is there: another window or another controller moved
	// it. A payment stays through a loss of power once this returns.
	swap(owner keptPurchaseOwner, name string, was string, now keptPurchase) (bool, error)
	remove(owner keptPurchaseOwner, name string) error
	// Removes everything of which gone says so.
	erase(gone func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool) error
	// Removes everything of owner, and keeps nothing for them again: the network, or with
	// no network named the account, was deleted.
	end(owner keptPurchaseOwner) error
}

// Keeps the purchases of who signs in to this Api in store.
func (self *Api) setKeptPurchaseStore(store keptPurchaseStore) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.keptPurchases = store
}

// nil where this process has no place to keep them.
func (self *Api) keptPurchaseStore() keptPurchaseStore {
	store := func() keptPurchaseStore {
		self.mutex.Lock()
		defer self.mutex.Unlock()
		return self.keptPurchases
	}()
	if store == nil {
		return pageKeptPurchaseStore()
	}
	return store
}

// Removes what is kept of purchases of the network that byJwt's person had deleted, or of
// all their networks where it was their account. A file that stays is of a network that
// nobody signs in to again, so the answer to the deletion doesn't wait for it.
func (self *Api) endKeptPurchases(byJwt string, account bool) {
	store := self.keptPurchaseStore()
	claims, ok := unverifiedCredentialClaims(byJwt)
	if store == nil || !ok {
		return
	}
	owner := keptPurchaseOwner{}
	owner.userId, _ = claims["user_id"].(string)
	if !account {
		if owner.networkId, _ = claims["network_id"].(string); owner.networkId == "" {
			return
		}
	}
	if owner.userId != "" {
		_ = store.end(owner)
	}
}

// Whose and which one text names, false for none, as for a file that a write left.
func keptPurchaseNameOf(prefix string, text string) (owner keptPurchaseOwner, name string, ok bool) {
	rest, ok := strings.CutPrefix(text, prefix)
	parts := strings.Split(rest, ".")
	if !ok || len(parts) != 3 {
		return owner, "", false
	}
	owner = keptPurchaseOwner{networkId: parts[0], userId: parts[1]}
	return owner, parts[2], parts[2] != "" && owner.valid()
}

func keptPurchaseNameFor(prefix string, owner keptPurchaseOwner, name string) string {
	return prefix + strings.Join([]string{owner.networkId, owner.userId, name}, ".")
}

// -- the local state's

// The kept purchases of a network space.
type localKeptPurchases struct {
	*LocalState
}

func (self *LocalState) keptPurchases() keptPurchaseStore {
	return localKeptPurchases{LocalState: self}
}

func (self localKeptPurchases) path(owner keptPurchaseOwner, name string) string {
	return filepath.Join(self.localStorageDir, keptPurchaseNameFor(keptPurchaseFilePrefix, owner, name))
}

// Calls each with every kept file. authStateLock is held.
func (self localKeptPurchases) eachWithLock(each func(owner keptPurchaseOwner, name string) error) error {
	entries, err := os.ReadDir(self.localStorageDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	errs := []error{}
	for _, entry := range entries {
		if owner, name, ok := keptPurchaseNameOf(keptPurchaseFilePrefix, entry.Name()); ok {
			errs = append(errs, each(owner, name))
		} else if strings.HasPrefix(entry.Name(), keptPurchaseFilePrefix) {
			// what a write left when the app ended in it
			errs = append(errs, removeKeptPurchaseFile(filepath.Join(self.localStorageDir, entry.Name())))
		}
	}
	return errors.Join(errs...)
}

// "" for nothing. authStateLock is held.
func (self localKeptPurchases) textWithLock(owner keptPurchaseOwner, name string) (string, error) {
	data, err := os.ReadFile(self.path(owner, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// See keptPurchaseStore.
func (self localKeptPurchases) read(owner keptPurchaseOwner) (map[string]string, error) {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	kept := map[string]string{}
	err := self.eachWithLock(func(keptOwner keptPurchaseOwner, name string) error {
		if keptOwner != owner {
			return nil
		}
		text, err := self.textWithLock(owner, name)
		if text != "" {
			kept[name] = text
		}
		return err
	})
	return kept, err
}

// See keptPurchaseStore.
func (self localKeptPurchases) swap(owner keptPurchaseOwner, name string, was string, now keptPurchase) (bool, error) {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	text, err := self.textWithLock(owner, name)
	if err != nil || text != was {
		return false, err
	}
	switch {
	case text == now.text:
		return true, nil
	case now.text == "":
		err = self.removeWithLock(owner, name)
	case slices.ContainsFunc(self.keptPurchasesEnded, func(ended keptPurchaseOwner) bool { return ended.names(owner) }):
		err = errKeptPurchaseEnded
	case now.draft:
		err = self.writeDraftWithLock(owner, name, now.text)
	default:
		err = self.writePreferenceBytesWithLock(keptPurchaseNameFor(keptPurchaseFilePrefix, owner, name), []byte(now.text))
	}
	return err == nil, err
}

// Whole or not at all, as each key is typed: with no wait for the disk. authStateLock is
// held.
func (self localKeptPurchases) writeDraftWithLock(owner keptPurchaseOwner, name string, text string) error {
	path := self.path(owner, name)
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(text), LocalStorageFilePermissions); err != nil {
		return errors.Join(err, removeKeptPurchaseFile(temp))
	}
	if err := os.Rename(temp, path); err != nil {
		return errors.Join(err, removeKeptPurchaseFile(temp))
	}
	return nil
}

func removeKeptPurchaseFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// authStateLock is held.
func (self localKeptPurchases) removeWithLock(owner keptPurchaseOwner, name string) error {
	return removeKeptPurchaseFile(self.path(owner, name))
}

// See keptPurchaseStore.
func (self localKeptPurchases) remove(owner keptPurchaseOwner, name string) error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.removeWithLock(owner, name)
}

// See keptPurchaseStore.
func (self localKeptPurchases) erase(gone func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool) error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.eraseWithLock(gone)
}

// What can't be read says nothing of itself, and goes by its owner alone. authStateLock
// is held.
func (self localKeptPurchases) eraseWithLock(gone func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool) error {
	return self.eachWithLock(func(owner keptPurchaseOwner, name string) error {
		text, _ := self.textWithLock(owner, name)
		if !gone(owner, name, keptPurchaseHeadOf(text)) {
			return nil
		}
		return self.removeWithLock(owner, name)
	})
}

// See keptPurchaseStore.
func (self localKeptPurchases) end(owner keptPurchaseOwner) error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	self.keptPurchasesEnded = append(self.keptPurchasesEnded, owner)
	return self.eraseWithLock(func(keptOwner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool {
		return owner.names(keptOwner)
	})
}
