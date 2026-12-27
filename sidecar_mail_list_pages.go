//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_list_pages.go -- the pages of a list of mail, for the windowed
// list (sidecar_view_list.go), over a mailbox that is read one way only: newest
// first, from the newest message or from a cursor.
//
//   - Older rows are read from the place of the oldest row held.
//   - Newer rows, which the window dropped as the person went back, are read
//     again from the places the pages began at, which are remembered.
//   - A mailbox answers a selection after a bounded scan, so a page can be short
//     or empty with more beyond it. One read goes on until it finds a message
//     or has asked EmptyPageCount times, and then the person says whether to
//     look further back.
//   - A group's list is read only once the book, read for it, holds a group with
//     its address and its repo. Rows of another repo are left out.
//   - What the person changed while a page was read is applied over it.

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type sidecarMailPageSettings struct {
	// The pages with nothing in them read one after another before the person is
	// asked: 4, each a bounded read of the mailbox.
	EmptyPageCount int
	// The places pages began at that are remembered. Past it every other one is
	// forgotten, and the pages between two are read on the way. 256 hold a
	// mailbox of 12,800 at one page each.
	MarkCount int
}

func defaultSidecarMailPageSettings() *sidecarMailPageSettings {
	return &sidecarMailPageSettings{
		EmptyPageCount: 4,
		MarkCount:      256,
	}
}

// Which messages a list is of. Every inbox and group with none of its fields.
type sidecarMailScope struct {
	folder  string
	address string
	// a group's list, with the group's repo
	repoId string
	// a category's current label
	category string
}

func (self sidecarMailScope) group() bool {
	return self.repoId != ""
}

// Whether the book holds the group the list is of.
func (self sidecarMailScope) groupStands(book *sidecarDeskBook) bool {
	if book == nil || book.misses(sidecarDeskPartGroups) || book.misses(sidecarDeskPartBook) {
		return false
	}
	return slices.ContainsFunc(book.groups, func(group *sidecarDeskGroup) bool {
		return strings.EqualFold(group.address, self.address) && strings.EqualFold(group.repoId, self.repoId)
	})
}

// One read of a mailbox. addresses and category select, and neither is All
// inboxes, or in the folder of all mail every message.
type sidecarDeskMailRequest struct {
	folder    string
	addresses []string
	category  string
	// where to go on from, "" for the newest
	cursor string
	limit  int
}

type sidecarDeskMailPage struct {
	// newest first
	mails []*sidecarDeskMail
	// where the next page begins, "" after the last
	cursor string
	// the messages passed over that this device cannot read
	unreadableCount int
	// of the newest page: what has arrived and is not let in yet, newest first,
	// at most a page of it, and whether more waits
	waiting     []*sidecarDeskMail
	waitingMore bool
}

// What a list of mail reads.
type sidecarMailListSource interface {
	readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error)
	readBook(ctx context.Context) (*sidecarDeskBook, error)
	// Whether Trash is emptied, beside the rest of the mail's status.
	readStatus(ctx context.Context) (*sidecarDeskStatus, error)
}

// A place in a mailbox: just past one message, in the order newest first.
type sidecarMailMark struct {
	timeMillis int64
	// the id without its month
	id string
}

// The place past a message, whose id is <yyyymm>/<id>.
func sidecarMailMarkOf(timeMillis int64, id string) sidecarMailMark {
	if _, own, ok := strings.Cut(id, "/"); ok {
		id = own
	}
	return sidecarMailMark{timeMillis: timeMillis, id: id}
}

// The place just before a message, so that a read from it begins with the
// message, after any other of its millisecond.
func (self sidecarMailMark) before() sidecarMailMark {
	return sidecarMailMark{timeMillis: self.timeMillis + 1, id: "00000000-0000-0000-0000-000000000000"}
}

// The place a cursor names, <time ms>.<id>, and whether it names one.
func sidecarMailMarkOfCursor(cursor string) (sidecarMailMark, bool) {
	timeText, id, ok := strings.Cut(cursor, ".")
	timeMillis, err := strconv.ParseInt(timeText, 10, 64)
	if !ok || err != nil || id == "" {
		return sidecarMailMark{}, false
	}
	return sidecarMailMark{timeMillis: timeMillis, id: id}, true
}

func (self sidecarMailMark) cursor() string {
	return strconv.FormatInt(self.timeMillis, 10) + "." + self.id
}

