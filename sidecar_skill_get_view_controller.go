//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_get_view_controller.go -- a skill or a pack before it is imported
// (DESIGN-UI T55, T56), and a copy of one with other values (T57's Change).
//
//   - Reading a source runs nothing in it. What it would import is reviewed whole,
//     and exactly that is sent: the reference and the price on the screen.
//   - The person's changes are a draft. One review checks them all together; it is
//     of the same files as the one they were made on, or it is refused.
//   - A skill of the release is taken as it is. Changing its values makes a copy, of
//     another name, which is no longer the release's: whatever runs by itself in it
//     is off until the person turns it on.
//   - What an import can reach is accepted by itself, once, before the first one.

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Where a skill to import comes from, and the act. Each method runs off the
// view's goroutine.
type sidecarSkillGetSource interface {
	sidecarViewMember
	sidecarInstallSource
	featured(ctx context.Context) ([]byte, error)
	installed(ctx context.Context, name string) ([]byte, error)
	// the core's review of a source, and of a file at a path
	detect(ctx context.Context, request []byte) ([]byte, error)
	file(ctx context.Context, path string) ([]byte, error)
	get(ctx context.Context, request []byte) ([]byte, error)
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
	acknowledge(ctx context.Context, disclosureId string, version int64) error
	// the page closed, and needs its file no more
	close()
}

type SidecarSkillGetListener interface {
	SkillGetChanged()
}

// Something else the person accepts by itself (SidecarReviewAsk.Kind).
const (
	// what an import can reach, and what the provider of its machine could see
	SidecarReviewAskImport   = "import"
	SidecarReviewAskProvider = "provider"
	// a licence that changed with an update
	SidecarReviewAskLicence = "licence"
)

// The values of an import a person can set (SidecarSkillField.Key). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarSkillFieldName    = "name"
	SidecarSkillFieldHarness = "harness"
	SidecarSkillFieldModel   = "model"
	SidecarSkillFieldSize    = "size"
	// a site on each line
	SidecarSkillFieldSetupHosts   = "setup_hosts"
	SidecarSkillFieldEgress       = "egress"
	SidecarSkillFieldRuntimeHosts = "runtime_hosts"
	// NAME=value on each line
	SidecarSkillFieldEnv        = "env"
	SidecarSkillFieldRepository = "repo"
	// minutes without work, and of setup, and USD a month
	SidecarSkillFieldIdleStop     = "idle_stop"
	SidecarSkillFieldSetupMinutes = "setup_minutes"
	SidecarSkillFieldBudget       = "budget_month"
)

// The least and the most minutes a setup is given; the least is also what one has that says none
// (sidecar.ProgramImportSettings).
const (
	sidecarSkillSetupMinMinutes = 20
	sidecarSkillSetupMaxMinutes = 60
)

const (
	// the most of a link, or of a field, that is read
	sidecarSkillTextMaxByteCount = 4096
	sidecarSkillNameMaxByteCount = 32
)

// A value as it is typed. Immutable.
type SidecarSkillField struct {
	// a SidecarSkillField* value
	Key  string `json:"key"`
	Text string `json:"text"`
	// what is typed can be used
	Fits bool `json:"fits"`
}

type SidecarSkillFieldList struct {
	exportedList[*SidecarSkillField]
}

func NewSidecarSkillFieldList() *SidecarSkillFieldList {
	return &SidecarSkillFieldList{
		exportedList: *newExportedList[*SidecarSkillField](),
	}
}

var errSidecarSkillMoved = errors.New("the files are not those the choices were made on")

// How far an import has got after the act. Immutable.
type SidecarSkillReceipt struct {
	Name string `json:"name"`
	// a SidecarSkillPhase* value: "approval" waits for an approval elsewhere
	Phase string `json:"phase"`
}

