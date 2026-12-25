//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_rows.go -- the rules of the model screens over the core's
// catalog: which rows of a task type may be picked, shown or run, what a pick
// must be shown with first, and a model's names and efforts (DESIGN-UI T4, T48,
// T49; DESIGN-COMPUTE 6.3, 16.4, 40.13).

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The task types a model is picked for, in the order shown. Keep these untyped
// so gomobile exports them on every app platform.
const (
	SidecarModelTaskChat     = "chat"
	SidecarModelTaskQuickFix = "quick_fix"
	SidecarModelTaskHardBug  = "hard_bug"
	SidecarModelTaskBuild    = "build"
	SidecarModelTaskFiles    = "files"
	SidecarModelTaskOps      = "ops"
	SidecarModelTaskResearch = "research"
)

func sidecarModelTasks() []string {
	return []string{
		SidecarModelTaskChat, SidecarModelTaskQuickFix, SidecarModelTaskHardBug, SidecarModelTaskBuild,
		SidecarModelTaskFiles, SidecarModelTaskOps, SidecarModelTaskResearch,
	}
}

// Who can read the work (SidecarModelRow.Group), in the order shown: a pair is in
// the group of the member that keeps less, and a session that is open in a harness
// in the last.
const (
	SidecarModelGroupEnterprise = SidecarModelTierEnterprise
	SidecarModelGroupLight      = SidecarModelTierLight
	SidecarModelGroupNotPrivate = SidecarModelTierNotPrivate

	// The groups of an older daemon, which says no tier: where a model runs.
	SidecarModelGroupDevice = "device"
	SidecarModelGroupTee    = "tee"
	SidecarModelGroupPlans  = "plans"
	// on a provider key of the person's
	SidecarModelGroupKeys      = "keys"
	SidecarModelGroupProviders = "providers"
	// a task handed whole to a session that is open in a harness
	SidecarModelGroupSessions = "sessions"
	// a pick that this device has no model for now
	SidecarModelGroupGone = "gone"
)

// The groups by the core's names for them, which are its own words.
var sidecarModelGroups = map[string]string{
	"On this device":               SidecarModelGroupDevice,
	"In verified hardware":         SidecarModelGroupTee,
	"Your plans":                   SidecarModelGroupPlans,
	"Your keys":                    SidecarModelGroupKeys,
	"Providers that see your work": SidecarModelGroupProviders,
	"Attached sessions":            SidecarModelGroupSessions,
	"Unavailable":                  SidecarModelGroupGone,
}

var errSidecarModelListing = errors.New("models: the listing is not one of the task type")

const (
	// An offer of an open session is one for this long after the harness was
	// last heard, and it is shown for a day.
	sidecarModelOfferLifetime = 75 * time.Minute
	sidecarModelOfferShown    = 24 * time.Hour

	sidecarModelOfferPrefix = "attached+"
)

// What the models of a task type are picked for.
type sidecarModelScope struct {
	// a SidecarModelUse* value
	use string
	// the program and the version of it that is edited, for its own task type,
	// and the pick it has
	programId      string
	programVersion string
	task           string
	pick           string
}

// Checks a task type's answer. One with a row that names nothing, two rows of
// one name, a session as the pick, or a recommendation that could not be picked
// is not shown at all: it would act on something else than it says.
func sidecarCheckModelPicker(picker *sidecar.InferPicker, task string) error {
	if picker == nil || string(picker.Task) != task {
		return errSidecarModelListing
	}
	ids := map[string]bool{}
	offers := map[string]bool{}
	for _, row := range picker.Rows {
		if row == nil || row.Id == "" || ids[row.Id] {
			return errSidecarModelListing
		}
		ids[row.Id] = true
		if row.Worker != nil && row.Worker.Attached != nil {
			if offers[row.Worker.Attached.Id] {
				return errSidecarModelListing
			}
			offers[row.Worker.Attached.Id] = true
		}
	}
	if picker.Pick != "" {
		if row := picker.Entry(picker.Pick); row == nil || sidecarModelSession(row) {
			return errSidecarModelListing
		}
	}
	for _, id := range picker.Recommendations {
		row := picker.Entry(id)
		if row == nil || !sidecarModelPickable(row) || !row.Tag.Recommended || !sidecarModelSigned(row) {
			return errSidecarModelListing
		}
	}
	return nil
}

