//go:build js && wasm && sidecar_page

// The record's journal counted in IndexedDB (DESIGN-COMPUTE §24.10): on Community what this browser has not delivered to
// its store counts against the store's cap. A store that cannot count it holds the member's history on the device and
// lists none of their chats, since the caps are then unknown.

package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The sealed bytes of every file of the journal at directory: a directory for each log, with its numbered files. One
// record is read at a time and no name is kept, which is within any batch. Nothing there is 0.
func (self *indexedDbStoreBackend) CountJournalBytes(directory string, batch int) (int64, error) {
	if directory == "" || batch <= 0 {
		return 0, sidecar.ErrSidecarStoreFailed
	}
	prefix := directory + "/"
	total := int64(0)
	err := self.database.walk(indexedDbStoreOf(prefix), prefix, func(item indexedDbListed) error {
		if log, file, ok := strings.Cut(strings.TrimPrefix(item.key, prefix), "/"); !ok || log == "" || file == "" || strings.Contains(file, "/") {
			return fmt.Errorf("%w: a journal is a log's numbered files", errBrowserCall)
		}
		if item.byteCount < 0 {
			return fmt.Errorf("%w: a record that is not bytes", errBrowserCall)
		}
		total += min(item.byteCount, math.MaxInt64-total)
		return nil
	})
	if err != nil {
		return 0, indexedDbFault(err)
	}
	return total, nil
}