// What the page draws. Immutable.
type SidecarSkillGetSnapshot struct {
	Version int64 `json:"version"`
	// of the skill of the release, or of the import that is copied
	Read *SidecarReadState `json:"read"`
	// nil for one that is not of the release
	Skill *SidecarSkill `json:"skill"`
	// the link as it was typed, and whether it can be: not for a skill, a copy or a
	// file
	Link     string `json:"link"`
	CanLink  bool   `json:"can_link"`
	LinkFits bool   `json:"link_fits"`
	// SidecarInstallNotYet, or "". Then a skill of the release can be read, and the
	// sentence stands where the link, the price and the review would
	InstallState string `json:"install_state"`
	// the name of what is copied, "" for no copy
	CopyOf string `json:"copy_of"`

	// what was found, with the changes made since; nil before
	Preview *SidecarSkillPreview `json:"preview"`
	// empty where the values are fixed
	Fields *SidecarSkillFieldList `json:"fields"`
	// something was changed, so Review checks it first
	Changed bool           `json:"changed"`
	Review  *SidecarReview `json:"review"`
	// nil before the act
	Receipt *SidecarSkillReceipt `json:"receipt"`
}

// The snapshot's state. Immutable.
type sidecarSkillGetState struct {
	read         sidecarRead
	installState string
	skill        *SidecarSkill
	link         string
	copyOf       string
	preview      *SidecarSkillPreview
	fields       []*SidecarSkillField
	changed      bool
	review       sidecarReviewState[SidecarSkillPreview]
	receipt      *SidecarSkillReceipt
}

// What a page is opened for.
type sidecarSkillGetTarget struct {
	// a skill of the release, or an import to copy
	name       string
	isCopy     bool
	isFeatured bool
	link       string
	// a file, and the digest it was read by
	path   string
	sha256 string
}

type SidecarSkillGetViewController struct {
	*sidecarView[sidecarSkillGetState]
	source sidecarSkillGetSource
	target sidecarSkillGetTarget

	// what is copied, nil for no copy
	original *sidecarSkillReference
	// the review the changes are made on, nil before one, and what was turned on or
	// off since the source was first read
	before  *SidecarSkillPreview
	choices map[string]bool
	// a value was typed, so all of them go with the request
	edited bool

	reader   *sidecarReader[sidecarSkillGetState, *sidecarSkillGetTargetRead]
	reviewer *sidecarReviewer[sidecarSkillGetState, SidecarSkillPreview]
}

// What a page starts from.
type sidecarSkillGetTargetRead struct {
	skill    *SidecarSkill
	original *sidecarSkillReference
}

// Opens a skill of the release, by its key, for the member signed in to api.
func (self *Sidecar) OpenSkillGetViewController(api *Api, name string) *SidecarSkillGetViewController {
	return self.openSkillGet(api, sidecarSkillGetTarget{name: name, isFeatured: true})
}

// Opens the import of a link, "" to type one.
func (self *Sidecar) OpenSkillLinkViewController(api *Api, link string) *SidecarSkillGetViewController {
	return self.openSkillGet(api, sidecarSkillGetTarget{link: link})
}

// Opens a copy, with other values, of an import or, with isFeatured, of a skill of
// the release.
func (self *Sidecar) OpenSkillCopyViewController(api *Api, name string, isFeatured bool) *SidecarSkillGetViewController {
	return self.openSkillGet(api, sidecarSkillGetTarget{name: name, isCopy: true, isFeatured: isFeatured})
}

// Opens a file that SidecarProgramImportViewController found to be a skill or a
// pack: at the same path, with the digest it gave (PackSha256). A page gives the file
// to its Worker again and opens that name, since a file there is one view's alone.
func (self *Sidecar) OpenSkillFileViewController(api *Api, path string, sha256 string) *SidecarSkillGetViewController {
	return self.openSkillGet(api, sidecarSkillGetTarget{path: path, sha256: sha256})
}

