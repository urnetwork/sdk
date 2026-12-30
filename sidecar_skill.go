//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill.go -- skills and packs as the screens show them (DESIGN-UI T54 to
// T59): one of the signed release, one read from a link before it is imported, and
// one that is imported.
//
//   - Everything a source wrote is untrusted text. What the person agrees to is
//     what is sent: a value that would show as another is refused, not cleaned.
//   - A reference goes back to the core as it came, with the fields this version
//     does not know, and is compared whole.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Where an import is (SidecarSkillReceipt.Phase, SidecarSkillImport.Phase), ""
// for one this version does not know. Keep these untyped so gomobile exports them
// on every app platform.
const (
	// it waits for an approval, reads its files, sets up, and is kept
	SidecarSkillPhaseApproval = "approval"
	SidecarSkillPhaseFetch    = "fetch"
	SidecarSkillPhaseSetup    = "setup"
	SidecarSkillPhaseInstall  = "install"
	SidecarSkillPhaseSnapshot = "snapshot"

	SidecarSkillPhaseReady    = "ready"
	SidecarSkillPhaseRunning  = "running"
	SidecarSkillPhaseWaking   = "waking"
	SidecarSkillPhaseStopping = "stopping"
	SidecarSkillPhaseStopped  = "stopped"
	SidecarSkillPhaseFailed   = "failed"
	// its machine can't be read now
	SidecarSkillPhaseUnavailable = "unavailable"
	SidecarSkillPhaseUnknown     = ""
)

var sidecarSkillPhases = []string{
	SidecarSkillPhaseApproval, SidecarSkillPhaseFetch, SidecarSkillPhaseSetup, SidecarSkillPhaseInstall, SidecarSkillPhaseSnapshot,
	SidecarSkillPhaseReady, SidecarSkillPhaseRunning, SidecarSkillPhaseWaking, SidecarSkillPhaseStopping, SidecarSkillPhaseStopped,
	SidecarSkillPhaseFailed, SidecarSkillPhaseUnavailable,
}

func sidecarSkillPhaseOf(phase string) string {
	if slices.Contains(sidecarSkillPhases, phase) {
		return phase
	}
	return SidecarSkillPhaseUnknown
}

// The order the release's categories are shown in. One it gains later comes
// after, under its own name.
var sidecarSkillCategories = []string{
	"Engineering", "Apps and media", "Documents and data", "Business and writing", "Infrastructure and security",
}

// A name with a text: a command and what it does, a variable and its value, a site
// and why. Immutable, and untrusted.
type SidecarSkillFact struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type SidecarSkillFactList struct {
	exportedList[*SidecarSkillFact]
}

func NewSidecarSkillFactList() *SidecarSkillFactList {
	return &SidecarSkillFactList{
		exportedList: *newExportedList[*SidecarSkillFact](),
	}
}

// A folder's licence. Immutable.
type SidecarSkillLicence struct {
	Folder      string `json:"folder"`
	Licence     string `json:"licence"`
	Attribution string `json:"attribution"`
	// what the licence asks to be shown with it, whole
	Notice string `json:"notice"`
	// of a change: the licence before
	Before string `json:"before"`
}

type SidecarSkillLicenceList struct {
	exportedList[*SidecarSkillLicence]
}

func NewSidecarSkillLicenceList() *SidecarSkillLicenceList {
	return &SidecarSkillLicenceList{
		exportedList: *newExportedList[*SidecarSkillLicence](),
	}
}

// A skill of the signed release (T54, T55). Immutable.
type SidecarSkill struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	// "owner/repository", the exact commit, and the day of that version
	Repository string                `json:"repository"`
	Commit     string                `json:"commit"`
	Date       string                `json:"date"`
	Harness    string                `json:"harness"`
	Commands   *SidecarSkillFactList `json:"commands"`
	// the sites it talks to once it runs, and those its setup reads
	Sites      *StringList              `json:"sites"`
	SetupHosts *StringList              `json:"setup_hosts"`
	Licences   *SidecarSkillLicenceList `json:"licences"`
	// of the machine it runs on; 0 is no price to tell, never one of nothing: nobody
	// provides one (InstallState), or it can't be read now. Then a review reads it again,
	// and shows it or says what is wrong
	PricePerHourNanoUsd int64 `json:"price_per_hour_nano_usd"`
	// it is imported, and at another version than the release has now
	IsImported bool `json:"is_imported"`
	HasUpdate  bool `json:"has_update"`

	// of the files at the commit
	treeSha256 string
	// the core could not read the price
	priceUnread bool
}

