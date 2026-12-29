//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skills_library.go -- what the search of the Skills page finds in SkillHub's
// library on this device (DESIGN-UI.md's T54; DESIGN-COMPUTE.md §60.4), under the skills
// of the release, and Get, which copies one into the person's own skills.
//
// It is found on this device, and nothing of a search leaves it. It finds the same
// whether sessions may use the library or not, since here the person looks. Nobody at
// URnetwork read these skills.

import (
	"context"
	"maps"
	"slices"
	"strings"
)

type sidecarLibrarySkillsSource interface {
	// What fits needed best, at most count. SidecarReadUnavailable where the library isn't
	// on this device.
	find(ctx context.Context, needed string, count int) (*sidecarLibrarySkills, error)
	// Copies the library's skill of a name into the person's own. One that they have is no
	// error.
	copyToOwn(ctx context.Context, name string) error
}

// What a search found. Never written once made.
type sidecarLibrarySkills struct {
	skills []*SidecarLibrarySkill
	// the person's own, by name
	ownNames []string
}

// One of the library's skills, with its author's own words: all of them are untrusted.
// Immutable.
type SidecarLibrarySkill struct {
	// what CopyLibrarySkill takes
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// where its author publishes it, as text and no link, and its licence
	Repository string `json:"repository"`
	License    string `json:"license"`
	// the person has one of this name, which stands before the library's
	IsOwned bool `json:"is_owned"`
	Getting bool `json:"getting"`
	// why the last try to get it copied nothing: a SidecarSkillLibraryError* value or one
	// of those named beside them, with the core's words, untrusted, for
	// SidecarSkillLibraryErrorFailed
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
}

type SidecarLibrarySkillList struct {
	exportedList[*SidecarLibrarySkill]
}

func NewSidecarLibrarySkillList() *SidecarLibrarySkillList {
	return &SidecarLibrarySkillList{
		exportedList: *newExportedList[*SidecarLibrarySkill](),
	}
}

// How the copy of one skill goes that isn't among the person's own. Immutable.
type sidecarLibrarySkillCopy struct {
	getting   bool
	errorId   string
	errorText string
}

// The part of the page's state. Immutable.
type sidecarSkillsLibrary struct {
	read  sidecarRead
	found *sidecarLibrarySkills
	// by the skill's key
	copies map[string]sidecarLibrarySkillCopy
}

func (self *sidecarSkillsLibrary) rows() *SidecarLibrarySkillList {
	rows := NewSidecarLibrarySkillList()
	if self.found == nil {
		return rows
	}
	for _, skill := range self.found.skills {
		row := *skill
		held := self.copies[row.Key]
		row.IsOwned = slices.Contains(self.found.ownNames, row.Key)
		row.Getting, row.ErrorId, row.ErrorText = held.getting, held.errorId, held.errorText
		rows.Add(&row)
	}
	return rows
}

// Sets how a copy goes, the zero value for one that is over and well.
func (self *sidecarSkillsLibrary) setCopy(key string, held sidecarLibrarySkillCopy) {
	copies := maps.Clone(self.copies)
	if copies == nil {
		copies = map[string]sidecarLibrarySkillCopy{}
	}
	if copies[key] = held; held == (sidecarLibrarySkillCopy{}) {
		delete(copies, key)
	}
	self.copies = copies
}

func (self *SidecarSkillsViewController) newLibraryReader() *sidecarReader[sidecarSkillsState, *sidecarLibrarySkills] {
	return &sidecarReader[sidecarSkillsState, *sidecarLibrarySkills]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillsState) *sidecarRead { return &state.library.read },
		read: func(ctx context.Context) (*sidecarLibrarySkills, error) {
			// the person types on
			if err := sidecarViewWait(ctx, self.settings.LibrarySearchDelay); err != nil {
				return nil, err
			}
			// a later search ends this one, so it is the one that stands
			return self.library.find(ctx, self.current().librarySearch(), self.settings.LibrarySearchCount)
		},
		set: func(state *sidecarSkillsState, found *sidecarLibrarySkills) bool {
			state.library.found = found
			// what went wrong before is no news under another search
			state.library.copies = maps.Clone(state.library.copies)
			maps.DeleteFunc(state.library.copies, func(_ string, held sidecarLibrarySkillCopy) bool { return !held.getting })
			return len(found.skills) == 0
		},
		done: func(err error) {
			if err != nil {
				// what is held may be of another search
				self.change(func(state *sidecarSkillsState) {
					state.library.found, state.library.read.answered = nil, false
				})
			}
		},
	}
}

// What the library is searched for, "" for nothing.
func (self *sidecarSkillsState) librarySearch() string {
	return strings.TrimSpace(self.search)
}

// Searches the library for the search as it stands, in place of an earlier one.
func (self *SidecarSkillsViewController) searchLibrary(asked bool) {
	if self.current().librarySearch() == "" {
		self.libraryReads.drop()
		self.change(func(state *sidecarSkillsState) {
			state.library.read, state.library.found = sidecarRead{}, nil
		})
		return
	}
	self.libraryReads.ask(asked)
}

// Copies one of the library's skills (SidecarLibrarySkill.Key) into the person's own,
// for every session on every device of theirs. A newer library leaves the copy alone.
func (self *SidecarSkillsViewController) CopyLibrarySkill(key string) {
	self.do(func() {
		library := self.current().library
		rows := library.rows()
		for i := range rows.Len() {
			if row := rows.Get(i); row.Key != key || row.IsOwned || row.Getting {
				continue
			}
			self.change(func(state *sidecarSkillsState) {
				state.library.setCopy(key, sidecarLibrarySkillCopy{getting: true})
			})
			sidecarViewSend(self.sidecarView, &self.libraryCopies, func(ctx context.Context) (bool, error) {
				return true, self.library.copyToOwn(ctx, key)
			}, func(_ bool, err error) {
				self.change(func(state *sidecarSkillsState) {
					held := sidecarLibrarySkillCopy{}
					if err != nil {
						held.errorId, held.errorText = sidecarSkillLibraryErrorOf(err)
					} else if found := state.library.found; found != nil {
						state.library.found = &sidecarLibrarySkills{skills: found.skills, ownNames: append(slices.Clone(found.ownNames), key)}
					}
					state.library.setCopy(key, held)
				})
				if self.libraryReads.asks.asking() {
					// its answer would have the person's own as they were before
					self.libraryReads.drop()
					self.libraryReads.ask(true)
				}
			})
			return
		}
	})
}
