//go:build !ios_extension

package sdk

// sidecar_view_page.go -- a page of a list that this device holds whole, for a
// windowed list (sidecar_view_list.go) whose rows are made as they are read.

import (
	"sort"
)

// The page that request asks for out of count things, the first shown first. Only
// the rows on it are made: compareAt says how the i-th thing stands to the row
// that is read from, and rowAt makes its row. The first shown is the newest, as
// the windowed list calls it, and those after it are older.
func sidecarPageAt[R any](count int, request *sidecarPageRequest[R], compareAt func(i int, from *R) int, rowAt func(i int) *R) *sidecarPage[R] {
	start, end := 0, count
	if from := request.from; from != nil {
		// the first at from or after it, and the first after it
		first := sort.Search(count, func(i int) bool { return 0 <= compareAt(i, from) })
		after := first
		if first < count && compareAt(first, from) == 0 {
			after += 1
		}
		switch {
		case request.older && request.inclusive:
			start = first
		case request.older:
			start = after
		case request.inclusive:
			end = after
		default:
			end = first
		}
	}
	page := &sidecarPage[R]{totalCount: count, more: request.rowCount < end-start}
	if page.more {
		if request.older {
			end = start + request.rowCount
		} else {
			start = end - request.rowCount
		}
	}
	for i := start; i < end; i += 1 {
		page.rows = append(page.rows, rowAt(i))
	}
	return page
}