type SidecarSkillList struct {
	exportedList[*SidecarSkill]
}

func NewSidecarSkillList() *SidecarSkillList {
	return &SidecarSkillList{
		exportedList: *newExportedList[*SidecarSkill](),
	}
}

// The facts of an object of texts, by name.
func (self sidecarJsonObject) facts(name string) (*SidecarSkillFactList, bool) {
	facts := NewSidecarSkillFactList()
	if !self.has(name) {
		return facts, true
	}
	var texts map[string]string
	if json.Unmarshal(self[name], &texts) != nil {
		return facts, false
	}
	for _, key := range slices.Sorted(maps.Keys(texts)) {
		if sidecarShownText(key) != key {
			return facts, false
		}
		facts.Add(&SidecarSkillFact{Name: key, Text: sidecarShownText(texts[key])})
	}
	return facts, true
}

// The release's skills in the order they are shown, false for an answer this
// version can't read whole.
func newSidecarSkills(encoded []byte) ([]*SidecarSkill, bool) {
	var cards []json.RawMessage
	if json.Unmarshal(encoded, &cards) != nil {
		return nil, false
	}
	skills := []*SidecarSkill{}
	names := map[string]bool{}
	for _, card := range cards {
		object := newSidecarJsonObject(card)
		pin := object.object("skill")
		skill := &SidecarSkill{
			Name: pin.exactText("name"), Category: pin.exactText("category"), Summary: pin.shownText("summary"), Detail: pin.shownText("detail"),
			Repository: pin.exactText("repo"), Commit: pin.exactText("commit"), Date: pin.shownText("date"), Harness: pin.exactText("harness"),
			Licences: NewSidecarSkillLicenceList(), treeSha256: pin.exactText("tree_sha256"),
		}
		skill.Key = skill.Name
		var priceRead bool
		skill.PricePerHourNanoUsd, priceRead = object.count("price_per_hour")
		skill.priceUnread = object.flag("price_unread")
		folders, foldersRead := pin.wholeObjects("folders")
		for _, folder := range folders {
			skill.Licences.Add(&SidecarSkillLicence{
				Folder: folder.shownText("path"), Licence: folder.shownText("licence"), Attribution: folder.shownText("attribution"), Notice: folder.shownText("notice"),
			})
		}
		var commandsRead, sitesRead, hostsRead bool
		skill.Commands, commandsRead = pin.facts("commands")
		skill.Sites, sitesRead = pin.plainNames("sites")
		skill.SetupHosts, hostsRead = pin.plainNames("hosts")
		if skill.Name == "" || names[skill.Name] || skill.Category == "" || skill.Summary == "" || skill.Repository == "" || skill.Harness == "" ||
			len(skill.Commit) != 40 || strings.Trim(skill.Commit, "0123456789abcdef") != "" || !sidecarDigestFits(skill.treeSha256) || !priceRead ||
			skill.priceUnread && skill.PricePerHourNanoUsd != 0 ||
			!foldersRead || len(folders) == 0 || !commandsRead || !sitesRead || !hostsRead {
			return nil, false
		}
		names[skill.Name] = true
		skills = append(skills, skill)
	}
	order := func(skill *SidecarSkill) int {
		if i := slices.Index(sidecarSkillCategories, skill.Category); 0 <= i {
			return i
		}
		return len(sidecarSkillCategories)
	}
	slices.SortStableFunc(skills, func(a *SidecarSkill, b *SidecarSkill) int {
		if by := order(a) - order(b); by != 0 {
			return by
		}
		return strings.Compare(a.Category, b.Category)
	})
	return skills, true
}

