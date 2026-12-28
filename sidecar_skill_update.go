//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_update.go -- what an update of an import changes (DESIGN-UI T58),
// held to the import it was asked for: what is not wholly of it is refused.

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// A value that changes. Immutable, and untrusted.
type SidecarSkillChange struct {
	// a SidecarSkillField* value, or "commit" or "price_per_hour_nano_usd"
	Key string `json:"key"`
	// "" before for one that was not known
	Before string `json:"before"`
	After  string `json:"after"`
}

type SidecarSkillChangeList struct {
	exportedList[*SidecarSkillChange]
}

func NewSidecarSkillChangeList() *SidecarSkillChangeList {
	return &SidecarSkillChangeList{
		exportedList: *newExportedList[*SidecarSkillChange](),
	}
}

// What changes with no field of its own (SidecarSkillChange.Key).
const (
	SidecarSkillChangeCommit = "commit"
	SidecarSkillChangePrice  = "price_per_hour_nano_usd"
)

// A commit between the two versions. Immutable, and untrusted.
type SidecarSkillCommit struct {
	Commit  string `json:"commit"`
	Date    string `json:"date"`
	Author  string `json:"author"`
	Message string `json:"message"`
}

type SidecarSkillCommitList struct {
	exportedList[*SidecarSkillCommit]
}

func NewSidecarSkillCommitList() *SidecarSkillCommitList {
	return &SidecarSkillCommitList{
		exportedList: *newExportedList[*SidecarSkillCommit](),
	}
}

// A file that changes. Immutable, and untrusted.
type SidecarSkillFile struct {
	// its path, for OpenFile
	Key string `json:"key"`
	// it is new, or goes away; neither for one that changes
	IsNew     bool `json:"is_new"`
	IsRemoved bool `json:"is_removed"`
}

type SidecarSkillFileList struct {
	exportedList[*SidecarSkillFile]
}

func NewSidecarSkillFileList() *SidecarSkillFileList {
	return &SidecarSkillFileList{
		exportedList: *newExportedList[*SidecarSkillFile](),
	}
}

// The files of an area. Immutable.
type SidecarSkillFileGroup struct {
	// setup, hooks or server, which can run by themselves, or file
	Area  string                `json:"area"`
	Files *SidecarSkillFileList `json:"files"`
}

type SidecarSkillFileGroupList struct {
	exportedList[*SidecarSkillFileGroup]
}

func NewSidecarSkillFileGroupList() *SidecarSkillFileGroupList {
	return &SidecarSkillFileGroupList{
		exportedList: *newExportedList[*SidecarSkillFileGroup](),
	}
}

// An update, whole (T58). Immutable.
type SidecarSkillUpdate struct {
	// the import as it would be, with its items, sites, notices and price
	After *SidecarSkillPreview `json:"after"`
	// only what changes. The price is in it when it does, or was not known
	Changes *SidecarSkillChangeList `json:"changes"`
	// the items that come on, and those that go off
	ItemsOn  *StringList `json:"items_on"`
	ItemsOff *StringList `json:"items_off"`
	// the licences that change: the update asks for them by themselves
	Licences  *SidecarSkillLicenceList   `json:"licences"`
	Commits   *SidecarSkillCommitList    `json:"commits"`
	Files     *SidecarSkillFileGroupList `json:"files"`
	FileCount int                        `json:"file_count"`

	needsLicence bool
	digest       string
}

var sidecarSkillAreas = []string{"setup", "hooks", "server", "file"}

// The update of an import (sidecar.ProgramImportUpdate), with a file's texts when
// path is one, false for one that is not of it.
func newSidecarSkillUpdate(object sidecarJsonObject, current *SidecarSkillImport, path string) (*SidecarSkillUpdate, bool) {
	before, beforeRead := newSidecarSkillReference(object.object("before"), true)
	after, afterRead := newSidecarSkillPreview(object.object("after"))
	digest := object.exactText("digest")
	filePath, _ := object.object("file").text("path")
	if !beforeRead || !afterRead || !before.same(current.reference) || !sidecarDigestFits(digest) || object.has("file") != (path != "") || filePath != path ||
		after.Values.Name != before.values.Name || after.Values.Source != before.values.Source || after.Values.IsFeatured != before.values.IsFeatured ||
		after.reference.updateOf != before.values.Commit || after.Values.Commit == before.values.Commit {
		return nil, false
	}
	update := &SidecarSkillUpdate{
		After: after, Changes: NewSidecarSkillChangeList(), ItemsOn: NewStringList(), ItemsOff: NewStringList(), Licences: NewSidecarSkillLicenceList(),
		Commits: NewSidecarSkillCommitList(), Files: NewSidecarSkillFileGroupList(), digest: digest,
	}
	licences, licencesRead := object.wholeObjects("licences")
	commits, commitsRead := object.wholeObjects("commits")
	files, filesRead := object.wholeObjects("files")
	if !licencesRead || !commitsRead || !filesRead || !update.setFiles(files) {
		return nil, false
	}
	for _, one := range licences {
		update.Licences.Add(&SidecarSkillLicence{Folder: one.shownText("folder"), Before: one.shownText("before"), Licence: one.shownText("after")})
	}
	// only what the release did not review asks the person about its licence
	update.needsLicence = object.flag("needs_licence_review")
	if update.needsLicence != (!before.values.IsFeatured && 0 < len(licences)) {
		return nil, false
	}
	for _, one := range commits {
		update.Commits.Add(&SidecarSkillCommit{
			Commit: one.exactText("commit"), Date: one.shownText("date"), Author: one.shownText("author"), Message: one.shownText("message"),
		})
	}
	for _, key := range after.reference.on {
		if !slices.Contains(before.on, key) {
			update.ItemsOn.Add(key)
		}
	}
	for _, key := range before.on {
		if !slices.Contains(after.reference.on, key) {
			update.ItemsOff.Add(key)
		}
	}
	update.setChanges(before.values, current.PricePerHourNanoUsd)
	return update, true
}

