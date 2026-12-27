//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_sent_web.go -- a message's pictures that are on the web
// (DESIGN-UI.md B12, Q-UI-21). Nothing asks for one until the person taps "Load
// images", for this message and this visit alone. The core asks for them by the
// network's exit (sidecar/mail_sent_web.go), all of them at the tap: asking as the
// person scrolls would tell the sender how far they read. They are held here in
// memory until the message is left, so a picture scrolled back to is asked for no
// second time.
//
//   - SidecarMailMessageSnapshot.WebPictures says what the page offers. Beside the
//     button it says in one sentence that the sender can see that this message was
//     opened, and when.
//   - WebPictureLoad rises at each tap. From 1 on, ReadPicture gives the pictures
//     from the web too, and waits for one on its way: an app asks for each place
//     that has no picture yet, and once more as WebPictureLoad rises.

import (
	"context"
	"sync"
)

// What the page offers for the pictures on the web
// (SidecarMailMessageSnapshot.WebPictures). Keep these untyped so gomobile
// exports them on every app platform.
const (
	// the message shows none
	SidecarMailWebPicturesNone = ""
	// "Load images": LoadPictures
	SidecarMailWebPicturesOffered = "offered"
	SidecarMailWebPicturesLoading = "loading"
	// all came that this device shows
	SidecarMailWebPicturesLoaded = "loaded"
	// some did not come: LoadPictures asks for those again
	SidecarMailWebPicturesFailed = "failed"
	// this device has no way to load them
	SidecarMailWebPicturesOff = "off"
	// this is a browser's page, which has no exit to load them by and never will: the
	// page says that an app of theirs shows them, and has no button
	SidecarMailWebPicturesBrowser = "browser"
)

// What loads a message's pictures from the web, for a source that can. Each call
// ends when its ctx does.
type sidecarMailWebPictureSource interface {
	// Begins to load them, which the person asked for: what readLoadedPicture takes,
	// "" where this device loads none.
	loadPictures(ctx context.Context, id string) (string, error)
	readLoadedPicture(ctx context.Context, id string, load string, number int) (*SidecarMailPictureCopy, error)
}

// One of them, on its way or here.
type sidecarMailWebPicture struct {
	// closed once copy is set, which does not change after
	came chan struct{}
	copy *SidecarMailPictureCopy
}

func (self *sidecarMailWebPicture) wait(ctx context.Context) (*SidecarMailPictureCopy, error) {
	select {
	case <-self.came:
		return self.copy, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The pictures from the web of the message shown. The zero value has none. It is
// safe for concurrent use and calls no view, so a view's hooks can let them go.
type sidecarMailWebPictures struct {
	stateLock sync.Mutex
	pictures  map[int]*sidecarMailWebPicture
	byteCount int
	// ends the load that is out, nil for none
	cancel context.CancelFunc
}

// Begins a load of those of numbers that are not here: their numbers.
func (self *sidecarMailWebPictures) begin(numbers []int, cancel context.CancelFunc) []int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pictures == nil {
		self.pictures = map[int]*sidecarMailWebPicture{}
	}
	self.cancel = cancel
	missing := []int{}
	for _, number := range numbers {
		if picture := self.pictures[number]; picture == nil || picture.copy.ErrorId == SidecarMailPictureFailed {
			self.pictures[number] = &sidecarMailWebPicture{came: make(chan struct{})}
			missing = append(missing, number)
		}
	}
	return missing
}

// nil for one nobody asked for.
func (self *sidecarMailWebPictures) get(number int) *sidecarMailWebPicture {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pictures[number]
}

// Takes one of ctx's load, or this device's refusal of it past maxByteCount in all.
func (self *sidecarMailWebPictures) take(ctx context.Context, copied *SidecarMailPictureCopy, maxByteCount int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if ctx.Err() != nil {
		return
	}
	if maxByteCount < self.byteCount+len(copied.Data) {
		copied = &SidecarMailPictureCopy{Number: copied.Number, ErrorId: SidecarMailPictureRefused}
	}
	self.byteCount += len(copied.Data)
	self.comeWithLock(copied)
}

func (self *sidecarMailWebPictures) comeWithLock(copied *SidecarMailPictureCopy) {
	if picture := self.pictures[copied.Number]; picture != nil && picture.copy == nil {
		picture.copy = copied
		close(picture.came)
	}
}

// Ends ctx's load: whether each of them came or never will, and false for a load
// that was ended before.
func (self *sidecarMailWebPictures) end(ctx context.Context) (all bool, ok bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if ctx.Err() != nil {
		return false, false
	}
	self.endWithLock()
	for _, picture := range self.pictures {
		if picture.copy.ErrorId == SidecarMailPictureFailed {
			return false, true
		}
	}
	return true, true
}

// What is still out did not come.
func (self *sidecarMailWebPictures) endWithLock() {
	for number := range self.pictures {
		self.comeWithLock(&SidecarMailPictureCopy{Number: number, ErrorId: SidecarMailPictureFailed})
	}
	if self.cancel != nil {
		self.cancel()
		self.cancel = nil
	}
}

// Ends the load that is out. Those that came stay.
func (self *sidecarMailWebPictures) stop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.endWithLock()
}

