//go:build !ios_extension

package sdk

// What a device keeps of the purchases under way, in memory: for the tests of the
// controllers, where each restart begins with a copy of what was there at the kill.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	testKeptNetworkId = "01936f7a-0000-7000-8000-0000000000a1"
	testKeptUserId    = "01936f7a-0000-7000-8000-0000000000b1"
	testKeptMemberId  = "01936f7a-0000-7000-8000-0000000000c1"
)

var testKeptOwner = keptPurchaseOwner{networkId: testKeptNetworkId, userId: testKeptUserId}

type testKeptPurchases struct {
	stateLock sync.Mutex
	rows      map[string]string
	ended     []keptPurchaseOwner
	// what each write answers, nil for a device with room
	full error
	// the app has no place at all, as in a browser that gives the page no storage
	nowhere bool
	// called after each payment that was written, before its write returns
	wrote func(name string, text string)
}

// What saved says of testKeptOwner: a line for each thing, its name and its text.
func newTestKeptPurchases(t *testing.T, saved string) *testKeptPurchases {
	t.Helper()
	self := &testKeptPurchases{rows: map[string]string{}}
	for line := range strings.Lines(saved) {
		name, text, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok {
			t.Fatalf("no kept purchase: %q", line)
		}
		self.rows[keptPurchaseNameFor("", testKeptOwner, name)] = text
	}
	return self
}

// All that is kept of testKeptOwner, "" for nothing.
func (self *testKeptPurchases) saved() string {
	kept, _ := self.read(testKeptOwner)
	lines := strings.Builder{}
	for _, name := range slices.Sorted(maps.Keys(kept)) {
		fmt.Fprintf(&lines, "%s\t%s\n", name, kept[name])
	}
	return lines.String()
}

func (self *testKeptPurchases) setFull(full error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.full = full
}

// As the controller of testKeptOwner has it.
func (self *testKeptPurchases) purchases() *sidecarKeptPurchases {
	if self.nowhere {
		return newSidecarKeptPurchasesOf(nil, testKeptOwner, testKeptMemberId)
	}
	return newSidecarKeptPurchasesOf(self, testKeptOwner, testKeptMemberId)
}

func (self *testKeptPurchases) read(owner keptPurchaseOwner) (map[string]string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	kept := map[string]string{}
	for key, text := range self.rows {
		if keptOwner, name, ok := keptPurchaseNameOf("", key); ok && keptOwner == owner {
			kept[name] = text
		}
	}
	return kept, nil
}

func (self *testKeptPurchases) swap(owner keptPurchaseOwner, name string, was string, now keptPurchase) (bool, error) {
	ok, wrote, err := self.swapRow(owner, name, was, now)
	if ok && wrote != nil && !now.draft && now.text != "" {
		wrote(name, now.text)
	}
	return ok, err
}

func (self *testKeptPurchases) swapRow(owner keptPurchaseOwner, name string, was string, now keptPurchase) (bool, func(name string, text string), error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	key := keptPurchaseNameFor("", owner, name)
	switch {
	case self.rows[key] != was:
		return false, nil, nil
	case now.text == "":
		delete(self.rows, key)
		return true, nil, nil
	case self.full != nil:
		return false, nil, self.full
	case slices.ContainsFunc(self.ended, func(ended keptPurchaseOwner) bool { return ended.names(owner) }):
		return false, nil, errKeptPurchaseEnded
	}
	self.rows[key] = now.text
	return true, self.wrote, nil
}

func (self *testKeptPurchases) remove(owner keptPurchaseOwner, name string) error {
	return self.erase(func(keptOwner keptPurchaseOwner, keptName string, _ keptPurchaseHead) bool {
		return keptOwner == owner && keptName == name
	})
}

func (self *testKeptPurchases) erase(gone func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	maps.DeleteFunc(self.rows, func(key string, text string) bool {
		owner, name, ok := keptPurchaseNameOf("", key)
		return !ok || gone(owner, name, keptPurchaseHeadOf(text))
	})
	return nil
}

func (self *testKeptPurchases) end(owner keptPurchaseOwner) error {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.ended = append(self.ended, owner)
	}()
	return self.erase(func(keptOwner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool { return owner.names(keptOwner) })
}

