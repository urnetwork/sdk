//go:build !ios_extension

package sdk

// sidecar_view_rows.go -- a list a controller works out whole from what it holds
// already, such as the addresses of a book, given to an app as a windowed list
// is (sidecar_view_list.go): a row that did not change stays the same value, so
// only what changed crosses. For a list with a source of its own to page
// through, sidecarList.

import (
	"reflect"
)

// Gives the rows of one list their versions. For the view's goroutine alone.
type sidecarRowKeeper[R any] struct {
	rowVersion int64
}

// The window of rows worked out now, in the order shown, one for each key, in
// place of held. Of totalCount rows that there are, these come first.
func (self *sidecarRowKeeper[R]) keep(held *sidecarWindow[R], rows []*R, totalCount int) sidecarWindow[R] {
	heldRows := make(map[string]*R, len(held.rows))
	for _, row := range held.rows {
		heldRows[sidecarRowKey(row)] = row
	}
	window := sidecarWindow[R]{
		hasOlder:   len(rows) < totalCount,
		totalCount: totalCount,
	}
	kept := make([]*R, 0, len(rows))
	added := make(map[string]bool, len(rows))
	for _, row := range rows {
		key := sidecarRowKey(row)
		if added[key] {
			continue
		}
		added[key] = true
		if heldRow, ok := heldRows[key]; ok {
			*sidecarRowVersion(row) = *sidecarRowVersion(heldRow)
			if reflect.DeepEqual(row, heldRow) {
				kept = append(kept, heldRow)
				continue
			}
		}
		// one count for the list, so a row that comes back never has a version it
		// had with other content
		self.rowVersion += 1
		*sidecarRowVersion(row) = self.rowVersion
		kept = append(kept, row)
	}
	if 0 < len(kept) {
		window.rows = kept
	}
	return window
}

// Changes a view's state together with what is worked out of it, such as its
// rows, as one change: an app never sees the one without the other. change works
// on a copy, with no lock held, so it may take its time and look at the state
// now. For the view's goroutine alone, which makes every change but two: a member
// who left, after whom nothing is set, and the forget of a Stop, which runs again
// on it after this.
func sidecarViewSet[S any](view *sidecarView[S], change func(state *S)) {
	next := *view.current()
	change(&next)
	view.change(func(state *S) {
		*state = next
	})
}
