//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_file_links_view_controller.go -- the sheets of file links, from a file's own page and from Bridge: make a link
// for a file, see and end the links this device serves, and save the file of a link that was pasted.
//
// A link is a secret: who has it, on a device of the network, gets the file. So it is in no snapshot, no list and no
// error. GetMadeLink answers it while its sheet is open, for the person to copy or send, and nothing answers it later.
// A link that was pasted is not kept either: the app gives it to OpenLink again to go on.
//
// A link serves people and devices in the network only, and only while what serves it runs (WhileId), which the sheet
// says before the link is made.

import (
	"context"
	"errors"
	"slices"
	"time"
)

// How far making or opening a link is (SidecarFileLinksSnapshot.MakeStepId, OpenStepId).
const (
	SidecarFileLinkStepNone = ""
	// the file is read, or comes
	SidecarFileLinkStepRuns = "runs"
	// GetMadeLink has the link, or the file is saved
	SidecarFileLinkStepDone   = "done"
	SidecarFileLinkStepFailed = "failed"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarFileLinksViewListener interface {
	FileLinksViewChanged()
}

// The tunables of the sheets.
type sidecarFileLinksSettings struct {
	// The time to the next read while a link is served: another device's use of it is news that nobody tells.
	// Non-positive: none.
	PollInterval time.Duration
	View         *sidecarViewSettings
}

func defaultSidecarFileLinksSettings() *sidecarFileLinksSettings {
	return &sidecarFileLinksSettings{
		PollInterval: 5 * time.Second,
		View:         defaultSidecarViewSettings(),
	}
}

// One link this device serves. Immutable. It does not hold the link.
type SidecarFileLink struct {
	// names it to EndLink
	Id string `json:"id"`
	// the file's name, "" where the record can't be read
	Name string `json:"name"`
	// how often it can be opened in all, 0 for any number, and how often it still can, -1 for any number
	UseCount     int64 `json:"use_count"`
	UseLeftCount int64 `json:"use_left_count"`
	EndsAtMillis int64 `json:"ends_at_millis"`
	// it can be opened now. Otherwise it waits for a connection
	Serving bool `json:"serving"`
	// its record can't be read, so it serves nobody and can only be ended
	Unread bool `json:"unread"`
	Ending bool `json:"ending"`
}

type SidecarFileLinkList struct {
	exportedList[*SidecarFileLink]
}

func NewSidecarFileLinkList() *SidecarFileLinkList {
	return &SidecarFileLinkList{
		exportedList: *newExportedList[*SidecarFileLink](),
	}
}

// What the sheets draw.
type SidecarFileLinksSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarFileLinkWhile* value: say it before a link is made
	WhileId string `json:"while_id"`
	// the links, the one that ends first first. Count is 0 also where Read has no answer
	Count int64                `json:"count"`
	Links *SidecarFileLinkList `json:"links"`
	// why the last EndLink failed, a SidecarFileLinkError* value, "" for none
	EndErrorId string `json:"end_error_id"`

	// a SidecarFileLinkStep* value
	MakeStepId string `json:"make_step_id"`
	MakeName   string `json:"make_name"`
	// a SidecarFileLinkError* value where it failed
	MakeErrorId string `json:"make_error_id"`
	// of the link that was made
	MadeUseCount     int64 `json:"made_use_count"`
	MadeEndsAtMillis int64 `json:"made_ends_at_millis"`

	// a SidecarFileLinkStep* value
	OpenStepId  string `json:"open_step_id"`
	OpenErrorId string `json:"open_error_id"`
	// what has come of the file, and its size, 0 until it is known
	OpenByteCount      int64 `json:"open_byte_count"`
	OpenTotalByteCount int64 `json:"open_total_byte_count"`
	// where the file is, once it is saved: OpenLink's path, or in ur.io's page the name that the page takes it by, once
	OpenedFile string `json:"opened_file"`
}

type sidecarFileLinksState struct {
	read       sidecarRead
	links      []*SidecarFileLink
	endErrorId string

	makeStepId  string
	makeName    string
	makeErrorId string
	made        *sidecarFileLinkMade

	openStepId  string
	openErrorId string
	openBytes   int64
	openTotal   int64
	openedFile  string
}

// What a get answered.
type sidecarFileLinkOpened struct {
	file string
	// some of the file had come
	began bool
}