var errTestKeptFull = errors.New("no space left on the device")

// Every place that keeps purchases does the same: open gives one of them, anew at each
// call, with what the last one kept.
func testKeptPurchaseStore(t *testing.T, open func() keptPurchaseStore) {
	t.Helper()
	mate := keptPurchaseOwner{networkId: testKeptNetworkId, userId: testKeptMemberId}
	home := keptPurchaseOwner{networkId: testKeptMemberId, userId: testKeptUserId}
	swap := func(owner keptPurchaseOwner, name string, was string, now keptPurchase, wanted bool) {
		t.Helper()
		if ok, err := open().swap(owner, name, was, now); ok != wanted || err != nil {
			t.Fatalf("%s from %q to %q: %t %v", name, was, now.text, ok, err)
		}
	}
	holds := func(owner keptPurchaseOwner, wanted map[string]string) {
		t.Helper()
		if kept, err := open().read(owner); err != nil || !maps.Equal(kept, wanted) {
			t.Fatalf("%v and not %v: %v", kept, wanted, err)
		}
	}

	holds(testKeptOwner, map[string]string{})
	first, second := `{"member_id":"one","until_millis":5}`, `{"member_id":"two"}`
	swap(testKeptOwner, "team-1", "", keptPurchase{text: first}, true)
	swap(testKeptOwner, "draft", "", keptPurchase{text: second, draft: true}, true)
	swap(testKeptOwner, "compute-1", "", keptPurchase{text: second, tab: true}, true)
	swap(mate, "team-1", "", keptPurchase{text: second}, true)
	swap(home, "team-1", "", keptPurchase{text: second}, true)
	holds(testKeptOwner, map[string]string{"team-1": first, "draft": second, "compute-1": second})
	holds(mate, map[string]string{"team-1": second})

	// what another one moved meanwhile stays as it is
	swap(testKeptOwner, "team-1", "", keptPurchase{text: second}, false)
	swap(testKeptOwner, "team-1", second, keptPurchase{}, false)
	swap(testKeptOwner, "team-2", first, keptPurchase{text: second}, false)
	holds(testKeptOwner, map[string]string{"team-1": first, "draft": second, "compute-1": second})
	swap(testKeptOwner, "compute-1", second, keptPurchase{text: first}, true)
	swap(testKeptOwner, "draft", second, keptPurchase{}, true)
	swap(testKeptOwner, "draft", "", keptPurchase{}, true)
	holds(testKeptOwner, map[string]string{"team-1": first, "compute-1": first})

	if err := errors.Join(open().remove(testKeptOwner, "compute-1"), open().remove(testKeptOwner, "compute-1")); err != nil {
		t.Fatal(err)
	}
	seen := 0
	if err := open().erase(func(owner keptPurchaseOwner, name string, head keptPurchaseHead) bool {
		seen += 1
		if owner == testKeptOwner && (head.MemberId != "one" || head.UntilMillis != 5) {
			t.Errorf("%s says %+v of itself", name, head)
		}
		return owner == testKeptOwner && name == "team-1"
	}); err != nil || seen != 3 {
		t.Fatalf("%d seen: %v", seen, err)
	}
	holds(testKeptOwner, map[string]string{})

	// the network was deleted, and then the account
	store := open()
	if err := store.end(mate); err != nil {
		t.Fatal(err)
	}
	holds(mate, map[string]string{})
	if ok, err := store.swap(mate, "team-2", "", keptPurchase{text: first}); ok || !errors.Is(err, errKeptPurchaseEnded) {
		t.Fatalf("kept for a network that was deleted: %t %v", ok, err)
	}
	holds(home, map[string]string{"team-1": second})
	if err := store.end(keptPurchaseOwner{userId: testKeptUserId}); err != nil {
		t.Fatal(err)
	}
	holds(home, map[string]string{})
	if ok, err := store.swap(testKeptOwner, "team-2", "", keptPurchase{text: first}); ok || !errors.Is(err, errKeptPurchaseEnded) {
		t.Fatalf("kept for an account that was deleted: %t %v", ok, err)
	}
}

func TestSidecarKeptPurchasesInMemory(t *testing.T) {
	store := newTestKeptPurchases(t, "")
	testKeptPurchaseStore(t, func() keptPurchaseStore { return store })
}
