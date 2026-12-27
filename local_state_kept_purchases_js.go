//go:build !sidecar_page

package sdk

// local_state_kept_purchases_js.go -- where ur.io keeps the purchases that are under way
// (local_state_kept_purchases.go), since a page's network space has no local state: in the
// browser's own storage, so a page that a payment left finds it again, and so does another
// tab. One that waits for a sign-in goes on by itself, and stays in the tab's storage.
//
// The page removes all of it at a sign-out, by the names' beginning, for a browser can be
// shared.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall/js"
)

const keptPurchasePagePrefix = "ur_kept_purchase."

// The browser's and the tab's, by their names on the page.
var keptPurchasePageStorages = []string{"localStorage", "sessionStorage"}

var errKeptPurchaseNoStorage = errors.New("the browser keeps nothing for this page")

type pageKeptPurchases struct {
	stateLock sync.Mutex
	ended     []keptPurchaseOwner
}

var thePageKeptPurchases = &pageKeptPurchases{}

// nil where the browser gives the page no storage, as a worker and a program outside a
// browser have none.
func pageKeptPurchaseStore() keptPurchaseStore {
	for _, name := range keptPurchasePageStorages {
		if _, err := newKeptPurchaseStorage(name); err != nil {
			return nil
		}
	}
	return thePageKeptPurchases
}

// One of the page's storages. Each use of it can throw: with cookies blocked, or full.
type keptPurchaseStorage struct {
	storage js.Value
}

func newKeptPurchaseStorage(name string) (storage keptPurchaseStorage, err error) {
	// a getter that throws ends the program, where a call that does is an error
	value, err := keptPurchaseCall(js.Global().Get("Reflect"), "get", js.Global(), name)
	if err != nil {
		return storage, err
	}
	if value.Type() != js.TypeObject {
		return storage, errKeptPurchaseNoStorage
	}
	return keptPurchaseStorage{storage: value}, nil
}

func keptPurchaseCall(object js.Value, method string, args ...any) (result js.Value, err error) {
	defer func() {
		if thrown := recover(); thrown != nil {
			err = fmt.Errorf("the page's storage: %v", thrown)
		}
	}()
	return object.Call(method, args...), nil
}

// "" for nothing.
func (self keptPurchaseStorage) text(key string) (string, error) {
	value, err := keptPurchaseCall(self.storage, "getItem", key)
	if err != nil || value.Type() != js.TypeString {
		return "", err
	}
	return value.String(), nil
}

func (self keptPurchaseStorage) set(key string, text string) error {
	_, err := keptPurchaseCall(self.storage, "setItem", key, text)
	return err
}

func (self keptPurchaseStorage) remove(key string) error {
	_, err := keptPurchaseCall(self.storage, "removeItem", key)
	return err
}

func (self keptPurchaseStorage) keys() ([]string, error) {
	value, err := keptPurchaseCall(js.Global().Get("Object"), "keys", self.storage)
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for i := range value.Length() {
		if key := value.Index(i).String(); strings.HasPrefix(key, keptPurchasePagePrefix) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// Calls each with every kept purchase and the storage it is in. stateLock is held.
func (self *pageKeptPurchases) eachWithLock(each func(storage keptPurchaseStorage, key string, owner keptPurchaseOwner, name string) error) error {
	errs := []error{}
	for _, storageName := range keptPurchasePageStorages {
		storage, err := newKeptPurchaseStorage(storageName)
		if err != nil {
			return err
		}
		keys, err := storage.keys()
		if err != nil {
			return err
		}
		for _, key := range keys {
			if owner, name, ok := keptPurchaseNameOf(keptPurchasePagePrefix, key); ok {
				errs = append(errs, each(storage, key, owner, name))
			}
		}
	}
	return errors.Join(errs...)
}

// See keptPurchaseStore.
func (self *pageKeptPurchases) read(owner keptPurchaseOwner) (map[string]string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	kept := map[string]string{}
	err := self.eachWithLock(func(storage keptPurchaseStorage, key string, keptOwner keptPurchaseOwner, name string) error {
		if keptOwner != owner {
			return nil
		}
		text, err := storage.text(key)
		if text != "" && kept[name] == "" {
			kept[name] = text
		}
		return err
	})
	return kept, err
}

// See keptPurchaseStore.
func (self *pageKeptPurchases) swap(owner keptPurchaseOwner, name string, was string, now keptPurchase) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	browser, err := newKeptPurchaseStorage(keptPurchasePageStorages[0])
	if err != nil {
		return false, err
	}
	tab, err := newKeptPurchaseStorage(keptPurchasePageStorages[1])
	if err != nil {
		return false, err
	}
	key := keptPurchaseNameFor(keptPurchasePagePrefix, owner, name)
	text, err := browser.text(key)
	if err == nil && text == "" {
		text, err = tab.text(key)
	}
	if err != nil || text != was {
		return false, err
	}
	if now.text == "" {
		err = errors.Join(browser.remove(key), tab.remove(key))
		return err == nil, err
	}
	if slices.ContainsFunc(self.ended, func(ended keptPurchaseOwner) bool { return ended.names(owner) }) {
		return false, errKeptPurchaseEnded
	}
	place, other := browser, tab
	if now.tab {
		place, other = tab, browser
	}
	if err := place.set(key, now.text); err != nil {
		return false, err
	}
	// one that stayed there says less, and is read after it
	_ = other.remove(key)
	return true, nil
}

// See keptPurchaseStore.
func (self *pageKeptPurchases) remove(owner keptPurchaseOwner, name string) error {
	return self.erase(func(keptOwner keptPurchaseOwner, keptName string, _ keptPurchaseHead) bool {
		return keptOwner == owner && keptName == name
	})
}

// See keptPurchaseStore.
func (self *pageKeptPurchases) erase(gone func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.eachWithLock(func(storage keptPurchaseStorage, key string, owner keptPurchaseOwner, name string) error {
		text, _ := storage.text(key)
		if !gone(owner, name, keptPurchaseHeadOf(text)) {
			return nil
		}
		return storage.remove(key)
	})
}

// See keptPurchaseStore.
func (self *pageKeptPurchases) end(owner keptPurchaseOwner) error {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.ended = append(self.ended, owner)
	}()
	return self.erase(func(keptOwner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool {
		return owner.names(keptOwner)
	})
}