// The rows of an answer for what is picked. A program's entry agent and a choice
// of one model never take a session, and neither shows the person's own pick.
func (self *sidecarModelScope) picker(picker *sidecar.InferPicker) *sidecar.InferPicker {
	if self.use == SidecarModelUsePersonal {
		return picker
	}
	scoped := *picker
	scoped.Pick = ""
	scoped.Rows = []*sidecar.InferPickerRow{}
	for _, row := range picker.Rows {
		if row.Worker == nil || sidecarModelSession(row) || self.use == SidecarModelUseChoice && !sidecarModelSingle(row) {
			continue
		}
		scoped.Rows = append(scoped.Rows, row)
	}
	if self.use == SidecarModelUseProgram && string(picker.Task) == self.task && scoped.Entry(self.pick) != nil {
		scoped.Pick = self.pick
	}
	scoped.Recommendations = []string{}
	for _, id := range picker.Recommendations {
		if scoped.Entry(id) != nil {
			scoped.Recommendations = append(scoped.Recommendations, id)
		}
	}
	return &scoped
}

// One model by one of its own names, with its effort kept.
func sidecarModelSingle(row *sidecar.InferPickerRow) bool {
	return row.Worker != nil && row.Mentor == nil && !row.WholeTask && !sidecarModelSession(row) && !strings.Contains(row.Id, "+") &&
		(row.Id == row.Worker.Name || slices.Contains(row.Worker.Names, row.Id))
}

func sidecarModelSessionEntry(entry *sidecar.InferModelsEntry) bool {
	return entry != nil && (entry.Kind == sidecar.InferCatalogKindAttached || entry.Attached != nil ||
		strings.HasPrefix(entry.Name, "harness/") || strings.HasPrefix(entry.Provider, "harness:"))
}

// Whether a row is an open session of a harness, or says that it is.
func sidecarModelSession(row *sidecar.InferPickerRow) bool {
	return strings.HasPrefix(row.Id, sidecarModelOfferPrefix) || sidecarModelSessionEntry(row.Worker) || sidecarModelSessionEntry(row.Mentor)
}

// Whether a signed source vouches for the names and labels of a row.
func sidecarModelSigned(row *sidecar.InferPickerRow) bool {
	return row.Worker != nil && row.Worker.Signed && (row.Mentor == nil || row.Mentor.Signed)
}

// Whether a row may be picked: one model, or a pair that is named as its two
// members in a role this version knows.
func sidecarModelPickable(row *sidecar.InferPickerRow) bool {
	if row.Worker == nil || sidecarModelSession(row) || row.Disabled != "" || row.Tag.Disabled {
		return false
	}
	single := !strings.Contains(row.Id, "+")
	if row.WholeTask || row.Mentor == nil {
		return row.Mentor == nil && single
	}
	worker, mentor := row.Worker.Name, row.Mentor.Name
	if worker == mentor || strings.Contains(worker, "+") || strings.Contains(mentor, "+") {
		return false
	}
	return row.Id == worker+"+mentor:"+mentor || row.Id == worker+"+fallback:"+mentor
}

// Whether a row is of a privacy tier that is off, so that no list has it.
func sidecarModelTierRefused(row *sidecar.InferPickerRow) bool {
	for _, entry := range []*sidecar.InferModelsEntry{row.Worker, row.Mentor} {
		if entry != nil && entry.RefusedBy == sidecar.ComputeModelRuleTier {
			return true
		}
	}
	return false
}

