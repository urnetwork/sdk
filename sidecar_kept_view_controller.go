//go:build !ios_extension && !js

package sdk

// sidecar_kept_view_controller.go -- what this device keeps of sessions whose
// work isn't saved, a part of Bot's "Left open" (DESIGN-THIRD-PASS.md entry 6,
// §57; DESIGN-UI.md's D-UI-142; owner decisions 1169 and 1177).
//
// The device saves by itself what belongs into a repository of URnetwork, and
// the folder then goes. Everything else is the person's: they push commits to an
// outside host, after the same page an agent's push has, or they delete the
// folder with all that is in it, after the page said what that is. Nothing else
// removes one, and no other device can see it.

import (
	"context"
	"errors"
	"slices"
	"time"
)

// What can become of a repository's work (SidecarKeptRepository.WayId). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the device saves it as soon as it can
	SidecarKeptSaves = "saves"
	// the person can push it: ReviewPush
	SidecarKeptPushes = "pushes"
	// it stays until the person deletes the folder, or takes it elsewhere
	SidecarKeptStays = "stays"
)

// What is being done (SidecarKeptSnapshot.ActId).
const (
	SidecarKeptActNone = ""
	// asks the host what a push would change
	SidecarKeptActReviewPush = "review_push"
	SidecarKeptActPush       = "push"
	SidecarKeptActDelete     = "delete"
)

// How the last act went (SidecarKeptSnapshot.NoticeId).
const (
	SidecarKeptNoticeNone   = ""
	SidecarKeptNoticePushed = "pushed"
	// the host had every commit already, so nothing was pushed
	SidecarKeptNoticeIsThere = "is_there"
	SidecarKeptNoticeDeleted = "deleted"
	// nothing changed; RefusalId says why
	SidecarKeptNoticeRefused = "refused"
	// the answer was lost, so nobody knows whether it was done: the page was read
	// again, and the person looks
	SidecarKeptNoticeCheck = "check"
)

// Why something was refused (SidecarKeptSnapshot.RefusalId), beside the git
// hosts' SidecarGitRefused* values.
const (
	// it is being saved, pushed or deleted
	SidecarKeptRefusedBusy = "busy"
	// the repository isn't on the person's list of Git and sign-ins
	SidecarKeptRefusedNotListed = "not_listed"
	SidecarKeptRefusedNothing   = "nothing"
	// the host changed since the push was shown: ReviewPush again
	SidecarKeptRefusedChanged = "changed"
	SidecarKeptRefusedHost    = "refused"
	// the connection ended before the host answered: ReviewPush again tells
	SidecarKeptRefusedUncertain = "uncertain"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarKeptViewListener interface {
	KeptViewChanged()
}

// The tunables of the page.
type sidecarKeptSettings struct {
	// The time to the next read while the device saves something that is shown, or
	// is at a folder. Non-positive: none.
	PollInterval time.Duration
	View         *sidecarViewSettings
}

func defaultSidecarKeptSettings() *sidecarKeptSettings {
	return &sidecarKeptSettings{
		PollInterval: 15 * time.Second,
		View:         defaultSidecarViewSettings(),
	}
}

// One repository in a folder, with work that isn't saved. Immutable.
type SidecarKeptRepository struct {
	// its place in the folder, "." for the folder itself
	Directory string `json:"directory"`
	// what it is a clone of, "" for one that was made there
	Name string `json:"name"`
	// "" for a repository in URnetwork
	HostName    string `json:"host_name"`
	CommitCount int64  `json:"commit_count"`
	FileCount   int64  `json:"file_count"`
	// a SidecarKept* value
	WayId string `json:"way_id"`
}

type SidecarKeptRepositoryList struct {
	exportedList[*SidecarKeptRepository]
}

func NewSidecarKeptRepositoryList() *SidecarKeptRepositoryList {
	return &SidecarKeptRepositoryList{
		exportedList: *newExportedList[*SidecarKeptRepository](),
	}
}

// One session's folder. Immutable.
type SidecarKeptFolder struct {
	Key string `json:"key"`
	// where it stands, which helps a person on a computer alone
	Path string `json:"path"`
	// the session, each "" where it isn't known
	Name         string `json:"name"`
	RunId        string `json:"run_id"`
	AgentId      string `json:"agent_id"`
	KeptAtMillis int64  `json:"kept_at_millis"`
	// it is from a network this device is no longer in, so nothing of it can be
	// saved or pushed
	Former bool `json:"former"`
	// something in it couldn't be read, so there may be more than Repositories says
	Unread       bool                       `json:"unread"`
	Busy         bool                       `json:"busy"`
	Repositories *SidecarKeptRepositoryList `json:"repositories"`
}

type SidecarKeptFolderList struct {
	exportedList[*SidecarKeptFolder]
}

func NewSidecarKeptFolderList() *SidecarKeptFolderList {
	return &SidecarKeptFolderList{
		exportedList: *newExportedList[*SidecarKeptFolder](),
	}
}

// What a push would do, for the person to say yes to. Immutable.
type SidecarKeptPush struct {
	FolderKey string `json:"folder_key"`
	Directory string `json:"directory"`
	// what SendPush is told, so that it sends this and nothing else
	Digest string `json:"digest"`
	// drawn as an agent's push is, without its buttons
	Detail *SidecarApprovalDetail `json:"detail"`
}

// What the page draws, and Bot's row that leads to it.
type SidecarKeptSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the folders, 0 also where Read has no answer
	Count   int64                  `json:"count"`
	Folders *SidecarKeptFolderList `json:"folders"`
	// the disk they are on has little room left. Nothing is removed for it
	DiskLow bool `json:"disk_low"`

	// a SidecarKeptAct* value, and the folder it is about, "" for none
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// the push to look at, nil for none
	Push *SidecarKeptPush `json:"push"`

	// a SidecarKeptNotice* value, with the repository's name, or the session's for
	// a folder
	NoticeId   string `json:"notice_id"`
	NoticeName string `json:"notice_name"`
	// the folder went too, as all in it is saved now
	NoticeFolderGone bool   `json:"notice_folder_gone"`
	RefusalId        string `json:"refusal_id"`
}