func (self *Sidecar) openSkillGet(api *Api, target sidecarSkillGetTarget) *SidecarSkillGetViewController {
	return newSidecarSkillGetViewController(self.ctx, newSidecarSkillGetSource(self, api), target, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarSkillGetViewController(
	ownerCtx context.Context,
	source sidecarSkillGetSource,
	target sidecarSkillGetTarget,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarSkillGetViewController {
	self := &SidecarSkillGetViewController{source: source, target: target, choices: map[string]bool{}}
	state := sidecarSkillGetState{link: target.link}
	if target.isCopy {
		state.copyOf = target.name
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, state, sidecarViewHooks[sidecarSkillGetState]{
		member: source,
		left: func(state *sidecarSkillGetState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop:  func() { self.reviewer.stop() },
	})
	self.reader = &sidecarReader[sidecarSkillGetState, *sidecarSkillGetTargetRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillGetState) *sidecarRead { return &state.read },
		read:   self.readTarget,
		set:    self.setTarget,
		done: func(err error) {
			if err == nil {
				self.reviewGiven()
			}
		},
	}
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarSkillGetState, SidecarSkillPreview]{
		settings:    settings,
		stateOf:     func(state *sidecarSkillGetState) *sidecarReviewState[SidecarSkillPreview] { return &state.review },
		review:      self.readPreview,
		act:         self.get,
		reviewed:    self.reviewed,
		disclosures: source.disclosures,
	})
	context.AfterFunc(self.ctx, source.close)
	return self
}

func (self *SidecarSkillGetViewController) AddListener(listener SidecarSkillGetListener) Sub {
	return self.listen(listener.SkillGetChanged)
}

func (self *SidecarSkillGetViewController) GetSnapshot() *SidecarSkillGetSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSkillGetSnapshot{
		Version: version, Read: state.read.snapshot(), Skill: state.skill, Link: state.link, CanLink: self.target.name == "" && self.target.path == "",
		LinkFits: sidecarSkillLinkFits(state.link), InstallState: state.installState, CopyOf: state.copyOf, Preview: state.preview, Fields: NewSidecarSkillFieldList(), Changed: state.changed,
		Receipt: state.receipt,
	}
	snapshot.Fields.addAll(state.fields...)
	snapshot.Review = state.review.snapshot(self.isWhole(state), !state.changed)
	return snapshot
}

func sidecarSkillLinkFits(link string) bool {
	link = strings.TrimSpace(link)
	return sidecarPlainText(link) != "" && len(link) <= sidecarSkillTextMaxByteCount
}

// Whether the source can be reviewed with what is typed.
func (self *SidecarSkillGetViewController) isWhole(state *sidecarSkillGetState) bool {
	return state.read.answered && state.installState == "" && (self.target.name != "" || self.target.path != "" || sidecarSkillLinkFits(state.link)) &&
		!slices.ContainsFunc(state.fields, func(field *SidecarSkillField) bool { return !field.Fits })
}

func (self *SidecarSkillGetViewController) start() {
	self.reviewer.start()
	if self.current().read.answered {
		self.reviewGiven()
		return
	}
	self.reader.ask(false)
}

// Reads a link or a file that was given at once.
func (self *SidecarSkillGetViewController) reviewGiven() {
	if state := self.current(); state.preview == nil && !state.review.reviewing && state.review.problem == "" && self.target.name == "" && self.isWhole(state) {
		self.reviewer.ask()
	}
}

// Reads again what could not be read: the skill, or the text of a disclosure.
func (self *SidecarSkillGetViewController) Refresh() {
	self.do(func() {
		switch state := self.current(); {
		case !state.read.answered:
			self.reader.ask(true)
		case state.review.textsUnread:
			self.reviewer.readTexts()
		}
	})
}

