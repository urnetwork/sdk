//go:build js && wasm && sidecar_page

// The journal's count over IndexedDB, in Node on the fake one, as store_indexeddb_js_test.go's.

package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// What the session caps ask of a store.
type testJournalCounter interface {
	CountJournalBytes(directory string, batch int) (int64, error)
}

// Every log's files count and nothing beside the journal does; a deeper file and a lost store are Failed, never a count.
func TestIndexedDbCountsTheJournal(t *testing.T) {
	control := testFakeIndexedDb(t)
	backend := newIndexedDbStoreBackend(testIndexedDb(t))
	// the caps find the count by this method of the backend they were given, and hold every chat without it
	if _, ok := sidecar.SidecarStoreBackend(backend).(testJournalCounter); !ok {
		t.Fatal("the browser's store counts no journal")
	}
	write := func(path string, content string) {
		t.Helper()
		if err := testBackendWrite(backend, path, content); err != nil {
			t.Fatal(err)
		}
	}
	for log := range 3 {
		for seq := range 5 {
			write(fmt.Sprintf("net/a/journal/%032x/%020d", log, seq), "12345678")
			write(fmt.Sprintf("net/a/journal-body/%032x/%020d", log, seq), "1234")
			write(fmt.Sprintf("net/b/journal/%032x/%020d", log, seq), "another network's")
		}
	}
	for directory, want := range map[string]int64{"net/a/journal": 120, "net/a/journal-body": 60, "net/a/absent": 0} {
		if got, err := backend.CountJournalBytes(directory, 1); err != nil || got != want {
			t.Errorf("%s counts %d, %v, want %d", directory, got, err, want)
		}
	}
	if _, err := backend.CountJournalBytes("net/a/journal", 0); !errors.Is(err, sidecar.ErrSidecarStoreFailed) {
		t.Errorf("no batch: %v", err)
	}
	write("net/a/journal/log/nested/file", "deeper")
	if got, err := backend.CountJournalBytes("net/a/journal", 64); !errors.Is(err, sidecar.ErrSidecarStoreFailed) || got != 0 {
		t.Errorf("a deeper file: %d, %v", got, err)
	}
	control.Call("evict")
	if got, err := backend.CountJournalBytes("net/a/journal-body", 64); !errors.Is(err, sidecar.ErrSidecarStoreFailed) || got != 0 {
		t.Errorf("a store the browser took: %d, %v", got, err)
	}
}