// The order of a list: negative when this place comes first, being newer.
func (self sidecarMailMark) compare(mark sidecarMailMark) int {
	return cmp.Or(cmp.Compare(mark.timeMillis, self.timeMillis), strings.Compare(mark.id, self.id))
}

// What a read says beside its rows.
type sidecarMailPagesNote struct {
	// nothing was found in the pages asked: the person says whether to go on
	paused bool
	// some of the mail here cannot be read on this device
	unreadable bool
	// what waited to be let in as the newest page was last read, and whether more
	// did
	waiting     []*sidecarDeskMail
	waitingMore bool
}

// The facts of a page, for the list's setFacts.
type sidecarMailPageFacts struct {
	note sidecarMailPagesNote
	// the book the rows were named from, nil for none yet
	book *sidecarDeskBook
	// the page's own, which no window holds yet
	rows []*SidecarMailRow
}

// Names the rows from the book there is now: another may have come while the page
// was on its way.
func (self *sidecarMailPageFacts) rename(scope sidecarMailScope, book *sidecarDeskBook) {
	if book == self.book {
		return
	}
	for _, row := range self.rows {
		row.InboxName = scope.inboxNameOf(row.mail, book)
	}
}

// The rows of a window (sidecarListSource). One read runs at a time; one that a
// later one replaced may still be ending.
type sidecarMailPages struct {
	source   sidecarMailListSource
	settings *sidecarMailPageSettings
	scope    sidecarMailScope
	// the rows the window holds, newest first
	held func() []*SidecarMailRow
	// the desk's state now, with the changes the person made
	desk func() *sidecarMailDeskState

	stateLock sync.Mutex
	// the book held the group
	proved bool
	// where the pages read began, newest first, less the newest place
	marks []sidecarMailMark
	// where the reads past the row tailKey stopped, "" for past no row
	tailKey string
	tail    string
	// the next read from the newest goes on from the tail
	onward bool
	said   sidecarMailPagesNote
}

func newSidecarMailPages(
	source sidecarMailListSource,
	settings *sidecarMailPageSettings,
	scope sidecarMailScope,
	held func() []*SidecarMailRow,
	desk func() *sidecarMailDeskState,
) *sidecarMailPages {
	return &sidecarMailPages{
		source:   source,
		settings: settings,
		scope:    scope,
		held:     held,
		desk:     desk,
	}
}

// The next read of a window with no rows goes on from where the last stopped.
func (self *sidecarMailPages) goOnward() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.onward = true
}

// What one read found.
type sidecarMailPagesRead struct {
	// newest first
	mails []*sidecarDeskMail
	// the rows held past the place it stopped at, which it says nothing of
	kept []*SidecarMailRow
	more bool
}

// See sidecarListSource.
func (self *sidecarMailPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarMailRow]) (*sidecarPage[SidecarMailRow], error) {
	if err := self.prove(ctx); err != nil {
		return nil, err
	}
	if held := self.held(); !request.older && request.from == nil && 0 < len(held) {
		// from the oldest message of all, which the window ends with
		request = &sidecarPageRequest[SidecarMailRow]{from: held[len(held)-1], inclusive: true, rowCount: request.rowCount}
	}
	before := self.desk()
	read, err := func() (*sidecarMailPagesRead, error) {
		if request.older {
			return self.readOlder(ctx, request)
		}
		return self.readNewer(ctx, request)
	}()
	if err != nil {
		return nil, err
	}
	now := self.desk()
	page := &sidecarPage[SidecarMailRow]{more: read.more}
	for _, mail := range read.mails {
		mail, moved := now.overlay(mail, before)
		if !moved || mail.inFolder(self.scope.folder) {
			page.rows = append(page.rows, sidecarMailRowOf(mail, self.scope, now.book))
		}
	}
	for _, row := range read.kept {
		kept := *row
		page.rows = append(page.rows, &kept)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	page.facts = &sidecarMailPageFacts{note: self.said, book: now.book, rows: page.rows}
	return page, nil
}

// For a group's list, that the book read now holds the group.
func (self *sidecarMailPages) prove(ctx context.Context) error {
	proved := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.proved
	}()
	if proved || !self.scope.group() {
		return nil
	}
	book, err := self.source.readBook(ctx)
	switch {
	case err != nil:
		return err
	case self.scope.groupStands(book):
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.proved = true
		return nil
	case book != nil:
		for _, part := range []string{sidecarDeskPartBook, sidecarDeskPartGroups} {
			if code, ok := book.unavailable[part]; ok {
				return &sidecarReadError{id: code}
			}
		}
	}
	return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarMailErrorGroup}
}

