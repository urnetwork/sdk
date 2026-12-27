//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_template_own_repositories.go -- the person's own repositories in the form of a
// template (DESIGN-UI T51). The core knows one by its id alone, so the form lists them by
// name, and SetRepository takes the Key of the one that is picked. Its id is never what a
// person reads: the form and the plan have its name in its place.

import (
	"strings"
)

// The repositories of the member as they were last read, all that this device lists.
type sidecarTemplateRepositoriesState struct {
	read sidecarRead
	rows []*SidecarStorageRepository
}

func (self *SidecarTemplatesViewController) newRepositoriesReader() *sidecarReader[sidecarTemplatesState, *sidecarStorageRepositoriesReading] {
	return &sidecarReader[sidecarTemplatesState, *sidecarStorageRepositoriesReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTemplatesState) *sidecarRead { return &state.repositories.read },
		read:   self.source.repositories,
		set: func(state *sidecarTemplatesState, reading *sidecarStorageRepositoriesReading) bool {
			state.repositories.rows = reading.rows
			return state.repositories.toPick().Len() == 0
		},
	}
}

// Reads them again quietly where a form is open: one may have been made meanwhile, or its
// access changed.
func (self *SidecarTemplatesViewController) askRepositories() {
	if self.draft != nil {
		self.repositories.ask(false)
	}
}

// What the person can pick: the finished ones that they can write to, each with a name to
// draw.
func (self *sidecarTemplateRepositoriesState) toPick() *SidecarStorageRepositoryList {
	picks := NewSidecarStorageRepositoryList()
	for _, row := range self.rows {
		if row.AccessId == SidecarStorageRepositoryWrites && !row.Unfinished {
			pick := *row
			pick.Name = self.shownName(row)
			picks.Add(&pick)
		}
	}
	return picks
}

// What tells the row from every other: its name, with the start of its id where another one
// has the same, as somebody else's may; its id where nobody named it.
func (self *sidecarTemplateRepositoriesState) shownName(row *SidecarStorageRepository) string {
	if row.Name == "" {
		return row.Key
	}
	for _, other := range self.rows {
		if other.Key != row.Key && strings.EqualFold(other.Name, row.Name) {
			start, _, _ := strings.Cut(row.Key, "-")
			return row.Name + " (" + start + ")"
		}
	}
	return row.Name
}

// The name of the one that repository is, "" for one on a git host, or that isn't listed.
func (self *sidecarTemplateRepositoriesState) nameOf(repository string) string {
	key := strings.TrimSpace(repository)
	for _, row := range self.rows {
		if row.Key == key && key != "" {
			return self.shownName(row)
		}
	}
	return ""
}

// The form as the page draws it, nil on the list.
func (self *sidecarTemplatesState) shownForm() *SidecarTemplateForm {
	if self.form == nil {
		return nil
	}
	form := *self.form
	form.Repositories = NewSidecarStorageRepositoryList()
	form.RepositoriesRead = self.repositories.read.snapshot()
	if form.Change == SidecarTemplateInstall {
		form.Repositories = self.repositories.toPick()
	}
	if name := self.repositories.nameOf(form.Repository); name != "" {
		form.Repository, form.RepositoryName = "", name
	}
	return &form
}

// The plan as the page draws it, nil before a review.
func (self *sidecarTemplatesState) shownPlan() *SidecarTemplatePlan {
	plan := self.review.shown
	if plan == nil {
		return nil
	}
	name := self.repositories.nameOf(plan.Repository)
	if name == "" {
		return plan
	}
	shown := *plan
	shown.Repository, shown.RepositoryName = "", name
	return &shown
}