// What an import runs with (T56, T57). Immutable. Text of the source is
// untrusted.
type SidecarSkillValues struct {
	Name string `json:"name"`
	// the whole address, the branch or tag asked for, "" for none, and the exact
	// commit
	Source  string `json:"source"`
	Ref     string `json:"ref"`
	Commit  string `json:"commit"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	// of the machine
	Size       string      `json:"size"`
	SetupHosts *StringList `json:"setup_hosts"`
	// what it can reach once it runs, and the sites beside that
	Egress       string                `json:"egress"`
	RuntimeHosts *StringList           `json:"runtime_hosts"`
	Env          *SidecarSkillFactList `json:"env"`
	Repository   string                `json:"repository"`
	// how many of its items are on, and off
	OnCount         int `json:"on_count"`
	OffCount        int `json:"off_count"`
	IdleStopMinutes int `json:"idle_stop_minutes"`
	// how long its setup may take
	SetupMinutes       int                      `json:"setup_minutes"`
	BudgetMonthNanoUsd int64                    `json:"budget_month_nano_usd"`
	Licences           *SidecarSkillLicenceList `json:"licences"`
	// it is of the signed release
	IsFeatured bool `json:"is_featured"`
}

// An import as the core names it: whole, to send back and to compare.
type sidecarSkillReference struct {
	wire   sidecarJsonObject
	values *SidecarSkillValues
	// of the files at the commit
	tree []byte
	on   []string
	off  []string
	// the commit before, of an update
	updateOf string
}

// Whether two JSON values say the same, whatever the order of their fields.
func sidecarJsonSame(a []byte, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	decode := func(encoded []byte) (value any, ok bool) {
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		// a whole number can be larger than a float holds
		decoder.UseNumber()
		ok = decoder.Decode(&value) == nil
		return
	}
	valueA, okA := decode(a)
	valueB, okB := decode(b)
	return okA && okB && reflect.DeepEqual(valueA, valueB)
}

func (self *sidecarSkillReference) same(other *sidecarSkillReference) bool {
	return sidecarJsonSame(self.wire.encode(), other.wire.encode())
}

// Whether installed is what was reviewed, now on a machine of its own.
func (self *sidecarSkillReference) isInstalledAs(installed *sidecarSkillReference) bool {
	wire := maps.Clone(installed.wire)
	delete(wire, "enclave")
	delete(wire, "snapshot")
	return sidecarJsonSame(self.wire.encode(), wire.encode())
}

// An import's reference, false for one that is not whole. An installed one has
// its machine, and one under review has none.
func newSidecarSkillReference(object sidecarJsonObject, installed bool) (*sidecarSkillReference, bool) {
	fields := object.object("values")
	reference := &sidecarSkillReference{wire: object}
	values := &SidecarSkillValues{
		Name: object.exactText("name"), Source: fields.exactText("source"), Ref: fields.shownText("ref"), Commit: fields.exactText("commit"),
		Harness: fields.exactText("harness"), Model: fields.exactText("model"), Size: fields.exactText("size"), Egress: fields.exactText("egress"),
		Repository: fields.exactText("repo"), Env: NewSidecarSkillFactList(), Licences: NewSidecarSkillLicenceList(),
	}
	reference.values = values
	task, _ := object.text("task")
	enclave, _ := object.text("enclave")
	snapshot, _ := object.text("snapshot")
	if task != "build" || object.flag("removed") || (enclave != "") != installed || (snapshot != "") != installed {
		return nil, false
	}
	var setupRead, runtimeRead, onRead, offRead, formatsRead bool
	values.SetupHosts, setupRead = fields.plainNames("setup_hosts")
	values.RuntimeHosts, runtimeRead = fields.plainNames("runtime_hosts")
	on, onRead := fields.plainNames("on")
	off, offRead := fields.plainNames("off")
	formats, formatsRead := fields.plainNames("formats")
	env, envRead := fields.wholeObjects("env")
	licences, licencesRead := fields.wholeObjects("licences")
	idleStop, _ := fields.count("idle_stop")
	values.IdleStopMinutes = int(idleStop)
	values.SetupMinutes = sidecarSkillSetupMinMinutes
	if fields.has("setup_minutes") {
		// values signed before there was such a limit don't say it
		setupMinutes, _ := fields.count("setup_minutes")
		values.SetupMinutes = int(setupMinutes)
	}
	values.BudgetMonthNanoUsd, _ = fields.count("budget_month")
	if values.Name == "" || !strings.HasPrefix(values.Source, "https://") || values.Commit == "" || values.Harness == "" || values.Model == "" ||
		values.Size == "" || values.Egress == "" || values.Repository == "" || idleStop == 0 || values.SetupMinutes == 0 || values.BudgetMonthNanoUsd == 0 ||
		!setupRead || !runtimeRead || !onRead || !offRead || !formatsRead || formats.Len() == 0 || !envRead || !licencesRead {
		return nil, false
	}
	for _, one := range env {
		name := one.exactText("name")
		value, _ := one.text("value")
		if name == "" || sidecarShownText(value) != value {
			return nil, false
		}
		values.Env.Add(&SidecarSkillFact{Name: name, Text: value})
	}
	for _, one := range licences {
		values.Licences.Add(&SidecarSkillLicence{Folder: one.shownText("path"), Licence: one.shownText("spdx")})
	}
	reference.on, reference.off = on.getAll(), off.getAll()
	values.OnCount, values.OffCount = len(reference.on), len(reference.off)
	if slices.ContainsFunc(reference.on, func(path string) bool { return slices.Contains(reference.off, path) }) {
		return nil, false
	}
	tree, _ := fields.text("tree_sha256")
	var err error
	reference.tree, err = base64.StdEncoding.DecodeString(tree)
	if err != nil || len(reference.tree) != 32 {
		return nil, false
	}
	reference.updateOf, _ = fields.text("update_of")
	if fields.has("featured") {
		featured := fields.object("featured")
		if name, _ := featured.text("name"); name != values.Name || !featured.has("release") || !featured.has("sha256") {
			return nil, false
		}
		values.IsFeatured = true
	}
	return reference, true
}

// What an import costs. Immutable.
type SidecarSkillOffer struct {
	// who runs the machine, and what it could see in a word of the policy's
	Provider            string `json:"provider"`
	Label               string `json:"label"`
	PricePerHourNanoUsd int64  `json:"price_per_hour_nano_usd"`
	// of the model it runs
	Model                        string `json:"model"`
	InputNanoUsdPerMillion       int64  `json:"input_nano_usd_per_million"`
	OutputNanoUsdPerMillion      int64  `json:"output_nano_usd_per_million"`
	CachedInputNanoUsdPerMillion int64  `json:"cached_input_nano_usd_per_million"`
}

func newSidecarSkillOffer(object sidecarJsonObject, model string) (*SidecarSkillOffer, bool) {
	rate := object.object("model_price")
	offer := &SidecarSkillOffer{Provider: object.exactText("provider"), Label: object.exactText("label"), Model: rate.exactText("model")}
	offer.PricePerHourNanoUsd, _ = object.count("price_per_hour")
	offer.InputNanoUsdPerMillion, _ = rate.count("input_nano_usd_per_million")
	offer.OutputNanoUsdPerMillion, _ = rate.count("output_nano_usd_per_million")
	var cachedRead bool
	offer.CachedInputNanoUsdPerMillion, cachedRead = rate.count("cached_input_nano_usd_per_million")
	return offer, offer.Provider != "" && offer.Label != "" && offer.Model == model && model != "" && offer.PricePerHourNanoUsd != 0 &&
		offer.InputNanoUsdPerMillion != 0 && offer.OutputNanoUsdPerMillion != 0 && cachedRead &&
		offer.CachedInputNanoUsdPerMillion <= offer.InputNanoUsdPerMillion
}

// A skill, command, hook, server or setup step of a source. Immutable, and
// untrusted.
type SidecarSkillItem struct {
	// its path, for SetItem
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
	// it runs with the import, or can't, with why
	Enabled bool   `json:"enabled"`
	Blocked bool   `json:"blocked"`
	Reason  string `json:"reason"`
	// the item on in its place, of the same name: turning this on turns that off
	SwapKey string `json:"swap_key"`
}

type SidecarSkillItemList struct {
	exportedList[*SidecarSkillItem]
}

func NewSidecarSkillItemList() *SidecarSkillItemList {
	return &SidecarSkillItemList{
		exportedList: *newExportedList[*SidecarSkillItem](),
	}
}

// The items of a kind. Immutable.
type SidecarSkillItemGroup struct {
	// the source's word for them: skill, plugin, setup, hooks, server, commands and
	// others
	Kind         string                `json:"kind"`
	Items        *SidecarSkillItemList `json:"items"`
	EnabledCount int                   `json:"enabled_count"`
}

type SidecarSkillItemGroupList struct {
	exportedList[*SidecarSkillItemGroup]
}

func NewSidecarSkillItemGroupList() *SidecarSkillItemGroupList {
	return &SidecarSkillItemGroupList{
		exportedList: *newExportedList[*SidecarSkillItemGroup](),
	}
}

// What an import would be (T56). Immutable.
type SidecarSkillPreview struct {
	Values *SidecarSkillValues `json:"values"`
	Offer  *SidecarSkillOffer  `json:"offer"`
	// what runs by itself first: setup, hooks and servers
	Groups    *SidecarSkillItemGroupList `json:"groups"`
	ItemCount int                        `json:"item_count"`
	// a SidecarSize* value of the items
	Size string `json:"size"`
	// the sites its setup reads, and why
	SetupSites *SidecarSkillFactList `json:"setup_sites"`
	Notices    *StringList           `json:"notices"`
	// what an import can reach, whole
	Reach *SidecarDisclosureText `json:"reach"`

	reference *sidecarSkillReference
	offerWire json.RawMessage
	items     []*SidecarSkillItem
}

// The kinds that run something by themselves, and so come first.
var sidecarSkillFirstKinds = []string{"setup", "hooks", "hook", "server"}

// The items by kind, with what each would take the place of.
func sidecarSkillGroupsOf(items []*SidecarSkillItem) *SidecarSkillItemGroupList {
	groups := []*SidecarSkillItemGroup{}
	enabledByName := map[string]string{}
	for _, item := range items {
		if item.Enabled && item.Kind == "skill" {
			enabledByName[item.Name] = item.Key
		}
	}
	byKind := map[string]*SidecarSkillItemGroup{}
	for _, item := range items {
		group := byKind[item.Kind]
		if group == nil {
			group = &SidecarSkillItemGroup{Kind: item.Kind, Items: NewSidecarSkillItemList()}
			byKind[item.Kind] = group
			groups = append(groups, group)
		}
		swapKey := ""
		if item.Kind == "skill" && !item.Enabled && !item.Blocked {
			swapKey = enabledByName[item.Name]
		}
		if item.SwapKey != swapKey {
			changed := *item
			changed.SwapKey = swapKey
			item = &changed
		}
		group.Items.Add(item)
		if item.Enabled {
			group.EnabledCount += 1
		}
	}
	order := func(group *SidecarSkillItemGroup) int {
		if i := slices.Index(sidecarSkillFirstKinds, group.Kind); 0 <= i {
			return i
		}
		return len(sidecarSkillFirstKinds)
	}
	slices.SortStableFunc(groups, func(a *SidecarSkillItemGroup, b *SidecarSkillItemGroup) int { return order(a) - order(b) })
	list := NewSidecarSkillItemGroupList()
	list.addAll(groups...)
	return list
}

func (self *SidecarSkillPreview) setItems(items []*SidecarSkillItem) {
	self.items = items
	self.ItemCount = len(items)
	self.Size = sidecarSizeOf(len(items))
	self.Groups = sidecarSkillGroupsOf(items)
}

func (self *SidecarSkillPreview) item(key string) *SidecarSkillItem {
	i := slices.IndexFunc(self.items, func(item *SidecarSkillItem) bool { return item.Key == key })
	if i < 0 {
		return nil
	}
	return self.items[i]
}

// The preview with an item turned on or off, and with it off what it takes the
// place of. The same one when nothing changes.
func (self *SidecarSkillPreview) withItem(key string, enabled bool) *SidecarSkillPreview {
	chosen := self.item(key)
	if chosen == nil || chosen.Enabled == enabled || enabled && chosen.Blocked {
		return self
	}
	items := slices.Clone(self.items)
	for i, item := range items {
		isSwapped := enabled && chosen.Kind == "skill" && item.Kind == "skill" && item.Name == chosen.Name && item.Enabled
		if item == chosen || isSwapped {
			changed := *item
			changed.Enabled = item == chosen && enabled
			items[i] = &changed
		}
	}
	next := *self
	next.setItems(items)
	return &next
}

// The review the core made of a source (sidecar.ProgramPackReview).
func newSidecarSkillPreview(object sidecarJsonObject) (*SidecarSkillPreview, bool) {
	reference, ok := newSidecarSkillReference(object.object("reference"), false)
	if !ok {
		return nil, false
	}
	preview := &SidecarSkillPreview{Values: reference.values, reference: reference, offerWire: object["offer"], Notices: NewStringList()}
	preview.Notices.addAll(object.shownLines("notices")...)
	var offerRead, sitesRead bool
	preview.Offer, offerRead = newSidecarSkillOffer(object.object("offer"), reference.values.Model)
	preview.SetupSites, sitesRead = object.facts("setup_host_reasons")
	rows, itemsRead := object.wholeObjects("items")
	if !offerRead || !sitesRead || !itemsRead || !object.linesFit("notices") {
		return nil, false
	}
	items := []*SidecarSkillItem{}
	keys := map[string]bool{}
	for _, row := range rows {
		item := &SidecarSkillItem{
			Key: row.exactText("path"), Kind: row.exactText("kind"), Name: row.shownText("name"), Folder: row.shownText("folder"),
			Enabled: row.flag("enabled"), Blocked: row.flag("blocked"), Reason: row.shownText("reason"),
		}
		if item.Key == "" || keys[item.Key] || item.Kind == "" || item.Enabled && item.Blocked {
			return nil, false
		}
		keys[item.Key] = true
		items = append(items, item)
	}
	preview.setItems(items)
	return preview, true
}

// The act on a preview, exactly as it was reviewed.
func (self *SidecarSkillPreview) confirmation() []byte {
	return sidecarJsonObject{"reference": self.reference.wire.encode(), "offer": self.offerWire}.encode()
}

// Why a skill of the release was taken back. Immutable.
type SidecarSkillWarning struct {
	// "security", "ownership" or "dead-repository"
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Advice string `json:"advice"`
	Date   string `json:"date"`
	Commit string `json:"commit"`

	digest string
}

// The warning of an import, nil for none; false for one that is not of it.
func newSidecarSkillWarning(encoded []byte, reference *sidecarSkillReference) (*SidecarSkillWarning, bool) {
	if text := strings.TrimSpace(string(encoded)); text == "null" || text == "" {
		return nil, true
	}
	object := newSidecarJsonObject(encoded)
	withdrawal := object.object("withdrawal")
	warning := &SidecarSkillWarning{
		Code: withdrawal.exactText("code"), Reason: withdrawal.exactText("reason"), Advice: withdrawal.shownText("advice"), Date: withdrawal.shownText("date"),
		Commit: object.exactText("commit"), digest: object.exactText("digest"),
	}
	name, _ := withdrawal.text("name")
	commits, commitsRead := withdrawal.plainNames("commits")
	if name != reference.values.Name || warning.Commit != reference.values.Commit || !commitsRead || !commits.Contains(warning.Commit) || warning.Reason == "" ||
		!sidecarDigestFits(warning.digest) || !slices.Contains([]string{"security", "ownership", "dead-repository"}, warning.Code) {
		return nil, false
	}
	return warning, true
}

// A pull request an import proposes, whole. Immutable, and untrusted.
type SidecarSkillPull struct {
	Repository string `json:"repository"`
	// the branch it goes to, and the one it comes from
	Target string `json:"target"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Head   string `json:"head"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	// each with its message where the core gave them all
	Commits *SidecarSkillFactList `json:"commits"`
	Files   *StringList           `json:"files"`
}

func newSidecarSkillPull(object sidecarJsonObject) (*SidecarSkillPull, bool) {
	pull := &SidecarSkillPull{
		Repository: object.exactText("repository"), Target: object.exactText("target"), Branch: object.exactText("branch"),
		Base: object.exactText("base"), Head: object.exactText("new_head"), Title: object.exactText("title"), Commits: NewSidecarSkillFactList(),
	}
	body, isText := object.text("body")
	pull.Body = body
	commits, commitsRead := object.plainNames("commits")
	var filesRead bool
	pull.Files, filesRead = object.plainNames("files")
	messages := object.shownLines("commit_messages")
	var wire []string
	messagesFit := !object.has("commit_messages") || json.Unmarshal(object["commit_messages"], &wire) == nil && slices.Equal(wire, messages)
	if pull.Repository == "" || pull.Target == "" || pull.Branch == "" || pull.Base == "" || pull.Head == "" || pull.Title == "" ||
		// what is published is what was read, never a cleaned copy of it
		!isText || sidecarShownText(body) != body || !messagesFit || !commitsRead || commits.Len() == 0 || !filesRead || pull.Files.Len() == 0 {
		return nil, false
	}
	for i, commit := range commits.getAll() {
		fact := &SidecarSkillFact{Name: commit}
		if len(messages) == commits.Len() {
			fact.Text = messages[i]
		}
		pull.Commits.Add(fact)
	}
	return pull, true
}

// What can be done with an import now, each by its own review of the core's.
type sidecarSkillAction struct {
	// a SidecarSkillAct* value of stop, retry, raise or pull
	act    string
	digest string
	branch string
	pull   *SidecarSkillPull
	wire   sidecarJsonObject
}

// A branch the import made. Immutable.
type SidecarSkillBranch struct {
	// for Ask, to open its pull request
	Key    string            `json:"key"`
	Branch string            `json:"branch"`
	Pull   *SidecarSkillPull `json:"pull"`
}

type SidecarSkillBranchList struct {
	exportedList[*SidecarSkillBranch]
}

func NewSidecarSkillBranchList() *SidecarSkillBranchList {
	return &SidecarSkillBranchList{
		exportedList: *newExportedList[*SidecarSkillBranch](),
	}
}

// What an import sent to a site. Immutable.
type SidecarSkillUsage struct {
	Host      string `json:"host"`
	ByteCount int64  `json:"byte_count"`
	// it was held back
	Denied bool `json:"denied"`
}

type SidecarSkillUsageList struct {
	exportedList[*SidecarSkillUsage]
}

func NewSidecarSkillUsageList() *SidecarSkillUsageList {
	return &SidecarSkillUsageList{
		exportedList: *newExportedList[*SidecarSkillUsage](),
	}
}

// An import (T57). Immutable.
type SidecarSkillImport struct {
	Key    string              `json:"key"`
	Name   string              `json:"name"`
	Phase  string              `json:"phase"`
	Values *SidecarSkillValues `json:"values"`
	// what it spent this month, of the machine and the model
	SpentNanoUsd int64 `json:"spent_nano_usd"`
	// this month's limit and the month, "2026-12" in UTC; 0 and "" when the core
	// does not say
	LimitNanoUsd int64  `json:"limit_nano_usd"`
	Period       string `json:"period"`
	// 0 when it is not known
	PricePerHourNanoUsd int64                   `json:"price_per_hour_nano_usd"`
	Commands            *SidecarSkillFactList   `json:"commands"`
	Branches            *SidecarSkillBranchList `json:"branches"`
	Usage               *SidecarSkillUsageList  `json:"usage"`
	// what its setup was doing, and its log; "" for none
	SetupStep string `json:"setup_step"`
	Log       string `json:"log"`
	// nil for none
	Warning *SidecarSkillWarning `json:"warning"`
	// the release has another version of it. Of one from a link nothing says
	HasUpdate bool `json:"has_update"`

	CanTalk  bool `json:"can_talk"`
	CanStop  bool `json:"can_stop"`
	CanRetry bool `json:"can_retry"`
	// its limit is reached, and can be raised
	CanRaise bool `json:"can_raise"`

	reference   *sidecarSkillReference
	talkSession string
	talkReview  string
	actions     []*sidecarSkillAction
	// of a raise's answer
	raiseOutcome string
}

type SidecarSkillImportList struct {
	exportedList[*SidecarSkillImport]
}

func NewSidecarSkillImportList() *SidecarSkillImportList {
	return &SidecarSkillImportList{
		exportedList: *newExportedList[*SidecarSkillImport](),
	}
}

// Whether it moves to another phase by itself.
func (self *SidecarSkillImport) moves() bool {
	return slices.Contains([]string{
		SidecarSkillPhaseApproval, SidecarSkillPhaseFetch, SidecarSkillPhaseSetup, SidecarSkillPhaseInstall, SidecarSkillPhaseSnapshot,
		SidecarSkillPhaseWaking, SidecarSkillPhaseStopping,
	}, self.Phase)
}

func (self *SidecarSkillImport) action(act string, key string) *sidecarSkillAction {
	for _, action := range self.actions {
		if action.act == act && (key == "" || action.digest == key) {
			return action
		}
	}
	return nil
}

// An installed import (sidecar.ProgramImportProgress), false for one that is not
// whole. raise is for the answer of a raise, which alone says how it went.
func newSidecarSkillImport(object sidecarJsonObject, raise bool) (*SidecarSkillImport, bool) {
	reference, ok := newSidecarSkillReference(object.object("reference"), true)
	phase, _ := object.text("phase")
	spent, spentRead := object.count("month_spent_nano_usd")
	if !ok || phase == "" || !spentRead {
		return nil, false
	}
	item := &SidecarSkillImport{
		Key: reference.values.Name, Name: reference.values.Name, Phase: sidecarSkillPhaseOf(phase), Values: reference.values, SpentNanoUsd: spent,
		Commands: NewSidecarSkillFactList(), Branches: NewSidecarSkillBranchList(), Usage: NewSidecarSkillUsageList(), reference: reference,
	}
	for _, usage := range object.objects("usage") {
		byteCount, _ := usage.count("bytes")
		item.Usage.Add(&SidecarSkillUsage{Host: usage.shownText("host"), ByteCount: byteCount, Denied: usage.flag("denied")})
	}
	if !object.has("live") {
		return item, !raise
	}
	live := object.object("live")
	if live == nil || live.has("raise_outcome") != raise || !item.setLive(live) {
		return nil, false
	}
	return item, true
}

// The private state of a verified import: only this grants an act.
func (self *SidecarSkillImport) setLive(live sidecarJsonObject) bool {
	self.raiseOutcome, _ = live.text("raise_outcome")
	self.SetupStep = live.shownText("setup_step")
	self.Log = live.shownText("log")
	var priceRead, commandsRead bool
	self.PricePerHourNanoUsd, priceRead = live.countOrNone("price_per_hour")
	self.Commands, commandsRead = live.facts("commands")
	if !priceRead || !commandsRead || !slices.Contains([]string{
		SidecarSkillPhaseReady, SidecarSkillPhaseRunning, SidecarSkillPhaseWaking, SidecarSkillPhaseStopping, SidecarSkillPhaseStopped, SidecarSkillPhaseFailed,
	}, self.Phase) {
		return false
	}
	if live.has("budget") {
		budget := live.object("budget")
		spent, spentRead := budget.count("spent_nano_usd")
		self.LimitNanoUsd, _ = budget.count("limit_nano_usd")
		self.Period = budget.exactText("period")
		if _, err := time.Parse("2006-01", self.Period); err != nil || !budget.only("limit_nano_usd", "spent_nano_usd", "period") || !spentRead ||
			spent != self.SpentNanoUsd || self.LimitNanoUsd == 0 {
			return false
		}
	}
	self.CanTalk = live.flag("talk")
	self.talkSession, _ = live.id("talk_session")
	self.talkReview = live.exactText("talk_review")
	if self.CanTalk != (self.talkSession != "") || self.CanTalk != sidecarDigestFits(self.talkReview) || !self.CanTalk && live.has("talk_session") {
		return false
	}
	actions, actionsRead := live.wholeObjects("actions")
	if !actionsRead {
		return false
	}
	for _, one := range actions {
		action := &sidecarSkillAction{wire: one, digest: one.exactText("review"), branch: one.exactText("branch")}
		action.act, _ = one.text("action")
		if !sidecarDigestFits(action.digest) || one.has("branch") && action.branch == "" ||
			slices.ContainsFunc(self.actions, func(held *sidecarSkillAction) bool { return held.digest == action.digest }) {
			return false
		}
		switch action.act {
		case SidecarSkillActPull:
			var pullRead bool
			action.pull, pullRead = newSidecarSkillPull(one.object("pull"))
			if !pullRead || action.branch != "" && action.branch != action.pull.Branch {
				return false
			}
			self.Branches.Add(&SidecarSkillBranch{Key: action.digest, Branch: action.pull.Branch, Pull: action.pull})
		case SidecarSkillActStop:
			self.CanStop = true
		case SidecarSkillActRetry:
			if self.Phase != SidecarSkillPhaseFailed {
				return false
			}
			self.CanRetry = true
		case SidecarSkillActRaise:
			if self.CanRaise || !one.only("action", "review") || self.LimitNanoUsd == 0 || self.SpentNanoUsd < self.LimitNanoUsd {
				return false
			}
			self.CanRaise = true
		default:
			return false
		}
		if action.act != SidecarSkillActPull && one.has("pull") {
			return false
		}
		self.actions = append(self.actions, action)
	}
	return true
}

// The member's imports, each once; none for null.
func newSidecarSkillImports(encoded []byte) ([]*SidecarSkillImport, bool) {
	var rows []json.RawMessage
	if json.Unmarshal(encoded, &rows) != nil {
		return nil, false
	}
	imports := []*SidecarSkillImport{}
	names := map[string]bool{}
	for _, row := range rows {
		item, ok := newSidecarSkillImport(newSidecarJsonObject(row), false)
		if !ok || names[item.Name] {
			return nil, false
		}
		names[item.Name] = true
		imports = append(imports, item)
	}
	return imports, true
}