// One read of the mailbox, less another group's mail.
func (self *sidecarMailPages) readMail(ctx context.Context, cursor string, limit int) (*sidecarDeskMailPage, error) {
	request := &sidecarDeskMailRequest{
		folder:   self.scope.folder,
		category: self.scope.category,
		cursor:   cursor,
		limit:    limit,
	}
	if self.scope.address != "" {
		// one address of a category is less than its label, and the source adds up
		// what it is given
		request.addresses = []string{self.scope.address}
		request.category = ""
	}
	page, err := self.source.readMail(ctx, request)
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, &sidecarReadError{}
	}
	if self.scope.group() {
		isOwn := func(mail *sidecarDeskMail) bool {
			return mail.repoId != "" && strings.EqualFold(mail.repoId, self.scope.repoId) && strings.EqualFold(mail.address, self.scope.address)
		}
		own := *page
		own.mails, own.waiting = nil, nil
		for _, mail := range page.mails {
			switch {
			case mail.repoId == "":
				own.unreadableCount += 1
			case isOwn(mail):
				own.mails = append(own.mails, mail)
			}
		}
		for _, mail := range page.waiting {
			if isOwn(mail) {
				own.waiting = append(own.waiting, mail)
			}
		}
		page = &own
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < page.unreadableCount {
		self.said.unreadable = true
	}
	if mark, ok := sidecarMailMarkOfCursor(cursor); ok {
		self.markWithLock(mark)
	}
	if cursor == "" && (1 < limit || len(page.waiting) == 0) {
		// a read of one message (readAfresh) names one of those that wait at most
		self.said.waiting, self.said.waitingMore = page.waiting, page.waitingMore
	}
	return page, nil
}

// A mailbox reads its months afresh from its newest message alone, so a read
// again from any other place is after one of that.
func (self *sidecarMailPages) readAfresh(ctx context.Context) error {
	_, err := self.readMail(ctx, "", 1)
	return err
}

func (self *sidecarMailPages) markWithLock(mark sidecarMailMark) {
	at, ok := slices.BinarySearchFunc(self.marks, mark, sidecarMailMark.compare)
	if ok {
		return
	}
	self.marks = slices.Insert(self.marks, at, mark)
	if self.settings.MarkCount < len(self.marks) {
		kept := self.marks[:0]
		for i, mark := range self.marks {
			if i%2 == 0 {
				kept = append(kept, mark)
			}
		}
		self.marks = kept
	}
}

// Where a read toward older rows begins.
func (self *sidecarMailPages) olderCursor(request *sidecarPageRequest[SidecarMailRow]) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	from := request.from
	switch {
	case from == nil && self.onward && self.tailKey == "":
		self.onward = false
		return self.tail
	case from == nil:
		return ""
	case request.inclusive:
		return sidecarMailMarkOf(from.TimeMillis, from.Key).before().cursor()
	case self.tail != "" && self.tailKey == from.Key:
		return self.tail
	}
	return sidecarMailMarkOf(from.TimeMillis, from.Key).cursor()
}

func (self *sidecarMailPages) readOlder(ctx context.Context, request *sidecarPageRequest[SidecarMailRow]) (*sidecarMailPagesRead, error) {
	cursor := self.olderCursor(request)
	if request.inclusive && cursor != "" {
		if err := self.readAfresh(ctx); err != nil {
			return nil, err
		}
	}
	read := &sidecarMailPagesRead{}
	paused := false
	unreadable := false
	for pageCount := 1; ; pageCount += 1 {
		page, err := self.readMail(ctx, cursor, request.rowCount)
		if err != nil {
			return nil, err
		}
		unreadable = unreadable || 0 < page.unreadableCount
		for _, mail := range page.mails {
			if request.from == nil || !request.inclusive ||
				0 <= mail.mark().compare(sidecarMailMarkOf(request.from.TimeMillis, request.from.Key)) {
				read.mails = append(read.mails, mail)
			}
		}
		// a cursor that goes nowhere is not followed
		stuck := page.cursor == cursor
		cursor = page.cursor
		read.more = cursor != ""
		if !read.more || 0 < len(read.mails) {
			break
		}
		if stuck || self.settings.EmptyPageCount <= pageCount {
			paused = true
			break
		}
	}
	if request.inclusive && read.more {
		read.kept = self.keptPast(cursor, read.mails, request.rowCount)
	}

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < len(read.kept) {
		// the end of the list is where it was
		return read, nil
	}
	if request.from == nil {
		self.said.unreadable = unreadable
	}
	key := ""
	if n := len(read.mails); 0 < n {
		key = read.mails[n-1].id
	} else if request.from != nil {
		key = request.from.Key
	}
	if key == "" && self.tailKey == "" && request.inclusive && sidecarMailCursorPast(self.tail, cursor) {
		// a list with nothing in it was looked through further than this
		return read, nil
	}
	self.tailKey = key
	self.tail = cursor
	self.said.paused = paused
	return read, nil
}