// The controller of the file links. Safe for concurrent use.
type SidecarFileLinksViewController struct {
	*sidecarView[sidecarFileLinksState]
	source   sidecarFileLinksSource
	settings *sidecarFileLinksSettings

	// the goroutine's own
	reader *sidecarReader[sidecarFileLinksState, []*sidecarFileLinkRead]
	polls  sidecarViewAsks
	makes  sidecarViewSends
	ends   sidecarViewSends
	opens  sidecarViewSends
	// which sheet a link was asked for by, and a file: a later one, or a closed one, takes no answer of an earlier
	makeGeneration uint64
	openGeneration uint64
	cancelOpen     context.CancelFunc
	// where the last open writes, whose rest goes with its sheet
	openPath string
}

func newSidecarFileLinksViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarFileLinksSource, settings *sidecarFileLinksSettings) *SidecarFileLinksViewController {
	self := &SidecarFileLinksViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarFileLinksState{}, sidecarViewHooks[sidecarFileLinksState]{
		member: member,
		left: func(state *sidecarFileLinksState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() { self.reader.ask(false) },
		stop: func() {
			if self.ended() {
				self.dropOpen()
				self.source.close()
			}
		},
		forget: func(state *sidecarFileLinksState) {
			if self.ended() || state.read.hidden != "" {
				state.links = nil
				state.made = nil
				state.makeStepId, state.makeName, state.makeErrorId = SidecarFileLinkStepNone, "", ""
			}
		},
	})
	self.reader = &sidecarReader[sidecarFileLinksState, []*sidecarFileLinkRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarFileLinksState) *sidecarRead { return &state.read },
		read:   source.list,
		set: func(state *sidecarFileLinksState, reads []*sidecarFileLinkRead) bool {
			ending := map[string]bool{}
			for _, link := range state.links {
				ending[link.Id] = link.Ending
			}
			links := []*SidecarFileLink{}
			for _, read := range reads {
				links = append(links, &SidecarFileLink{
					Id: read.token, Name: read.name, UseCount: read.uses, UseLeftCount: read.usesLeft, EndsAtMillis: read.endsAt, Serving: read.serving,
					Unread: read.unread, Ending: ending[read.token],
				})
			}
			slices.SortStableFunc(links, func(a *SidecarFileLink, b *SidecarFileLink) int {
				if a.EndsAtMillis < b.EndsAtMillis {
					return -1
				}
				if b.EndsAtMillis < a.EndsAtMillis {
					return 1
				}
				return 0
			})
			state.links = links
			return len(links) == 0
		},
		done: func(err error) { self.poll() },
	}
	return self
}

// Whether the controller closed. A stop alone forgets nothing: a person who sends the link leaves the app for another
// one, and comes back to the sheet.
func (self *SidecarFileLinksViewController) ended() bool {
	return self.sidecarView.ctx.Err() != nil
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarFileLinksViewController) AddListener(listener SidecarFileLinksViewListener) Sub {
	return self.listen(listener.FileLinksViewChanged)
}

