//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skills_view_controller.go -- the skills of the signed release, and the
// member's imports (DESIGN-UI T54; T55 draws a skill from the same snapshot).
//
//   - The release and the imports are read apart: one that fails does not hide the
//     other.
//   - A search filters what is held of the release, and reads nothing for it. It also
//     asks SkillHub's library on this device (sidecar_skills_library.go).
//   - A warning that can't be read again stays, for as long as it is of the same
//     import.

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Where skills and imports come from. Each method runs off the view's goroutine.
type sidecarSkillsSource interface {
	sidecarViewMember
	sidecarInstallSource
	featured(ctx context.Context) ([]byte, error)
	// the member's imports, or the one of a name; "" for all
	installed(ctx context.Context, name string) ([]byte, error)
	warning(ctx context.Context, name string) ([]byte, error)
}

type SidecarSkillsListener interface {
	SkillsChanged()
}

// The skills of a category. Immutable.
type SidecarSkillCategory struct {
	// the release's word for it, one of five this version has a translation of
	Name   string            `json:"name"`
	Skills *SidecarSkillList `json:"skills"`
}

type SidecarSkillCategoryList struct {
	exportedList[*SidecarSkillCategory]
}

func NewSidecarSkillCategoryList() *SidecarSkillCategoryList {
	return &SidecarSkillCategoryList{
		exportedList: *newExportedList[*SidecarSkillCategory](),
	}
}

// What the page draws. Immutable.
type SidecarSkillsSnapshot struct {
	Version int64 `json:"version"`
	// of the release. Empty is a release with none; a search that finds none has
	// content, and MatchCount 0
	Read       *SidecarReadState         `json:"read"`
	Search     string                    `json:"search"`
	Categories *SidecarSkillCategoryList `json:"categories"`
	SkillCount int                       `json:"skill_count"`
	MatchCount int                       `json:"match_count"`
	// SidecarInstallNotYet, or "". Then nothing can be got or imported, and a skill of
	// the release has no price. It can lack one with "" too: that is no price to tell
	InstallState string `json:"install_state"`
	// the member's imports, those with a warning first
	ImportsRead *SidecarReadState       `json:"imports_read"`
	Imports     *SidecarSkillImportList `json:"imports"`
	// What Search finds in SkillHub's library, nil for no search. SidecarReadUnavailable
	// where the library isn't on this device: leave the section out. Refreshing while the
	// rows are of the search before
	LibraryRead   *SidecarReadState        `json:"library_read"`
	LibrarySkills *SidecarLibrarySkillList `json:"library_skills"`
}

// The snapshot's state. Immutable.
type sidecarSkillsState struct {
	read         sidecarRead
	importsRead  sidecarRead
	installState string
	search       string
	skills       []*SidecarSkill
	imports      *SidecarSkillImportList
	categories   *SidecarSkillCategoryList
	matchCount   int
	library      sidecarSkillsLibrary
}

// The tunables of the skill screens.
type sidecarSkillSettings struct {
	// The time between two reads of an import that sets up, wakes or stops: soon
	// enough that the person sees it get there.
	RefreshInterval time.Duration
	// How long after the last change of a search the library is asked.
	LibrarySearchDelay time.Duration
	// The most of the library's skills that a search shows, the best first.
	LibrarySearchCount int
}

func defaultSidecarSkillSettings() *sidecarSkillSettings {
	return &sidecarSkillSettings{
		RefreshInterval:    3 * time.Second,
		LibrarySearchDelay: 150 * time.Millisecond,
		LibrarySearchCount: 20,
	}
}

type SidecarSkillsViewController struct {
	*sidecarView[sidecarSkillsState]
	source   sidecarSkillsSource
	library  sidecarLibrarySkillsSource
	settings *sidecarSkillSettings
	reader   *sidecarReader[sidecarSkillsState, []*SidecarSkill]
	imports  *sidecarReader[sidecarSkillsState, []*SidecarSkillImport]
	// the pause before the imports are read again
	refreshes    sidecarViewAsks
	libraryReads *sidecarReader[sidecarSkillsState, *sidecarLibrarySkills]
	// one at a time
	libraryCopies sidecarViewSends
}