// Whether the settings of now have the tier Not private off, by the person or the
// network, which keeps the work out of every open session. An older daemon says it
// with its own name for it.
func sidecarModelNotPrivateOff(settings *sidecar.InferModelsSettings) bool {
	return settings.TeeOnly || slices.Contains(sidecarModelTiersOffOf(settings), SidecarModelTierNotPrivate)
}

// The tiers that are off by the settings of now, in the order shown.
func sidecarModelTiersOffOf(settings *sidecar.InferModelsSettings) []string {
	off := []string{}
	for _, tier := range sidecar.ModelTiersAll() {
		if settings.Tiers != nil && !slices.Contains(settings.Tiers, tier) || settings.NetworkTiers != nil && !slices.Contains(settings.NetworkTiers, tier) {
			off = append(off, string(tier))
		}
	}
	return off
}

// Whether the network has the tier Not private off, whatever the person set.
func sidecarModelNetworkNotPrivateOff(settings *sidecar.InferModelsSettings) bool {
	return settings.NetworkTiers != nil && !slices.Contains(settings.NetworkTiers, sidecar.ModelTierNotPrivate)
}

// Whether a rule is that of the privacy tiers, by its name of now or of an older
// daemon.
func sidecarModelTierRule(rule sidecar.ComputeModelRule) bool {
	return rule == sidecar.ComputeModelRuleTier || rule == sidecarModelRuleTeeOnly
}

// Whether the settings of now have a model's tier off. One of no tier is an older
// daemon's, which knows the TEE alone.
func sidecarModelTierIsOff(entry *sidecar.InferModelsEntry, settings *sidecar.InferModelsSettings) bool {
	if tierId := sidecarModelTierIdOf(entry.Tier); tierId != "" {
		return slices.Contains(sidecarModelTiersOffOf(settings), tierId)
	}
	return sidecarModelNotPrivateOff(settings) && !sidecarModelTeeAllowed(entry)
}

func sidecarModelRefused(entry *sidecar.InferModelsEntry) bool {
	return entry.RefusedBy != "" || entry.Unavailable == "model_refused"
}

// Whether a row is shown without Show all: what can be picked, the pick, the
// device's own model, and a session that is open or has just closed.
func sidecarModelShown(row *sidecar.InferPickerRow, pick string) bool {
	if !sidecarModelSession(row) {
		return row.Own || row.Id == pick || sidecarModelPickable(row)
	}
	if row.Worker == nil || sidecarModelRefused(row.Worker) {
		return false
	}
	return row.Worker.Attached != nil && row.Worker.Attached.Closed || row.Disabled == "" && row.Worker.Unavailable == ""
}

// Whether the settings of now let a session take the task. They can refuse it
// before the next listing says so.
func sidecarModelSessionAllowed(row *sidecar.InferPickerRow, settings *sidecar.InferModelsSettings) bool {
	if settings == nil || settings.Unreadable || settings.McpReadRule != "" || sidecarModelNotPrivateOff(settings) || row.Worker == nil || sidecarModelRefused(row.Worker) {
		return false
	}
	return settings.Allow == nil || slices.ContainsFunc(settings.Allow, func(glob string) bool {
		return glob == "*" || glob == "harness:*" || glob == row.Worker.Provider
	})
}