// What a source read. Never changed once made.
type sidecarKeptReading struct {
	folders []*SidecarKeptFolder
	diskLow bool
}

func (self *sidecarKeptReading) folder(key string) *SidecarKeptFolder {
	i := slices.IndexFunc(self.folders, func(held *SidecarKeptFolder) bool { return held.Key == key })
	if i < 0 {
		return nil
	}
	return self.folders[i]
}

// Whether what is shown changes by itself.
func (self *sidecarKeptReading) moves() bool {
	return slices.ContainsFunc(self.folders, func(folder *SidecarKeptFolder) bool {
		return folder.Busy || slices.ContainsFunc(folder.Repositories.getAll(), func(repository *SidecarKeptRepository) bool {
			return repository.WayId == SidecarKeptSaves
		})
	})
}

// How a call of a source went. A refusal is an answer, and an error is an answer
// that was lost.
type sidecarKeptEnd struct {
	refusalId string
	// what a push would do, nil where the host has it all
	push       *SidecarKeptPush
	folderGone bool
}

// Where the folders are read and changed. Every act is the person's own. Safe
// for concurrent use.
type sidecarKeptSource interface {
	folders(ctx context.Context) (*sidecarKeptReading, error)
	deleteFolder(ctx context.Context, key string) (*sidecarKeptEnd, error)
	reviewPush(ctx context.Context, key string, directory string) (*sidecarKeptEnd, error)
	sendPush(ctx context.Context, key string, directory string, digest string) (*sidecarKeptEnd, error)
}

type sidecarKeptNotice struct {
	id         string
	name       string
	folderGone bool
	refusalId  string
}

type sidecarKeptState struct {
	read    sidecarRead
	reading sidecarKeptReading

	actId  string
	actKey string
	push   *SidecarKeptPush
	notice sidecarKeptNotice
}

// The controller of the kept folders. Safe for concurrent use.
type SidecarKeptViewController struct {
	*sidecarView[sidecarKeptState]
	source   sidecarKeptSource
	settings *sidecarKeptSettings

	// the goroutine's own
	reader *sidecarReader[sidecarKeptState, *sidecarKeptReading]
	polls  sidecarViewAsks
	acts   sidecarViewSends
}

// What this device keeps, for the member signed in to api. It ends with Close, or
// with the Sidecar.
func (self *Sidecar) OpenKeptViewController(api *Api) *SidecarKeptViewController {
	return newSidecarKeptViewController(self.ctx, newSidecarViewMember(self, api), &sidecarKeptHarnessSource{owner: self}, defaultSidecarKeptSettings())
}

func newSidecarKeptViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarKeptSource, settings *sidecarKeptSettings) *SidecarKeptViewController {
	self := &SidecarKeptViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarKeptState{}, sidecarViewHooks[sidecarKeptState]{
		member: member,
		left: func(state *sidecarKeptState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() { self.reader.ask(false) },
		forget: func(state *sidecarKeptState) {
			if state.read.hidden != "" {
				state.reading = sidecarKeptReading{}
				state.push = nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarKeptState, *sidecarKeptReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarKeptState) *sidecarRead { return &state.read },
		read:   source.folders,
		set: func(state *sidecarKeptState, reading *sidecarKeptReading) bool {
			state.reading = *reading
			return len(reading.folders) == 0
		},
		done: func(err error) { self.poll() },
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarKeptViewController) AddListener(listener SidecarKeptViewListener) Sub {
	return self.listen(listener.KeptViewChanged)
}

// Reads the folders again: the person's Retry or pull. The device tries again to
// save what it can.
func (self *SidecarKeptViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Reads again in a while, as long as what is shown changes by itself.
func (self *SidecarKeptViewController) poll() {
	self.polls.drop()
	if interval := self.settings.PollInterval; 0 < interval && self.current().reading.moves() {
		// quietly, so a page that is left open doesn't keep the keychain open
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

// The folder of key where an act may begin on it, else nil.
func (self *sidecarKeptState) free(key string) *SidecarKeptFolder {
	if self.actId != SidecarKeptActNone || self.read.hidden != "" {
		return nil
	}
	if folder := self.reading.folder(key); folder != nil && !folder.Busy {
		return folder
	}
	return nil
}

// Runs one act of the person's off the goroutine, then ended with its answer, and
// reads the folders again.
func (self *SidecarKeptViewController) act(actId string, key string, name string, call func(ctx context.Context) (*sidecarKeptEnd, error), ended func(end *sidecarKeptEnd) sidecarKeptNotice) {
	self.change(func(state *sidecarKeptState) {
		state.notice = sidecarKeptNotice{}
		state.actId, state.actKey = actId, key
	})
	sidecarViewSend(self.sidecarView, &self.acts, call, func(end *sidecarKeptEnd, err error) {
		notice := sidecarKeptNotice{}
		switch {
		case errors.Is(err, errSidecarViewLeft):
		case err != nil || end == nil:
			// nobody knows what became of it
			notice.id = SidecarKeptNoticeCheck
		case end.refusalId != SidecarGitRefusedNone:
			notice.id, notice.refusalId = SidecarKeptNoticeRefused, end.refusalId
		default:
			notice = ended(end)
			notice.folderGone = end.folderGone
		}
		if notice.id != SidecarKeptNoticeNone {
			notice.name = name
		}
		self.change(func(state *sidecarKeptState) {
			state.actId, state.actKey, state.push = SidecarKeptActNone, "", nil
			state.notice = notice
			if end != nil && end.refusalId == SidecarGitRefusedNone {
				state.push = end.push
			}
		})
		self.reader.ask(false)
	})
}

// Deletes a folder with everything in it. The page said first what that is, and
// that it can't be brought back.
func (self *SidecarKeptViewController) DeleteFolder(key string) {
	self.do(func() {
		folder := self.current().free(key)
		if folder == nil {
			return
		}
		self.act(SidecarKeptActDelete, key, folder.Name, func(ctx context.Context) (*sidecarKeptEnd, error) {
			return self.source.deleteFolder(ctx, key)
		}, func(end *sidecarKeptEnd) sidecarKeptNotice {
			return sidecarKeptNotice{id: SidecarKeptNoticeDeleted}
		})
	})
}

// Asks the host what a push of a repository's commits would change there, for the
// person to look at. It sends nothing of them. The answer is Push, or that the
// host has them all.
func (self *SidecarKeptViewController) ReviewPush(key string, directory string) {
	self.do(func() {
		folder := self.current().free(key)
		if folder == nil {
			return
		}
		i := slices.IndexFunc(folder.Repositories.getAll(), func(repository *SidecarKeptRepository) bool {
			return repository.Directory == directory && repository.WayId == SidecarKeptPushes
		})
		if i < 0 {
			return
		}
		self.act(SidecarKeptActReviewPush, key, folder.Repositories.Get(i).Name, func(ctx context.Context) (*sidecarKeptEnd, error) {
			return self.source.reviewPush(ctx, key, directory)
		}, func(end *sidecarKeptEnd) sidecarKeptNotice {
			if end.push != nil {
				return sidecarKeptNotice{}
			}
			return sidecarKeptNotice{id: SidecarKeptNoticeIsThere}
		})
	})
}

// The person's yes to the push that is shown, by its digest.
func (self *SidecarKeptViewController) SendPush(digest string) {
	self.do(func() {
		state := self.current()
		push := state.push
		if push == nil || push.Digest != digest || state.actId != SidecarKeptActNone {
			return
		}
		self.act(SidecarKeptActPush, push.FolderKey, push.Detail.Subject, func(ctx context.Context) (*sidecarKeptEnd, error) {
			return self.source.sendPush(ctx, push.FolderKey, push.Directory, digest)
		}, func(end *sidecarKeptEnd) sidecarKeptNotice {
			return sidecarKeptNotice{id: SidecarKeptNoticePushed}
		})
	})
}

// Leaves the push that is shown, and sends nothing.
func (self *SidecarKeptViewController) ClosePush() {
	self.do(func() {
		self.change(func(state *sidecarKeptState) {
			if state.actId == SidecarKeptActNone {
				state.push = nil
			}
		})
	})
}

// The notice was seen.
func (self *SidecarKeptViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarKeptState) { state.notice = sidecarKeptNotice{} })
	})
}

// The page now.
func (self *SidecarKeptViewController) GetSnapshot() *SidecarKeptSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, whole, whatever version is held: its list is short.
func (self *SidecarKeptViewController) GetSnapshotSince(version int64) *SidecarKeptSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarKeptSnapshot{
		Version:          nowVersion,
		Read:             now.read.snapshot(),
		Count:            int64(len(now.reading.folders)),
		Folders:          NewSidecarKeptFolderList(),
		DiskLow:          now.reading.diskLow,
		ActId:            now.actId,
		ActKey:           now.actKey,
		Push:             now.push,
		NoticeId:         now.notice.id,
		NoticeName:       now.notice.name,
		NoticeFolderGone: now.notice.folderGone,
		RefusalId:        now.notice.refusalId,
	}
	snapshot.Folders.addAll(now.reading.folders...)
	return snapshot
}