// Reads the links again: the person's Retry or pull.
func (self *SidecarFileLinksViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Reads again in a while, as long as a link stands.
func (self *SidecarFileLinksViewController) poll() {
	self.polls.drop()
	if interval := self.settings.PollInterval; 0 < interval && 0 < len(self.current().links) {
		// quietly, so a sheet that is left open doesn't keep the keychain open
		self.sidecarView.asking(true, func() {
			sidecarViewAsk(self.sidecarView, &self.polls, func(ctx context.Context) (bool, error) {
				return true, sidecarViewWait(ctx, interval)
			}, func(waited bool, err error) {
				if err == nil {
					self.reader.ask(false)
				}
			})
		})
	}
}

// Makes a link for the file at path, which useCount of the network's people and devices can open, 0 for any number,
// for expiresMillis from now: the person's own yes, given on the sheet that said for whom and how long.
//
// The file at path is read, and never moved, changed or deleted, whatever becomes of the link. On a phone the link
// serves a copy of its own, which is deleted as the link ends: what the app itself copied to have a path at all, it
// deletes once MakeStepId is done or the sheet closes, since a try again after a failure reads it once more. name is
// what the list calls it. On a computer the link serves the file at path, and name is not read: if the file changes, the
// link stops working. In ur.io's page path is the picked file's name there (AddPageFile), and the page's memory holds the
// file until the link ends.
func (self *SidecarFileLinksViewController) MakeLink(path string, name string, useCount int64, expiresMillis int64) {
	self.do(func() {
		if self.current().makeStepId == SidecarFileLinkStepRuns || useCount < 0 || int64(sidecarFileLinkUsesMaxCount) < useCount || expiresMillis <= 0 {
			return
		}
		self.makeGeneration += 1
		generation := self.makeGeneration
		self.change(func(state *sidecarFileLinksState) {
			state.makeStepId, state.makeName, state.makeErrorId, state.made = SidecarFileLinkStepRuns, name, "", nil
		})
		args := &sidecarFileLinkArgs{path: path, name: name, uses: uint32(useCount), expires: time.Duration(expiresMillis) * time.Millisecond}
		sidecarViewSend(self.sidecarView, &self.makes, func(ctx context.Context) (*sidecarFileLinkMade, error) {
			// a person who closes the view doesn't wait for a large file to be read
			ctx, cancel := sidecarViewOpenCtx(ctx)
			defer cancel()
			return self.source.make(ctx, args)
		}, func(made *sidecarFileLinkMade, err error) {
			if generation == self.makeGeneration {
				self.change(func(state *sidecarFileLinksState) {
					if err != nil {
						state.makeStepId, state.makeErrorId = SidecarFileLinkStepFailed, sidecarFileLinkErrorId(err, false)
						return
					}
					state.makeStepId, state.made = SidecarFileLinkStepDone, made
				})
			}
			self.reader.ask(false)
		})
	})
}

// The link that was made, whole, "" for none: for the person to copy or send, and for nothing else. The app keeps it
// nowhere, and shows it nowhere but on the sheet that made it. In ur.io the key origin's frame asks it, never the page.
func (self *SidecarFileLinksViewController) GetMadeLink() string {
	if made := self.current().made; made != nil && self.checkMember() {
		return made.link
	}
	return ""
}

// The sheet of a new link closed: the link is forgotten here, and serves on. One that is being made is made still, and
// is in the list.
func (self *SidecarFileLinksViewController) CloseMade() {
	self.do(func() {
		self.makeGeneration += 1
		self.change(func(state *sidecarFileLinksState) {
			state.makeStepId, state.makeName, state.makeErrorId, state.made = SidecarFileLinkStepNone, "", "", nil
		})
	})
}

// Ends a link: nobody can open it any more, and who is getting the file now is cut off.
func (self *SidecarFileLinksViewController) EndLink(id string) {
	self.do(func() {
		if !self.setEnding(id, true) {
			return
		}
		sidecarViewSend(self.sidecarView, &self.ends, func(ctx context.Context) (bool, error) {
			return true, self.source.end(ctx, id)
		}, func(ended bool, err error) {
			self.setEnding(id, false)
			self.change(func(state *sidecarFileLinksState) {
				state.endErrorId = sidecarFileLinkErrorId(err, false)
				if err == nil {
					state.links = slices.DeleteFunc(slices.Clone(state.links), func(link *SidecarFileLink) bool { return link.Id == id })
				}
			})
			self.reader.ask(false)
		})
	})
}

// Marks the link of id, and says whether it was there without the mark, or with it.
func (self *SidecarFileLinksViewController) setEnding(id string, ending bool) bool {
	i := slices.IndexFunc(self.current().links, func(link *SidecarFileLink) bool { return link.Id == id && link.Ending != ending })
	if i < 0 {
		return false
	}
	self.change(func(state *sidecarFileLinksState) {
		link := *state.links[i]
		link.Ending = ending
		state.links = slices.Clone(state.links)
		state.links[i] = &link
		state.endErrorId = ""
	})
	return true
}

// Saves the file of the link in text, as the person pasted it, at path, where no file is yet. A link has no name for
// its file, so the person chooses one. On a phone path is in the app's own storage, and the app hands the file on once it
// is saved. In ur.io's page path is "". After a failure, called again with the same two it goes on from where it was, and that is still the same
// one use of the link.
func (self *SidecarFileLinksViewController) OpenLink(text string, path string) {
	self.do(func() {
		if self.current().openStepId == SidecarFileLinkStepRuns {
			return
		}
		if self.openPath != "" && self.openPath != path {
			self.dropOpen()
		}
		self.openGeneration += 1
		generation := self.openGeneration
		link, err := sidecarFileLinkOf(text)
		if err != nil {
			self.change(func(state *sidecarFileLinksState) {
				state.openStepId, state.openErrorId = SidecarFileLinkStepFailed, SidecarFileLinkErrorNoLink
				state.openBytes, state.openTotal, state.openedFile = 0, 0, ""
			})
			return
		}
		self.openPath = path
		openCtx, cancel := context.WithCancel(context.Background())
		self.cancelOpen = cancel
		self.change(func(state *sidecarFileLinksState) {
			state.openStepId, state.openErrorId, state.openedFile = SidecarFileLinkStepRuns, "", ""
		})
		sidecarViewSend(self.sidecarView, &self.opens, func(ctx context.Context) (*sidecarFileLinkOpened, error) {
			defer clear(link.Secret)
			ctx, done := sidecarViewOpenCtx(ctx)
			defer done()
			stop := context.AfterFunc(openCtx, done)
			defer stop()
			opened := &sidecarFileLinkOpened{}
			file, err := self.source.get(ctx, link, path, func(byteCount int64, total int64) {
				opened.began = true
				self.do(func() {
					if generation == self.openGeneration {
						self.change(func(state *sidecarFileLinksState) { state.openBytes, state.openTotal = byteCount, total })
					}
				})
			})
			if openCtx.Err() != nil || errors.Is(ctx.Err(), context.Canceled) && err != nil {
				// the sheet closed, so nobody goes on from what is there
				self.source.drop(path)
			}
			opened.file = file
			return opened, err
		}, func(opened *sidecarFileLinkOpened, err error) {
			cancel()
			if generation != self.openGeneration {
				return
			}
			self.cancelOpen = nil
			self.change(func(state *sidecarFileLinksState) {
				if err != nil {
					state.openStepId, state.openErrorId = SidecarFileLinkStepFailed, sidecarFileLinkErrorId(err, opened != nil && opened.began)
					return
				}
				state.openStepId, state.openedFile = SidecarFileLinkStepDone, opened.file
			})
		})
	})
}

// The sheet closed: a file that still comes stops, and what had come of it is deleted. A file that is saved stays.
func (self *SidecarFileLinksViewController) CloseOpened() {
	self.do(func() {
		self.dropOpen()
		self.openGeneration += 1
		self.change(func(state *sidecarFileLinksState) {
			state.openStepId, state.openErrorId, state.openBytes, state.openTotal, state.openedFile = SidecarFileLinkStepNone, "", 0, 0, ""
		})
	})
}

// Ends the open that runs, or drops what a failed one left at its path.
func (self *SidecarFileLinksViewController) dropOpen() {
	path := self.openPath
	self.openPath = ""
	switch {
	case self.cancelOpen != nil:
		self.cancelOpen()
		self.cancelOpen = nil
	case self.current().openStepId == SidecarFileLinkStepFailed:
		self.source.drop(path)
	}
}

// The sheets now.
func (self *SidecarFileLinksViewController) GetSnapshot() *SidecarFileLinksSnapshot {
	return self.GetSnapshotSince(0)
}

// The sheets now, whole, whatever version is held: the list is short.
func (self *SidecarFileLinksViewController) GetSnapshotSince(version int64) *SidecarFileLinksSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarFileLinksSnapshot{
		Version:            nowVersion,
		Read:               now.read.snapshot(),
		WhileId:            self.source.whileId(),
		Count:              int64(len(now.links)),
		Links:              NewSidecarFileLinkList(),
		EndErrorId:         now.endErrorId,
		MakeStepId:         now.makeStepId,
		MakeName:           now.makeName,
		MakeErrorId:        now.makeErrorId,
		OpenStepId:         now.openStepId,
		OpenErrorId:        now.openErrorId,
		OpenByteCount:      now.openBytes,
		OpenTotalByteCount: now.openTotal,
		OpenedFile:         now.openedFile,
	}
	snapshot.Links.addAll(now.links...)
	if now.made != nil {
		snapshot.MadeUseCount, snapshot.MadeEndsAtMillis = now.made.uses, now.made.endsAt
	}
	return snapshot
}