// The offer a session's row opens a review of, "" for none. It is a separate
// task and never a worker, a default, a pair or a label that is vouched for.
func sidecarModelOffer(row *sidecar.InferPickerRow, now time.Time) string {
	worker := row.Worker
	if worker == nil || worker.Attached == nil {
		return ""
	}
	offer := worker.Attached
	if !row.WholeTask || worker.Kind != sidecar.InferCatalogKindAttached || worker.Signed || worker.Label != sidecar.ComputeLabelNone ||
		row.Local || row.Free || row.Own || row.Mentor != nil || row.SuggestedMentor != nil || row.Acknowledge ||
		row.Tag.Recommended || row.Tag.Disabled || row.Disabled != "" || worker.Unavailable != "" || worker.RefusedBy != "" {
		return ""
	}
	if worker.Name != offer.Name || !strings.HasPrefix(offer.Name, "harness/"+offer.Binary+"/") || worker.Provider != "harness:"+offer.Binary ||
		len(worker.Efforts) == 0 || string(worker.Efforts[len(worker.Efforts)-1]) != offer.Effort || strings.TrimSpace(offer.Path) == "" ||
		row.Id != sidecarModelOfferPrefix+offer.Id || len(offer.Id) != 64 || strings.Trim(offer.Id, "0123456789abcdef") != "" {
		return ""
	}
	for _, said := range []string{offer.Model, offer.Binary, offer.Harness, offer.Device, offer.Session, offer.Effort, offer.Permission} {
		if strings.TrimSpace(said) == "" {
			return ""
		}
	}
	notice := offer.Disclosure
	age := now.Sub(time.UnixMilli(offer.UpdatedMs))
	if offer.Closed || offer.UpdatedMs <= 0 || age < 0 || sidecarModelOfferLifetime <= age ||
		!slices.Contains([]string{"auto", "queue", "new_session"}, offer.WhenBusy) ||
		notice == nil || notice.Id != "harness:"+offer.Binary || notice.Version == 0 || strings.TrimSpace(notice.Text) == "" {
		return ""
	}
	return offer.Id
}

// Whether a session is still listed, a day after it was last heard.
func sidecarModelOfferListed(row *sidecar.InferPickerRow, now time.Time) bool {
	return row.Worker != nil && row.Worker.Attached != nil && 0 < row.Worker.Attached.UpdatedMs &&
		now.Sub(time.UnixMilli(row.Worker.Attached.UpdatedMs)) < sidecarModelOfferShown
}

// Who runs a model, as the screens name them: the company of a provider or of the
// person's own key, or the name they gave their own address.
func sidecarModelProviderNameOf(provider string) string {
	if !sidecar.ProviderKeySlug(provider) {
		return sidecarModelProviderName(provider)
	}
	for _, definition := range sidecar.ProviderKeyDefinitions() {
		if definition.Id != sidecar.ProviderKeyCustom && definition.RuleSlug() == provider {
			return definition.Name
		}
	}
	return strings.TrimSuffix(provider, "key")
}

// How a session is (SidecarModelSession.State).
const (
	SidecarModelSessionIdle        = "idle"
	SidecarModelSessionBusy        = "busy"
	SidecarModelSessionClosed      = "closed"
	SidecarModelSessionUnavailable = "unavailable"
	// the privacy tier of every harness, Not private, is off, for the team or for
	// the person
	SidecarModelSessionTeamTierOff = "team_tier_off"
	SidecarModelSessionTierOff     = "tier_off"
	// a rule of the team or of the person keeps the work out of it
	SidecarModelSessionTeamTeeOnly    = "team_tee_only"
	SidecarModelSessionTeeOnly        = "tee_only"
	SidecarModelSessionTeamNotAllowed = "team_not_allowed"
	SidecarModelSessionNotAllowed     = "not_allowed"
)

func sidecarModelSessionState(row *sidecar.InferPickerRow, settings *sidecar.InferModelsSettings, now time.Time) string {
	offer := row.Worker.Attached
	switch refusedBy := row.Worker.RefusedBy; {
	case settings != nil && settings.McpReadRule == sidecar.ComputeModelRuleFloor || refusedBy == sidecar.ComputeModelRuleFloor:
		return SidecarModelSessionTeamTeeOnly
	case settings != nil && sidecarModelNetworkNotPrivateOff(settings):
		return SidecarModelSessionTeamTierOff
	case settings != nil && sidecarModelNotPrivateOff(settings) || refusedBy == sidecar.ComputeModelRuleTier || refusedBy == sidecarModelRuleTeeOnly:
		return SidecarModelSessionTierOff
	case refusedBy == sidecar.ComputeModelRuleProvider:
		return SidecarModelSessionTeamNotAllowed
	case settings != nil && !sidecarModelSessionAllowed(row, settings):
		return SidecarModelSessionNotAllowed
	case offer.Closed || sidecarModelOfferLifetime <= now.Sub(time.UnixMilli(offer.UpdatedMs)):
		return SidecarModelSessionClosed
	case settings == nil || sidecarModelOffer(row, now) == "":
		return SidecarModelSessionUnavailable
	case offer.Busy:
		return SidecarModelSessionBusy
	}
	return SidecarModelSessionIdle
}