// The rows held past a cursor: a reread that stopped there says nothing of them,
// so what the person scrolled to stays.
func (self *sidecarMailPages) keptPast(cursor string, mails []*sidecarDeskMail, rowCount int) []*SidecarMailRow {
	end, ok := sidecarMailMarkOfCursor(cursor)
	if !ok {
		return nil
	}
	kept := []*SidecarMailRow{}
	for _, row := range self.held() {
		if rowCount <= len(mails)+len(kept) {
			break
		}
		if end.compare(sidecarMailMarkOf(row.TimeMillis, row.Key)) < 0 {
			kept = append(kept, row)
		}
	}
	return kept
}

// Whether the place of one cursor is past another's.
func sidecarMailCursorPast(cursor string, other string) bool {
	mark, ok := sidecarMailMarkOfCursor(cursor)
	otherMark, otherOk := sidecarMailMarkOfCursor(other)
	return ok && otherOk && 0 < mark.compare(otherMark)
}

// The rows before a place, read toward it from the last remembered place before
// it, and from the one before that until there are enough.
func (self *sidecarMailPages) readNewer(ctx context.Context, request *sidecarPageRequest[SidecarMailRow]) (*sidecarMailPagesRead, error) {
	if request.from == nil {
		return self.readOlder(ctx, &sidecarPageRequest[SidecarMailRow]{older: true, rowCount: request.rowCount})
	}
	end := sidecarMailMarkOf(request.from.TimeMillis, request.from.Key)
	withEnd := request.inclusive
	starts := func() []string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		starts := []string{""}
		for _, mark := range self.marks {
			if mark.compare(end) < 0 {
				starts = append(starts, mark.cursor())
			}
		}
		return starts
	}()
	if request.inclusive && 1 < len(starts) {
		if err := self.readAfresh(ctx); err != nil {
			return nil, err
		}
	}
	read := &sidecarMailPagesRead{}
	for i := len(starts) - 1; 0 <= i && len(read.mails) < request.rowCount; i -= 1 {
		mails, dropped, err := self.readBetween(ctx, starts[i], end, withEnd, request.rowCount)
		if err != nil {
			return nil, err
		}
		read.mails = append(mails, read.mails...)
		read.more = 0 < i || dropped
		if mark, ok := sidecarMailMarkOfCursor(starts[i]); ok {
			// the message the place is past is the last of the ones before it
			end = mark
			withEnd = true
		}
	}
	if over := len(read.mails) - request.rowCount; 0 < over {
		read.mails = read.mails[over:]
		read.more = true
	}
	return read, nil
}

// The last limit messages from a cursor's place to end, with the one at end when
// withEnd, and whether there were more.
func (self *sidecarMailPages) readBetween(
	ctx context.Context,
	cursor string,
	end sidecarMailMark,
	withEnd bool,
	limit int,
) (mails []*sidecarDeskMail, dropped bool, err error) {
	for {
		page, err := self.readMail(ctx, cursor, limit)
		if err != nil {
			return nil, false, err
		}
		for _, mail := range page.mails {
			order := mail.mark().compare(end)
			if 0 < order || order == 0 && !withEnd {
				return mails, dropped, nil
			}
			mails = append(mails, mail)
		}
		if over := len(mails) - limit; 0 < over {
			mails = slices.Delete(mails, 0, over)
			dropped = true
		}
		next, ok := sidecarMailMarkOfCursor(page.cursor)
		if !ok || page.cursor == cursor || 0 <= next.compare(end) {
			return mails, dropped, nil
		}
		cursor = page.cursor
	}
}

func (self *sidecarDeskMail) mark() sidecarMailMark {
	return sidecarMailMarkOf(self.timeMillis, self.id)
}