func (self *SidecarSkillGetViewController) readTarget(ctx context.Context) (*sidecarSkillGetTargetRead, error) {
	installState := readSidecarInstallState(ctx, self.sidecarView, self.source, func(state *sidecarSkillGetState, installState string) {
		state.installState = installState
	})
	if self.target.name == "" {
		// a link or a file: nothing to read before the source itself
		return &sidecarSkillGetTargetRead{}, nil
	}
	if !self.target.isFeatured {
		original, err := self.readInstalled(ctx, self.target.name)
		return &sidecarSkillGetTargetRead{original: original}, err
	}
	skills, err := readSidecarSkills(ctx, self.source, installState)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(skills, func(skill *SidecarSkill) bool { return skill.Key == self.target.name })
	if i < 0 {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	read := &sidecarSkillGetTargetRead{skill: skills[i]}
	if self.target.isCopy && installState == "" {
		// the values of the release's, as its own review has them
		preview, err := self.detect(ctx, sidecarSkillRequestOf(self.target.name))
		if err != nil {
			return nil, err
		}
		if !preview.isOf(read.skill) {
			return nil, errSidecarReview
		}
		read.original = preview.reference
	}
	return read, nil
}

func (self *SidecarSkillGetViewController) readInstalled(ctx context.Context, name string) (*sidecarSkillReference, error) {
	encoded, err := self.source.installed(ctx, name)
	if err != nil {
		return nil, err
	}
	imports, ok := newSidecarSkillImports(encoded)
	if !ok || len(imports) != 1 || imports[0].Name != name {
		return nil, &sidecarReadError{}
	}
	return imports[0].reference, nil
}

func (self *SidecarSkillGetViewController) setTarget(state *sidecarSkillGetState, read *sidecarSkillGetTargetRead) bool {
	state.skill = read.skill
	self.original = read.original
	if read.original != nil {
		state.fields = self.fieldsOfCopy(read.original.values)
	}
	return false
}

// The values a copy starts from. Its name is the person's to give, and nothing
// that was allowed to the first is allowed to it.
func (self *SidecarSkillGetViewController) fieldsOfCopy(values *SidecarSkillValues) []*SidecarSkillField {
	return self.fieldsOf([][2]string{
		{SidecarSkillFieldName, ""},
		{SidecarSkillFieldHarness, values.Harness},
		{SidecarSkillFieldModel, values.Model},
		{SidecarSkillFieldSize, values.Size},
		{SidecarSkillFieldSetupHosts, ""},
		{SidecarSkillFieldEgress, "default"},
		{SidecarSkillFieldRuntimeHosts, ""},
		{SidecarSkillFieldEnv, ""},
		{SidecarSkillFieldRepository, "ask"},
		{SidecarSkillFieldIdleStop, strconv.Itoa(values.IdleStopMinutes)},
		{SidecarSkillFieldSetupMinutes, strconv.Itoa(values.SetupMinutes)},
		{SidecarSkillFieldBudget, sidecarUsdText(values.BudgetMonthNanoUsd)},
	})
}

func (self *SidecarSkillGetViewController) fieldsOfPreview(values *SidecarSkillValues) []*SidecarSkillField {
	env := []string{}
	for _, one := range values.Env.getAll() {
		env = append(env, one.Name+"="+one.Text)
	}
	return self.fieldsOf([][2]string{
		{SidecarSkillFieldName, values.Name},
		{SidecarSkillFieldHarness, values.Harness},
		{SidecarSkillFieldModel, values.Model},
		{SidecarSkillFieldSize, values.Size},
		{SidecarSkillFieldSetupHosts, strings.Join(values.SetupHosts.getAll(), "\n")},
		{SidecarSkillFieldEgress, values.Egress},
		{SidecarSkillFieldRuntimeHosts, strings.Join(values.RuntimeHosts.getAll(), "\n")},
		{SidecarSkillFieldEnv, strings.Join(env, "\n")},
		{SidecarSkillFieldRepository, values.Repository},
		{SidecarSkillFieldIdleStop, strconv.Itoa(values.IdleStopMinutes)},
		{SidecarSkillFieldSetupMinutes, strconv.Itoa(values.SetupMinutes)},
		{SidecarSkillFieldBudget, sidecarUsdText(values.BudgetMonthNanoUsd)},
	})
}

func (self *SidecarSkillGetViewController) fieldsOf(texts [][2]string) []*SidecarSkillField {
	fields := []*SidecarSkillField{}
	for _, text := range texts {
		_, fits := self.optionOf(text[0], text[1])
		fields = append(fields, &SidecarSkillField{Key: text[0], Text: text[1], Fits: fits})
	}
	return fields
}

// The lines of a text that have something on them.
func sidecarFilledLines(text string) []string {
	lines := []string{}
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func sidecarSkillNameFits(name string) bool {
	return name != "" && len(name) <= sidecarSkillNameMaxByteCount && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" &&
		!strings.HasPrefix(name, "-") && !strings.HasSuffix(name, "-")
}

// A typed value as the core takes it, false for one it would not.
func (self *SidecarSkillGetViewController) optionOf(key string, text string) (any, bool) {
	if sidecarSkillTextMaxByteCount < len(text) {
		return nil, false
	}
	switch key {
	case SidecarSkillFieldName:
		// a copy is another import
		return text, sidecarSkillNameFits(text) && (self.original == nil || text != self.original.values.Name)
	case SidecarSkillFieldHarness:
		return text, text == "codex" || text == "claude"
	case SidecarSkillFieldSetupHosts, SidecarSkillFieldRuntimeHosts:
		hosts := sidecarFilledLines(text)
		return hosts, !slices.ContainsFunc(hosts, func(host string) bool { return sidecarPlainText(host) == "" })
	case SidecarSkillFieldEnv:
		env := map[string]string{}
		for _, line := range sidecarFilledLines(text) {
			name, value, ok := strings.Cut(line, "=")
			if _, twice := env[name]; !ok || twice || sidecarPlainText(name) == "" || sidecarShownText(value) != value {
				return nil, false
			}
			env[name] = value
		}
		return env, true
	case SidecarSkillFieldIdleStop:
		minutes, err := strconv.ParseUint(strings.TrimSpace(text), 10, 31)
		return minutes, err == nil && 0 < minutes
	case SidecarSkillFieldSetupMinutes:
		minutes, err := strconv.ParseUint(strings.TrimSpace(text), 10, 31)
		return minutes, err == nil && sidecarSkillSetupMinMinutes <= minutes && minutes <= sidecarSkillSetupMaxMinutes
	case SidecarSkillFieldBudget:
		return parseSidecarUsd(text)
	}
	return text, sidecarPlainText(text) != ""
}

// The link as it is typed. What was found of another is given up.
func (self *SidecarSkillGetViewController) SetLink(link string) {
	self.do(func() {
		if self.target.name != "" || self.target.path != "" || self.current().link == link || !self.reviewer.open() {
			return
		}
		self.startAgain("")
		self.change(func(state *sidecarSkillGetState) {
			state.link = link
		})
	})
}

// Forgets what was found, and what was chosen in it.
func (self *SidecarSkillGetViewController) startAgain(problem string) {
	self.before = nil
	self.choices = map[string]bool{}
	self.edited = false
	self.reviewer.giveUp(problem)
	self.change(func(state *sidecarSkillGetState) {
		state.preview = nil
		state.fields = nil
		state.changed = false
	})
}

// Whether the values can be changed: those of the release and of a file are fixed.
func (self *SidecarSkillGetViewController) canChange() bool {
	return self.reviewer.open() && !self.current().review.reviewing && self.target.path == "" && (self.target.name == "" || self.target.isCopy)
}

// Sets a value, a SidecarSkillField* key, as it is typed.
func (self *SidecarSkillGetViewController) SetField(key string, text string) {
	self.do(func() {
		fields := slices.Clone(self.current().fields)
		i := slices.IndexFunc(fields, func(field *SidecarSkillField) bool { return field.Key == key })
		if !self.canChange() || i < 0 || fields[i].Text == text {
			return
		}
		_, fits := self.optionOf(key, text)
		fields[i] = &SidecarSkillField{Key: key, Text: text, Fits: fits}
		self.edited = true
		self.leaveReview(func(state *sidecarSkillGetState) {
			state.fields = fields
		})
	})
}

// Turns an item on or off. One that takes the place of another of its name turns
// that off.
func (self *SidecarSkillGetViewController) SetItem(key string, enabled bool) {
	self.do(func() {
		preview := self.current().preview
		if preview == nil || !self.canChange() {
			return
		}
		next := preview.withItem(key, enabled)
		if next == preview {
			return
		}
		for i, item := range next.items {
			if item.Enabled != preview.items[i].Enabled {
				self.choices[item.Key] = item.Enabled
			}
		}
		self.leaveReview(func(state *sidecarSkillGetState) {
			state.preview = next
		})
	})
}

// The review is of what stood before: the change waits for another.
func (self *SidecarSkillGetViewController) leaveReview(change func(state *sidecarSkillGetState)) {
	self.reviewer.giveUp("")
	self.change(func(state *sidecarSkillGetState) {
		change(state)
		state.changed = state.preview != nil
	})
}

// Reads the source, or checks the changes made. It imports nothing.
func (self *SidecarSkillGetViewController) Review() {
	self.do(func() {
		if state := self.current(); self.isWhole(state) && state.review.shown == nil && !state.review.reviewing && self.reviewer.open() {
			self.reviewer.ask()
		}
	})
}

func sidecarSkillRequestOf(input string) sidecarJsonObject {
	request := sidecarJsonObject{}
	request.setText("input", input)
	return request
}

// The request of what is typed and chosen (sidecar.ProgramPackRequest).
func (self *SidecarSkillGetViewController) request() sidecarJsonObject {
	if self.target.name != "" && !self.target.isCopy {
		return sidecarSkillRequestOf(self.target.name)
	}
	request := sidecarSkillRequestOf(strings.TrimSpace(self.current().link))
	options := map[string]any{}
	if self.original != nil {
		request.setText("input", self.original.values.Name)
		request["copy"] = self.original.wire.encode()
	}
	if self.original != nil || self.edited {
		for _, field := range self.current().fields {
			options[field.Key], _ = self.optionOf(field.Key, field.Text)
		}
	}
	items := map[string]bool{}
	if self.before != nil && self.edited {
		// a value never turns on what was off
		for _, item := range self.before.items {
			if !item.Enabled {
				items[item.Key] = false
			}
		}
	}
	maps.Copy(items, self.choices)
	if 0 < len(items) {
		options["items"] = items
	}
	if 0 < len(options) {
		request.setValue("options", options)
	}
	return request
}

func (self *SidecarSkillGetViewController) detect(ctx context.Context, request sidecarJsonObject) (*SidecarSkillPreview, error) {
	encoded, err := self.source.detect(ctx, request.encode())
	if err != nil {
		return nil, err
	}
	preview, ok := newSidecarSkillPreview(newSidecarJsonObject(encoded))
	if !ok || preview.reference.updateOf != "" {
		return nil, errSidecarReview
	}
	return preview, nil
}

// Whether a review is of exactly a skill of the release. A skill whose price could not
// be read has none to hold the review's to, which shows its own.
func (self *SidecarSkillPreview) isOf(skill *SidecarSkill) bool {
	values := self.Values
	return values.IsFeatured && values.Name == skill.Name && values.Harness == skill.Harness && values.Commit == skill.Commit &&
		values.Source == "https://github.com/"+skill.Repository && hex.EncodeToString(self.reference.tree) == skill.treeSha256 &&
		(skill.priceUnread || self.Offer.PricePerHourNanoUsd == skill.PricePerHourNanoUsd)
}

// The review of a file that is a skill or a pack: it has no handle, no trust, and
// nothing of a program's.
func newSidecarSkillFilePreview(encoded []byte, sha256 string) (*SidecarSkillPreview, bool) {
	object := newSidecarJsonObject(encoded)
	kind, _ := object.text("file_kind")
	token, tokenRead := object.text("review_id")
	name, _ := object.text("name")
	digest, _ := object.text("sha256")
	preview, ok := newSidecarSkillPreview(object)
	return preview, ok && kind == "import" && tokenRead && token == "" && object.has("trusted") && !object.flag("trusted") &&
		sidecarDigestFits(digest) && digest == sha256 && name == preview.Values.Name && !preview.Values.IsFeatured && preview.reference.updateOf == "" &&
		object.within("file_kind", "review_id", "trusted", "name", "sha256", "reference", "offer", "items", "notices", "setup_host_reasons")
}

func (self *SidecarSkillGetViewController) readPreview() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarSkillPreview], error) {
	state := self.current()
	if !self.isWhole(state) {
		return nil
	}
	skill, original, before := state.skill, self.original, self.before
	request, choices := self.request(), maps.Clone(self.choices)
	name := ""
	for _, field := range state.fields {
		if field.Key == SidecarSkillFieldName {
			name = field.Text
		}
	}
	return func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarSkillPreview], error) {
		var preview *SidecarSkillPreview
		var err error
		if self.target.path != "" {
			var encoded []byte
			if encoded, err = self.source.file(ctx, self.target.path); err == nil {
				var ok bool
				if preview, ok = newSidecarSkillFilePreview(encoded, self.target.sha256); !ok {
					err = errSidecarReview
				}
			}
		} else {
			if err = self.checkOriginal(ctx, original); err == nil {
				preview, err = self.detect(ctx, request)
			}
		}
		if err != nil {
			return nil, err
		}
		switch {
		case original != nil:
			err = preview.checkCopy(original, choices, before)
		case skill != nil:
			if !preview.isOf(skill) {
				err = errSidecarReview
			}
		case self.target.path == "":
			// a link names no skill of the release
			err = preview.checkChoices(choices, before)
			if preview.Values.IsFeatured {
				err = errSidecarReview
			}
		}
		if err == nil && name != "" && preview.Values.Name != name {
			err = errSidecarReview
		}
		if err != nil {
			return nil, err
		}
		return newSidecarSkillReview(ctx, self.source, preview)
	}
}