// Opens the release's skills and the imports of the member signed in to api.
func (self *Sidecar) OpenSkillsViewController(api *Api) *SidecarSkillsViewController {
	return newSidecarSkillsViewController(self.ctx, newSidecarSkillsSource(self, api), newSidecarSkillLibrarySource(self, api), defaultSidecarViewSettings(), defaultSidecarSkillSettings())
}

func newSidecarSkillsViewController(ownerCtx context.Context, source sidecarSkillsSource, library sidecarLibrarySkillsSource, viewSettings *sidecarViewSettings, settings *sidecarSkillSettings) *SidecarSkillsViewController {
	self := &SidecarSkillsViewController{source: source, library: library, settings: settings}
	state := sidecarSkillsState{imports: NewSidecarSkillImportList(), categories: NewSidecarSkillCategoryList()}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, state, sidecarViewHooks[sidecarSkillsState]{
		member: source,
		left: func(state *sidecarSkillsState) {
			state.read.hidden = SidecarReadNotAllowed
			state.importsRead.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reader.ask(false)
			self.imports.ask(false)
			self.searchLibrary(false)
		},
	})
	self.reader = &sidecarReader[sidecarSkillsState, []*SidecarSkill]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) ([]*SidecarSkill, error) {
			installState := readSidecarInstallState(ctx, self.sidecarView, self.source, func(state *sidecarSkillsState, installState string) {
				state.installState = installState
			})
			return readSidecarSkills(ctx, self.source, installState)
		},
		set: func(state *sidecarSkillsState, skills []*SidecarSkill) bool {
			state.skills = skills
			state.compose()
			return len(skills) == 0
		},
	}
	self.imports = &sidecarReader[sidecarSkillsState, []*SidecarSkillImport]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillsState) *sidecarRead { return &state.importsRead },
		read:   self.readImports,
		set: func(state *sidecarSkillsState, imports []*SidecarSkillImport) bool {
			state.imports = NewSidecarSkillImportList()
			state.imports.addAll(imports...)
			state.compose()
			if slices.ContainsFunc(imports, func(item *SidecarSkillImport) bool { return item.moves() }) {
				self.do(self.refreshLater)
			}
			return len(imports) == 0
		},
	}
	self.libraryReads = self.newLibraryReader()
	return self
}

func (self *SidecarSkillsViewController) AddListener(listener SidecarSkillsListener) Sub {
	return self.listen(listener.SkillsChanged)
}

func (self *SidecarSkillsViewController) GetSnapshot() *SidecarSkillsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSkillsSnapshot{
		Version: version, Read: state.read.snapshot(), Search: state.search, Categories: state.categories, SkillCount: len(state.skills),
		MatchCount: state.matchCount, InstallState: state.installState, ImportsRead: state.importsRead.snapshot(), Imports: state.imports,
		LibrarySkills: state.library.rows(),
	}
	if state.librarySearch() != "" {
		snapshot.LibraryRead = state.library.read.snapshot()
	}
	return snapshot
}

// Reads the release and the imports again, and searches the library again.
func (self *SidecarSkillsViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		self.imports.ask(true)
		self.searchLibrary(true)
	})
}

func (self *SidecarSkillsViewController) refreshLater() {
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.RefreshInterval)
	}, func(_ bool, err error) {
		if err == nil {
			self.imports.ask(false)
		}
	})
}

// The skills of the release. Each has a price, but where nothing can be installed or
// the core says that it could not read one.
func readSidecarSkills(ctx context.Context, source interface {
	featured(ctx context.Context) ([]byte, error)
}, installState string) ([]*SidecarSkill, error) {
	encoded, err := source.featured(ctx)
	if err != nil {
		return nil, err
	}
	skills, ok := newSidecarSkills(encoded)
	if !ok || installState != SidecarInstallNotYet && slices.ContainsFunc(skills, func(skill *SidecarSkill) bool { return skill.PricePerHourNanoUsd == 0 && !skill.priceUnread }) {
		return nil, &sidecarReadError{}
	}
	return skills, nil
}