// What a pick was shown with: a confirmation is of this, and no other. The tag
// is not in it, which moves as results come and discloses nothing.
func sidecarModelRevision(row *sidecar.InferPickerRow) string {
	parts := []any{"model", row.Id, row.Name, row.Price, row.Privacy, row.Acknowledge}
	for _, entry := range []*sidecar.InferModelsEntry{row.Worker, row.Mentor} {
		if entry != nil {
			parts = append(parts, entry.Name, string(entry.Label), entry.Signed, entry.DisclosureId, entry.DisclosureLine, entry.HolderLine)
		}
	}
	return sidecarDigestOf(parts...)
}

// -- a model's names

// Whether a glob of the settings' allow matches a name: * takes any run of
// characters, and every other character itself.
func sidecarModelGlob(glob string, name string) bool {
	parts := strings.Split(glob, "*")
	if len(parts) == 1 {
		return glob == name
	}
	rest, ok := strings.CutPrefix(name, parts[0])
	if !ok {
		return false
	}
	for _, part := range parts[1 : len(parts)-1] {
		_, after, found := strings.Cut(rest, part)
		if !found {
			return false
		}
		rest = after
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

// Whether allow lets a model run by any of its names. nil allows every model.
func sidecarModelAllowed(entry *sidecar.InferModelsEntry, allow []string) bool {
	return allow == nil || slices.ContainsFunc(allow, func(glob string) bool {
		return sidecarModelGlob(glob, entry.Name) || slices.ContainsFunc(entry.Names, func(name string) bool {
			return sidecarModelGlob(glob, name)
		})
	})
}

// Whether TEE only lets a model run: one on this device, or in a TEE of any
// label.
func sidecarModelTeeAllowed(entry *sidecar.InferModelsEntry) bool {
	return entry.Kind == sidecar.InferCatalogKindLocal || slices.Contains([]sidecar.ComputeLabel{"AP", "A1", "A2"}, entry.Label)
}

// The models a person can default to or allow: no session, which is one task,
// and nothing without a name.
func sidecarModelEntries(entries []*sidecar.InferModelsEntry) []*sidecar.InferModelsEntry {
	models := []*sidecar.InferModelsEntry{}
	for _, entry := range entries {
		if entry != nil && entry.Name != "" && entry.Kind != sidecar.InferCatalogKindSearch && !sidecarModelSessionEntry(entry) {
			models = append(models, entry)
		}
	}
	return models
}

// The model a name, an alias or a name at an effort is of, nil for none.
func sidecarModelEntryOf(entries []*sidecar.InferModelsEntry, name string) *sidecar.InferModelsEntry {
	if name == "" {
		return nil
	}
	for _, entry := range entries {
		if entry.Name == name || entry.Alias == name || slices.Contains(entry.Names, name) {
			return entry
		}
	}
	return nil
}

// The name of a model at an effort, "" where it has none. A name made of its
// alias comes first.
func sidecarModelNameAt(entry *sidecar.InferModelsEntry, effort string) string {
	if effort == string(entry.DefaultEffort) && entry.Name != "" {
		return entry.Name
	}
	found := ""
	for _, name := range entry.Names {
		if !strings.HasSuffix(name, "-"+effort) {
			continue
		}
		if entry.Alias == "" || name == entry.Alias+"-"+effort {
			return name
		}
		if found == "" {
			found = name
		}
	}
	return found
}

// The effort a name runs its model at, the default where the name says none.
func sidecarModelEffortOf(entry *sidecar.InferModelsEntry, name string) string {
	for _, effort := range entry.Efforts {
		if sidecarModelNameAt(entry, string(effort)) == name {
			return string(effort)
		}
	}
	return string(entry.DefaultEffort)
}

// A model by a name of its at an effort: its shown name, and the effort where
// that is not the model's own, or where nothing says what the model's own is.
func sidecarModelNameAndEffort(entry *sidecar.InferModelsEntry, name string) string {
	shown, effort := sidecarModelShownName(entry, name), ""
	switch {
	case entry == nil:
		// a name of an unknown form is shown whole, with its effort
		if shown != sidecarShownText(name) {
			_, effort = sidecarModelBase(name)
		}
	case entry.Attached == nil && 1 < len(entry.Efforts):
		if effort = sidecarModelEffortOf(entry, name); effort == string(entry.DefaultEffort) {
			effort = ""
		}
	}
	if effort != "" {
		shown += " · " + sidecarShownText(effort)
	}
	return shown
}

// A row's title: its model, a pair's two in the core's words, or a session as
// the core names it.
func sidecarModelRowName(row *sidecar.InferPickerRow) string {
	// a plan's task on a machine names the machine after its id
	id, _, _ := strings.Cut(row.Id, "@")
	pair, ok := sidecar.ParsePickerCombination(id)
	words, found := strings.CutPrefix(row.Name, pair.Worker)
	if !ok || !found || row.Worker != nil && row.Worker.Attached != nil {
		return sidecarShownText(row.Name)
	}
	if pair.Mentor != "" {
		words = strings.Replace(words, pair.Mentor, sidecarModelNameAndEffort(row.Mentor, pair.Mentor), 1)
	}
	return sidecarModelNameAndEffort(row.Worker, pair.Worker) + sidecarShownText(words)
}

// The full names of a row's models, for the lines under its title. A session has
// no name of the catalog's.
func sidecarModelRowFullNames(row *sidecar.InferPickerRow) *StringList {
	if row.Worker != nil && row.Worker.Attached != nil {
		return NewStringList()
	}
	title := sidecarModelRowName(row)
	id, _, _ := strings.Cut(row.Id, "@")
	pair, ok := sidecar.ParsePickerCombination(id)
	switch {
	case !ok:
		return sidecarModelFullNames(title, row.Name)
	case pair.Mentor != "":
		return sidecarModelFullNames(title, pair.Worker, pair.Mentor)
	}
	return sidecarModelFullNames(title, pair.Worker)
}

// The names that allow the chosen models, each at every effort, in the
// catalog's order.
func sidecarModelAllowOf(entries []*sidecar.InferModelsEntry, chosen map[string]bool) []string {
	names := []string{}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !chosen[entry.Name] {
			continue
		}
		for _, name := range sidecarModelNames(entry) {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

func sidecarModelNames(entry *sidecar.InferModelsEntry) []string {
	if len(entry.Names) == 0 {
		return []string{entry.Name}
	}
	return entry.Names
}

// The fastest rate the release measured, nil for none. One that is no number is
// none.
func sidecarModelFastestRate(local *sidecar.InferModelsLocal) *sidecar.InferDecodeRate {
	var fastest *sidecar.InferDecodeRate
	for _, rate := range local.DecodeRates {
		if rate != nil && 0 < rate.TokensPerSecond && rate.TokensPerSecond < 1e9 && (fastest == nil || fastest.TokensPerSecond < rate.TokensPerSecond) {
			fastest = rate
		}
	}
	return fastest
}

// A pull's part done in whole percent, -1 while its size is not known.
func sidecarModelPullPercent(progress *sidecar.InferPullProgress) int {
	if progress == nil || progress.ByteCount <= 0 {
		return -1
	}
	done := min(max(progress.DoneByteCount, 0), progress.ByteCount)
	return int(done * 100 / progress.ByteCount)
}