// Shows what was found, with its values to change.
func (self *SidecarSkillGetViewController) reviewed(held *sidecarHeldReview[SidecarSkillPreview], err error) {
	if err != nil {
		if errors.Is(err, errSidecarSkillMoved) {
			// the changes were made on other files: the next review begins with what is
			// there now
			self.startAgain(SidecarReviewProblemRefused)
		}
		return
	}
	self.before = held.shown
	self.change(func(state *sidecarSkillGetState) {
		state.preview = held.shown
		state.changed = false
		state.fields = nil
		if self.target.path == "" && (self.target.name == "" || self.target.isCopy) {
			state.fields = self.fieldsOfPreview(held.shown.Values)
		}
	})
}

// An import that is copied must still be the one that was shown.
func (self *SidecarSkillGetViewController) checkOriginal(ctx context.Context, original *sidecarSkillReference) error {
	if original == nil || !original.wire.has("enclave") {
		return nil
	}
	now, err := self.readInstalled(ctx, original.values.Name)
	if err != nil {
		return err
	}
	if !now.same(original) {
		return errSidecarReview
	}
	return nil
}

func (self *sidecarSkillReference) hasFilesOf(other *sidecarSkillReference) bool {
	return self.values.Source == other.values.Source && self.values.Commit == other.values.Commit && slices.Equal(self.tree, other.tree)
}