func (self *SidecarSkillUpdate) setFiles(files []sidecarJsonObject) bool {
	byArea := map[string]*SidecarSkillFileGroup{}
	keys := map[string]bool{}
	for _, one := range files {
		beforeDigest, _ := one.text("before")
		afterDigest, _ := one.text("after")
		file := &SidecarSkillFile{Key: one.exactText("path"), IsNew: beforeDigest == "", IsRemoved: afterDigest == ""}
		area, _ := one.text("area")
		if file.Key == "" || keys[file.Key] || file.IsNew && file.IsRemoved {
			return false
		}
		if !slices.Contains(sidecarSkillAreas, area) {
			area = "file"
		}
		keys[file.Key] = true
		if byArea[area] == nil {
			byArea[area] = &SidecarSkillFileGroup{Area: area, Files: NewSidecarSkillFileList()}
		}
		byArea[area].Files.Add(file)
	}
	for _, area := range sidecarSkillAreas {
		if group := byArea[area]; group != nil {
			self.Files.Add(group)
		}
	}
	self.FileCount = len(files)
	return true
}

func (self *SidecarSkillUpdate) file(key string) *SidecarSkillFile {
	for _, group := range self.Files.getAll() {
		for _, file := range group.Files.getAll() {
			if file.Key == key {
				return file
			}
		}
	}
	return nil
}

func (self *SidecarSkillUpdate) setChanges(before *SidecarSkillValues, priceBefore int64) {
	after := self.After.Values
	env := func(values *SidecarSkillValues) string {
		lines := []string{}
		for _, one := range values.Env.getAll() {
			lines = append(lines, one.Name+"="+one.Text)
		}
		return strings.Join(lines, "\n")
	}
	add := func(key string, before string, after string) {
		if before != after {
			self.Changes.Add(&SidecarSkillChange{Key: key, Before: before, After: after})
		}
	}
	priceText := ""
	if priceBefore != 0 {
		priceText = strconv.FormatInt(priceBefore, 10)
	}
	add(SidecarSkillChangePrice, priceText, strconv.FormatInt(self.After.Offer.PricePerHourNanoUsd, 10))
	add(SidecarSkillFieldBudget, sidecarUsdText(before.BudgetMonthNanoUsd), sidecarUsdText(after.BudgetMonthNanoUsd))
	add(SidecarSkillFieldEgress, before.Egress, after.Egress)
	add(SidecarSkillFieldRuntimeHosts, strings.Join(before.RuntimeHosts.getAll(), "\n"), strings.Join(after.RuntimeHosts.getAll(), "\n"))
	add(SidecarSkillFieldSetupHosts, strings.Join(before.SetupHosts.getAll(), "\n"), strings.Join(after.SetupHosts.getAll(), "\n"))
	add(SidecarSkillFieldEnv, env(before), env(after))
	add(SidecarSkillFieldRepository, before.Repository, after.Repository)
	add(SidecarSkillFieldHarness, before.Harness, after.Harness)
	add(SidecarSkillFieldModel, before.Model, after.Model)
	add(SidecarSkillFieldSize, before.Size, after.Size)
	add(SidecarSkillFieldIdleStop, strconv.Itoa(before.IdleStopMinutes), strconv.Itoa(after.IdleStopMinutes))
	add(SidecarSkillFieldSetupMinutes, strconv.Itoa(before.SetupMinutes), strconv.Itoa(after.SetupMinutes))
	add(SidecarSkillChangeCommit, before.Commit, after.Commit)
}

// A file of an update, opened. Immutable, and untrusted.
type SidecarSkillFileText struct {
	File *SidecarSkillFile `json:"file"`
	// Lines is not ready yet, or could not be read
	Loading bool `json:"loading"`
	Failed  bool `json:"failed"`
	// it is no text: nothing of it is shown
	Binary bool `json:"binary"`
	// what changes, with the lines between folded
	Lines        *SidecarDiffLineList `json:"lines"`
	AddedCount   int                  `json:"added_count"`
	RemovedCount int                  `json:"removed_count"`
}

// The texts of a file (sidecar.ProgramImportFilePreview), line by line.
func newSidecarSkillFileText(object sidecarJsonObject, file *SidecarSkillFile) (*SidecarSkillFileText, bool) {
	text := &SidecarSkillFileText{File: file, Binary: object.flag("binary"), Lines: NewSidecarDiffLineList()}
	if text.Binary {
		return text, true
	}
	var before, after *string
	if object.has("before") && json.Unmarshal(object["before"], &before) != nil || object.has("after") && json.Unmarshal(object["after"], &after) != nil ||
		before == nil && after == nil {
		return nil, false
	}
	textOf := func(text *string) string {
		if text == nil {
			return ""
		}
		return sidecarShownText(*text)
	}
	text.Lines = newSidecarLineDiff(textOf(before), textOf(after))
	for _, line := range text.Lines.getAll() {
		switch line.Kind {
		case SidecarDiffAdded:
			text.AddedCount += 1
		case SidecarDiffRemoved:
			text.RemovedCount += 1
		}
	}
	return text, true
}
