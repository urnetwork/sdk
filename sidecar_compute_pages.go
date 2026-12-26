//go:build !ios_extension

package sdk

// sidecar_compute_pages.go -- the api's lists of what was charged, as windowed
// lists. The api answers newest first and pages toward older rows alone.
//
// A page's cursor is the position of its last row, so a cursor stays good while
// new rows come. The pages keep the places they were given cursors for (two ids
// and a time for each hundred rows, for 90 days of them at most), and read
// toward newer rows from the nearest one above.

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// What a row of these lists has, on its pointer.
type sidecarComputeTimedRow interface {
	sidecarListRow
	// when it was, in unix milliseconds
	rowMillis() int64
}

func sidecarComputeRowMillis[R any](row *R) int64 {
	return any(row).(sidecarComputeTimedRow).rowMillis()
}

func compareSidecarComputeRows[R any](a *R, b *R) int {
	return cmp.Compare(sidecarComputeRowMillis(a), sidecarComputeRowMillis(b))
}

// One page of the api: the rows after its cursor, newest first, and the next
// cursor, "" after the last page.
type sidecarComputeAnswer[R any] struct {
	rows       []*R
	nextCursor string
}

// A place the api gave a cursor for: the rows after it are older than after.
type sidecarComputeMark[R any] struct {
	cursor string
	// nil for the top
	after *R
}

// The api's pages as a list's source. One read at a time, as a list asks.
type sidecarComputePages[R any] struct {
	page func(ctx context.Context, cursor string) (*sidecarComputeAnswer[R], error)
	// whether the list has the row, nil for every one
	has func(row *R) bool
	// newest first, the top always the first
	marks []sidecarComputeMark[R]
}

func newSidecarComputePages[R any, P interface {
	*R
	sidecarComputeTimedRow
}](page func(ctx context.Context, cursor string) (*sidecarComputeAnswer[R], error), has func(row *R) bool) *sidecarComputePages[R] {
	return &sidecarComputePages[R]{page: page, has: has, marks: []sidecarComputeMark[R]{{}}}
}

func (self *sidecarComputePages[R]) keep(mark sidecarComputeMark[R]) {
	index, held := slices.BinarySearchFunc(self.marks, mark.after, func(held sidecarComputeMark[R], after *R) int {
		if held.after == nil {
			return -1
		}
		// newest first, as the api orders them
		return cmp.Or(compareSidecarComputeRows(after, held.after), strings.Compare(sidecarRowKey(after), sidecarRowKey(held.after)))
	})
	if !held {
		self.marks = slices.Insert(self.marks, index, mark)
	}
}

// The rows after the mark at index that are wanted, a page at a time, until
// enough says so or there are no more.
func (self *sidecarComputePages[R]) read(
	ctx context.Context,
	index int,
	wanted func(row *R) bool,
	enough func(wantedCount int, last *R) bool,
) (rows []*R, more bool, err error) {
	cursor := self.marks[index].cursor
	for {
		answer, err := self.page(ctx, cursor)
		if err != nil {
			return nil, false, err
		}
		for _, row := range answer.rows {
			if (self.has == nil || self.has(row)) && wanted(row) {
				rows = append(rows, row)
			}
		}
		// a page that goes nowhere would be read for ever
		if answer.nextCursor == "" || answer.nextCursor == cursor || len(answer.rows) == 0 {
			return rows, false, nil
		}
		cursor = answer.nextCursor
		last := answer.rows[len(answer.rows)-1]
		self.keep(sidecarComputeMark[R]{cursor: cursor, after: last})
		if enough(len(rows), last) {
			return rows, true, nil
		}
	}
}

func (self *sidecarComputePages[R]) readPage(ctx context.Context, request *sidecarPageRequest[R]) (*sidecarPage[R], error) {
	from := request.from
	if from == nil && !request.older {
		return self.readOldest(ctx, request.rowCount)
	}
	var fromKey string
	var fromMillis int64
	if from != nil {
		fromKey, fromMillis = sidecarRowKey(from), sidecarComputeRowMillis(from)
	}
	// the nearest mark above from. The api orders by more than the milliseconds a
	// row has, so rows of one millisecond are all read again: the list keeps one
	// for each key
	index := 0
	for i, mark := range self.marks {
		if from != nil && mark.after != nil &&
			(fromMillis < sidecarComputeRowMillis(mark.after) || request.older && !request.inclusive && sidecarRowKey(mark.after) == fromKey) {
			index = i
		}
	}
	wanted := func(row *R) bool {
		switch {
		case from == nil:
			return true
		case sidecarRowKey(row) == fromKey:
			return request.inclusive
		case request.older:
			return sidecarComputeRowMillis(row) <= fromMillis
		}
		return fromMillis <= sidecarComputeRowMillis(row)
	}
	if request.older {
		rows, more, err := self.read(ctx, index, wanted, func(wantedCount int, _ *R) bool {
			return request.rowCount <= wantedCount
		})
		if err != nil {
			return nil, err
		}
		count := min(request.rowCount, len(rows))
		return &sidecarPage[R]{rows: rows[:count], more: more || count < len(rows)}, nil
	}
	for {
		rows, _, err := self.read(ctx, index, wanted, func(_ int, last *R) bool {
			return sidecarComputeRowMillis(last) < fromMillis
		})
		if err != nil {
			return nil, err
		}
		if index == 0 || request.rowCount <= len(rows) {
			start := max(0, len(rows)-request.rowCount)
			return &sidecarPage[R]{rows: rows[start:], more: 0 < index || 0 < start}, nil
		}
		index -= 1
	}
}

// The oldest rows there are, for a list that is read again while it holds them.
// The api starts at the newest, so it goes back from the last place there is a
// cursor for, a page at a time.
func (self *sidecarComputePages[R]) readOldest(ctx context.Context, rowCount int) (*sidecarPage[R], error) {
	rows := []*R{}
	held := map[string]bool{}
	var below *R
	for index := len(self.marks) - 1; ; index -= 1 {
		newer, _, err := self.read(ctx, index, func(row *R) bool {
			return !held[sidecarRowKey(row)]
		}, func(_ int, last *R) bool {
			return below != nil && compareSidecarComputeRows(last, below) <= 0
		})
		if err != nil {
			return nil, err
		}
		for _, row := range newer {
			held[sidecarRowKey(row)] = true
		}
		rows = append(newer, rows...)
		if index == 0 || rowCount <= len(rows) {
			start := max(0, len(rows)-rowCount)
			return &sidecarPage[R]{rows: rows[start:], more: 0 < index || 0 < start}, nil
		}
		below = self.marks[index].after
	}
}