// Whether a review is of the files the choices were made on, with each as chosen.
func (self *SidecarSkillPreview) checkChoices(choices map[string]bool, before *SidecarSkillPreview) error {
	if before != nil && !self.reference.hasFilesOf(before.reference) {
		return errSidecarSkillMoved
	}
	for key, enabled := range choices {
		if item := self.item(key); item == nil || item.Enabled != enabled {
			return errSidecarReview
		}
	}
	return nil
}

// Whether a review is a copy of an import: of the same files, no longer of the
// release, and with nothing on that the person did not leave or turn on.
func (self *SidecarSkillPreview) checkCopy(original *sidecarSkillReference, choices map[string]bool, before *SidecarSkillPreview) error {
	if self.Values.IsFeatured || self.Values.Name == original.values.Name || !self.reference.hasFilesOf(original) {
		return errSidecarReview
	}
	enabled := map[string]bool{}
	for _, item := range self.items {
		if !item.Enabled {
			continue
		}
		enabled[item.Key] = true
		if !choices[item.Key] && !(item.Kind == "skill" && slices.Contains(original.on, item.Key)) {
			return errSidecarReview
		}
	}
	if len(enabled) != len(self.reference.on) || slices.ContainsFunc(self.reference.on, func(key string) bool { return !enabled[key] }) {
		return errSidecarReview
	}
	return self.checkChoices(choices, before)
}