// Lets them all go.
func (self *sidecarMailWebPictures) drop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.endWithLock()
	self.pictures = nil
	self.byteCount = 0
}

// The numbers of the places whose picture is on the web.
func (self *SidecarMailContent) webPictureNumbers() []int {
	numbers := []int{}
	if self != nil {
		for _, block := range self.Blocks.getAll() {
			if block.Picture != nil && !block.Picture.Inside {
				numbers = append(numbers, block.Picture.Number)
			}
		}
	}
	return numbers
}

// What the page offers now, by whether its source can load them, and whether it is a
// browser's page. One that is paired with the device that has the mail has them
// loaded there.
func (self *sidecarMailMessageState) shownWebPictures(can bool, inBrowser bool) string {
	content := self.shownContent()
	switch {
	case content == nil || content.WebPictureCount == 0:
		return SidecarMailWebPicturesNone
	case inBrowser && (self.book == nil || self.book.place == nil || self.book.place.mode != sidecarDeskPlacePaired):
		return SidecarMailWebPicturesBrowser
	case !can:
		return SidecarMailWebPicturesOff
	case self.webPictures == "":
		return SidecarMailWebPicturesOffered
	}
	return self.webPictures
}

// Loads the message's pictures from the web, which the person asked for on this
// page: all that are not here yet. It is not remembered for the next message or
// the next visit.
func (self *SidecarMailMessageViewController) LoadPictures() {
	self.do(func() {
		state := self.current()
		source, ok := self.source.(sidecarMailWebPictureSource)
		if !ok || !self.showing || !self.checkMember() {
			return
		}
		if offered := state.shownWebPictures(true, self.settings.InBrowser); offered != SidecarMailWebPicturesOffered && offered != SidecarMailWebPicturesFailed {
			return
		}
		ctx, cancel := context.WithCancel(self.ctx)
		numbers := self.web.begin(state.sent.webPictureNumbers(), cancel)
		self.change(func(state *sidecarMailMessageState) {
			state.webPictures = SidecarMailWebPicturesLoading
			state.webPictureLoad += 1
		})
		id := state.id
		go func() {
			off := self.loadPictures(ctx, source, id, numbers)
			self.do(func() {
				all, ok := self.web.end(ctx)
				if !ok {
					return
				}
				self.change(func(state *sidecarMailMessageState) {
					switch {
					case off:
						state.webPictures = SidecarMailWebPicturesOff
					case all:
						state.webPictures = SidecarMailWebPicturesLoaded
					default:
						state.webPictures = SidecarMailWebPicturesFailed
					}
				})
			})
		}()
	})
}

// Reads the pictures of numbers, a few at once: whether this device loads none.
func (self *SidecarMailMessageViewController) loadPictures(ctx context.Context, source sidecarMailWebPictureSource, id string, numbers []int) (off bool) {
	load, err := sidecarViewCall(ctx, func(ctx context.Context) (string, error) {
		return source.loadPictures(ctx, id)
	})
	if err != nil || load == "" {
		return err == nil
	}
	next := make(chan int, len(numbers))
	for _, number := range numbers {
		next <- number
	}
	close(next)
	reads := sync.WaitGroup{}
	for range min(self.settings.WebPictureAtOnceCount, len(numbers)) {
		reads.Add(1)
		go func() {
			defer reads.Done()
			for number := range next {
				picture, err := sidecarViewCall(ctx, func(ctx context.Context) (*SidecarMailPictureCopy, error) {
					return source.readLoadedPicture(ctx, id, load, number)
				})
				if err != nil || picture == nil {
					picture = &SidecarMailPictureCopy{Number: number, ErrorId: SidecarMailPictureFailed}
				}
				self.web.take(ctx, picture, self.settings.WebPicturesMaxByteCount)
				if ctx.Err() != nil {
					return
				}
			}
		}()
	}
	reads.Wait()
	return false
}
