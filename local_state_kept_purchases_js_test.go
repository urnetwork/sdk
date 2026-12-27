//go:build !ios_extension && js && !sidecar_page

package sdk

// The purchases under way in a page's browser: the same as on a disk, what a browser that
// stores nothing or is full says, and what a sign-out of the page finds to remove.

import (
	"strings"
	"syscall/js"
	"testing"
)

// The page's two storages for one test, each like the browser's: its keys are what it has,
// and it throws once throws is set.
func testKeptPageStorages(t *testing.T) (storages map[string]js.Value) {
	t.Helper()
	storage := js.Global().Get("Function").New(`
		class Storage {
			getItem(key) { this.check(); return Object.hasOwn(this, key) ? this[key] : null }
			setItem(key, text) { this.check(); this[key] = String(text) }
			removeItem(key) { this.check(); delete this[key] }
			check() { if (globalThis.testKeptThrows) { throw new Error("QuotaExceededError") } }
		}
		return new Storage()
	`)
	storages = map[string]js.Value{}
	for _, name := range keptPurchasePageStorages {
		storages[name] = storage.Invoke()
		testKeptPageGlobal(t, name, map[string]any{"value": storages[name], "configurable": true})
	}
	return storages
}

// Has the page's name be as property says, and as it was after the test.
func testKeptPageGlobal(t *testing.T, name string, property map[string]any) {
	t.Helper()
	object := js.Global().Get("Object")
	was := object.Call("getOwnPropertyDescriptor", js.Global(), name)
	object.Call("defineProperty", js.Global(), name, property)
	t.Cleanup(func() {
		if was.IsUndefined() {
			js.Global().Delete(name)
		} else {
			object.Call("defineProperty", js.Global(), name, was)
		}
	})
}

func TestKeptPurchasesInTheBrowser(t *testing.T) {
	testKeptPageStorages(t)
	// each page of the browser has its own program over the same storage
	testKeptPurchaseStore(t, func() keptPurchaseStore { return &pageKeptPurchases{} })
}

// A payment outlives its tab, and one that waits for a sign-in doesn't leave it. Both have
// the name by which the page removes them at a sign-out.
func TestKeptPurchaseWaitsForTheSignInInItsTab(t *testing.T) {
	storages := testKeptPageStorages(t)
	store := pageKeptPurchaseStore()
	waits, pays := keptPurchase{text: `{"state":"sign_in"}`, tab: true}, keptPurchase{text: `{"state":"browser"}`}
	is := func(browser int, tab int) {
		t.Helper()
		for name, count := range map[string]int{"localStorage": browser, "sessionStorage": tab} {
			keys := js.Global().Get("Object").Call("keys", storages[name])
			if keys.Length() != count {
				t.Fatalf("%d in %s, not %d", keys.Length(), name, count)
			}
			for i := range keys.Length() {
				if key := keys.Index(i).String(); !strings.HasPrefix(key, "ur_kept_purchase.") {
					t.Fatalf("a sign-out leaves %q", key)
				}
			}
		}
	}
	for _, step := range []struct {
		was, now     keptPurchase
		browser, tab int
	}{
		{now: waits, tab: 1},
		{was: waits, now: pays, browser: 1},
		{was: pays, now: waits, tab: 1},
		{was: waits},
	} {
		if ok, err := store.swap(testKeptOwner, "compute-1", step.was.text, step.now); !ok || err != nil {
			t.Fatal(ok, err)
		}
		is(step.browser, step.tab)
	}
	// what else the page has there isn't a purchase
	storages["localStorage"].Set("theme", "dark")
	if kept, err := store.read(testKeptOwner); len(kept) != 0 || err != nil {
		t.Fatal(kept, err)
	}
	if err := store.erase(func(keptPurchaseOwner, string, keptPurchaseHead) bool { return true }); err != nil || storages["localStorage"].Get("theme").String() != "dark" {
		t.Fatal(err)
	}
}

// A full browser says so before anything opens, and keeps what it had. One that gives the
// page no storage has no place for a purchase, and a blocked one refuses as a full one.
func TestKeptPurchaseThatTheBrowserRefuses(t *testing.T) {
	testKeptPageStorages(t)
	store := pageKeptPurchaseStore()
	first := keptPurchase{text: `{"state":"browser"}`}
	if ok, err := store.swap(testKeptOwner, "compute-1", "", first); !ok || err != nil {
		t.Fatal(ok, err)
	}
	testKeptPageGlobal(t, "testKeptThrows", map[string]any{"value": true, "configurable": true, "writable": true})
	if ok, err := store.swap(testKeptOwner, "compute-2", "", first); ok || err == nil {
		t.Fatal("a full browser kept it")
	}
	if _, err := store.read(testKeptOwner); err == nil {
		t.Fatal("what can't be read is told as nothing")
	}
	js.Global().Set("testKeptThrows", false)
	if kept, err := store.read(testKeptOwner); len(kept) != 1 || err != nil {
		t.Fatal(kept, err)
	}

	testKeptPageGlobal(t, "localStorage", map[string]any{"get": js.Global().Get("Function").New("throw new Error('SecurityError')"), "configurable": true})
	if ok, err := store.swap(testKeptOwner, "compute-2", "", first); ok || err == nil {
		t.Fatal("a page without storage kept it")
	}
	if pageKeptPurchaseStore() != nil {
		t.Fatal("a page without storage has a place for purchases")
	}
}