// What the skill screens ask of the disclosures.
type sidecarSkillDisclosures interface {
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
	acknowledge(ctx context.Context, disclosureId string, version int64) error
}

// The disclosure of what any import can reach.
const sidecarSkillReachDisclosureId = "import:enclave"

// The disclosures an import with a provider needs, which ask when they do: not
// again once they were accepted. One that can't be read ends the review.
func readSidecarSkillDisclosures(ctx context.Context, source sidecarSkillDisclosures, provider string) (reach *SidecarDisclosureText, asking []*SidecarDisclosureText, err error) {
	ids := []string{sidecarSkillReachDisclosureId, "enclave:" + provider}
	texts := source.disclosures(ctx, ids)
	for _, id := range ids {
		i := slices.IndexFunc(texts, func(text *SidecarDisclosureText) bool { return text != nil && text.Id == id && text.Summary != "" })
		if i < 0 {
			return nil, nil, &sidecarReadError{}
		}
		if id == sidecarSkillReachDisclosureId {
			reach = texts[i]
		}
		if texts[i].Asks && !texts[i].Covered {
			asking = append(asking, texts[i])
		}
	}
	return reach, asking, nil
}

// The review of an import, with what it asks before the first one.
func newSidecarSkillReview(ctx context.Context, source sidecarSkillDisclosures, preview *SidecarSkillPreview) (*sidecarHeldReview[SidecarSkillPreview], error) {
	reach, asking, err := readSidecarSkillDisclosures(ctx, source, preview.Offer.Provider)
	if err != nil {
		return nil, err
	}
	preview.Reach = reach
	held := &sidecarHeldReview[SidecarSkillPreview]{shown: preview}
	askSidecarSkillDisclosures(held, asking)
	return held, nil
}