func (self *SidecarSkillsViewController) readImports(ctx context.Context) ([]*SidecarSkillImport, error) {
	encoded, err := self.source.installed(ctx, "")
	if err != nil {
		return nil, err
	}
	imports, ok := newSidecarSkillImports(encoded)
	if !ok {
		return nil, &sidecarReadError{}
	}
	held := self.heldImports()
	for i, item := range imports {
		if !item.Values.IsFeatured {
			continue
		}
		warning, err := readSidecarSkillWarning(ctx, self.source, item.reference)
		if err != nil {
			before := held[item.Name]
			if before == nil || !before.reference.same(item.reference) {
				// whether it was taken back is not known, and the person is not told it is well
				return nil, err
			}
			warning = before.Warning
		}
		item := *item
		item.Warning = warning
		imports[i] = &item
	}
	slices.SortStableFunc(imports, func(a *SidecarSkillImport, b *SidecarSkillImport) int {
		if (a.Warning != nil) != (b.Warning != nil) {
			if a.Warning != nil {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return imports, nil
}

func (self *SidecarSkillsViewController) heldImports() map[string]*SidecarSkillImport {
	state, _, _ := self.since(0)
	held := map[string]*SidecarSkillImport{}
	for _, item := range state.imports.getAll() {
		held[item.Name] = item
	}
	return held
}

// The warning of an import of the release, nil for none.
func readSidecarSkillWarning(ctx context.Context, source interface {
	warning(ctx context.Context, name string) ([]byte, error)
}, reference *sidecarSkillReference) (*SidecarSkillWarning, error) {
	if !reference.values.IsFeatured {
		return nil, nil
	}
	encoded, err := source.warning(ctx, reference.values.Name)
	if err != nil {
		return nil, err
	}
	warning, ok := newSidecarSkillWarning(encoded, reference)
	if !ok {
		return nil, &sidecarReadError{}
	}
	return warning, nil
}

// Filters the skills by the words in their name, summary, detail, repository or
// category; "" for all. The library's skills that fit it come after them.
func (self *SidecarSkillsViewController) SetSearch(search string) {
	self.do(func() {
		if self.current().search == search {
			return
		}
		self.change(func(state *sidecarSkillsState) {
			state.search = search
			state.compose()
		})
		self.searchLibrary(true)
	})
}

// Joins the skills with the imports of them, and filters them.
func (self *sidecarSkillsState) compose() {
	imports := map[string]*SidecarSkillImport{}
	updates := map[string]bool{}
	for _, item := range self.imports.getAll() {
		if item.Values.IsFeatured {
			imports[item.Name] = item
		}
	}
	words := strings.Fields(strings.ToLower(self.search))
	self.categories = NewSidecarSkillCategoryList()
	self.matchCount = 0
	var category *SidecarSkillCategory
	skills := make([]*SidecarSkill, 0, len(self.skills))
	for _, skill := range self.skills {
		item := imports[skill.Name]
		isImported, hasUpdate := item != nil, item != nil && item.Values.Commit != skill.Commit
		if skill.IsImported != isImported || skill.HasUpdate != hasUpdate {
			changed := *skill
			changed.IsImported, changed.HasUpdate = isImported, hasUpdate
			skill = &changed
		}
		skills = append(skills, skill)
		updates[skill.Name] = hasUpdate
		text := strings.ToLower(strings.Join([]string{skill.Name, skill.Summary, skill.Detail, skill.Repository, skill.Category}, "\n"))
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			continue
		}
		if category == nil || category.Name != skill.Category {
			category = &SidecarSkillCategory{Name: skill.Category, Skills: NewSidecarSkillList()}
			self.categories.Add(category)
		}
		category.Skills.Add(skill)
		self.matchCount += 1
	}
	self.skills = skills
	if slices.ContainsFunc(self.imports.getAll(), func(item *SidecarSkillImport) bool {
		return item.HasUpdate != (item.Values.IsFeatured && updates[item.Name])
	}) {
		list := NewSidecarSkillImportList()
		for _, item := range self.imports.getAll() {
			changed := *item
			changed.HasUpdate = item.Values.IsFeatured && updates[item.Name]
			list.Add(&changed)
		}
		self.imports = list
	}
}