func askSidecarSkillDisclosures[R any](held *sidecarHeldReview[R], asking []*SidecarDisclosureText) {
	for _, text := range asking {
		kind := SidecarReviewAskProvider
		if text.Id == sidecarSkillReachDisclosureId {
			kind = SidecarReviewAskImport
		}
		held.ask(kind, "", text.Id, text.TextVersion)
	}
}

// Records what the person accepted in a review, and checks that nothing else is
// to accept before the act.
func acceptSidecarSkillDisclosures(ctx context.Context, source sidecarSkillDisclosures, asks []*SidecarReviewAsk, provider string) error {
	for _, ask := range asks {
		if ask.disclosureId == "" {
			continue
		}
		if err := source.acknowledge(ctx, ask.disclosureId, ask.disclosureVersion); err != nil {
			return err
		}
	}
	_, asking, err := readSidecarSkillDisclosures(ctx, source, provider)
	if err == nil && 0 < len(asking) {
		err = errSidecarReview
	}
	return err
}

// Accepts one of a review's asks, or takes that back.
func (self *SidecarSkillGetViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Imports what the review of version shows, once everything it asks is accepted.
func (self *SidecarSkillGetViewController) Get(reviewVersion int64) {
	self.do(func() {
		if !self.current().changed {
			self.reviewer.actOn(reviewVersion)
		}
	})
}

func (self *SidecarSkillGetViewController) get(review *sidecarHeldReview[SidecarSkillPreview]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	original, asks := self.original, review.asks
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		if err := self.checkOriginal(ctx, original); err != nil {
			return nil, err
		}
		if err := acceptSidecarSkillDisclosures(ctx, self.source, asks, review.shown.Offer.Provider); err != nil {
			return nil, err
		}
		encoded, err := self.source.get(ctx, review.shown.confirmation())
		if err != nil {
			return nil, err
		}
		receipt, ok := newSidecarSkillReceipt(newSidecarJsonObject(encoded), review.shown.reference)
		if !ok {
			return nil, errSidecarReview
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.change(func(state *sidecarSkillGetState) {
				state.receipt = receipt
			})
		}}, nil
	}
}

// What an import came to, false for an answer about another one.
func newSidecarSkillReceipt(object sidecarJsonObject, reviewed *sidecarSkillReference) (*SidecarSkillReceipt, bool) {
	phase, _ := object.text("phase")
	receipt := &SidecarSkillReceipt{Name: reviewed.values.Name, Phase: sidecarSkillPhaseOf(phase)}
	if !object.has("reference") {
		// it waits for its approval, or for its setup: there is no machine yet
		return receipt, receipt.Phase != SidecarSkillPhaseUnknown && receipt.Phase != SidecarSkillPhaseReady
	}
	installed, ok := newSidecarSkillReference(object.object("reference"), true)
	return receipt, ok && phase != "" && reviewed.isInstalledAs(installed)
}

// Goes back from the review to the values, which stand.
func (self *SidecarSkillGetViewController) Back() {
	self.do(func() {
		self.reviewer.back()
	})
}
