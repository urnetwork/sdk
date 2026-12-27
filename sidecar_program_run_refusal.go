//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_run_refusal.go -- why a run of a program did not start, and what
// the person can do about it (DESIGN-UI T14). The core says it by a code, on this
// device or through its daemon; here the code becomes the sentence and the way out,
// so that every app says the same. No words of the core are shown.

import (
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// Why a run did not start (SidecarProgramRunRefusal.ReasonId). Each is a sentence,
// programs_run_refused_<id>.
const (
	// what was given for Input can't be used
	SidecarProgramRunRefusedInput = "input"
	// its agents are told nothing and it asks for nothing
	SidecarProgramRunRefusedNothing = "nothing"
	// Agent is made for an enclave; for the person's own devices
	SidecarProgramRunRefusedProfile     = "profile"
	SidecarProgramRunRefusedProfileHere = "profile_here"
	// Agent may not use Model
	SidecarProgramRunRefusedModel = "model"
	// a disclosure is to be read first
	SidecarProgramRunRefusedDisclosure = "disclosure"
	// Agent asks for tools it may not have, or for too many for Model
	SidecarProgramRunRefusedTools = "tools"
	// it is a skill's import, which is talked to on its own page
	SidecarProgramRunRefusedImport = "import"
	// the time it must end by has passed
	SidecarProgramRunRefusedDue = "due"
	// the enclave Place can't be reached, is a skill's own, or its tier is off
	SidecarProgramRunRefusedPlace        = "place"
	SidecarProgramRunRefusedPlaceOfSkill = "place_of_skill"
	SidecarProgramRunRefusedTier         = "tier"
	// the program changed meanwhile: the page has what it is now
	SidecarProgramRunRefusedChanged = "changed"
	// nobody knows whether it started. Its runs say
	SidecarProgramRunRefusedUnsure = "unsure"
	SidecarProgramRunRefusedFailed = "failed"
)

// What the person can do then (SidecarProgramRunRefusal.WayId).
const (
	// nothing but to start it again
	SidecarProgramRunWayNone = ""
	// fields of the form: the input named Input, the time, the place
	SidecarProgramRunWayInputs = "inputs"
	SidecarProgramRunWayDue    = "due"
	SidecarProgramRunWayPlace  = "place"
	// the program's model on its page, or the person's own rules for models
	SidecarProgramRunWayModel  = "model"
	SidecarProgramRunWayModels = "models"
	// the disclosure DisclosureId
	SidecarProgramRunWayDisclosure = "disclosure"
	// a first enclave
	SidecarProgramRunWayEnclave = "enclave"
	// the import's own page
	SidecarProgramRunWayImport = "import"
)

// Why the run of the form did not start, and the way out. Immutable.
type SidecarProgramRunRefusal struct {
	// SidecarProgramRunRefused* and SidecarProgramRunWay* values
	ReasonId string `json:"reason_id"`
	WayId    string `json:"way_id"`
	// what the sentence names, untrusted; "" where it names none
	Agent string `json:"agent"`
	Input string `json:"input"`
	Model string `json:"model"`
	Place string `json:"place"`
	// for its way, "" for any other
	DisclosureId string `json:"disclosure_id"`
	// the text is the page of the privacy tiers: show that page over the form, as
	// everywhere, in place of Disclosures. The refusal goes by itself once the page is
	// accepted, on any device of the person's, and the run waits for StartRun
	NeedsTiers bool `json:"needs_tiers"`
}

// A run that was asked for and never answered: it may have started.
var errSidecarProgramRunUnsure = errors.New("the program's run was asked for and not answered")

// The core's refusal of a run, from this device or its daemon; nil for another
// failure.
func sidecarProgramRunRefused(err error) *sidecar.ProgramRunRefusedError {
	var refused *sidecar.ProgramRunRefusedError
	if errors.As(err, &refused) {
		return refused
	}
	var control *sidecarControlError
	if errors.As(err, &control) && errors.As(control.ProgramRun, &refused) {
		return refused
	}
	return nil
}

// What a run that failed says of itself. The core's own answer stands, as a call that
// never left does: after anything else it may have started.
func sidecarProgramRunError(err error, isRemote bool) error {
	if err == nil || !isRemote || sidecarProgramRunRefused(err) != nil || !sidecarRemoteUnanswered(err) ||
		errors.Is(err, errSidecarRemoteNotSent) || errors.Is(err, errSidecarProgramsNoCore) || sidecarSaveKeyReason(err) != "" {
		return sidecarProgramsActed(err)
	}
	return errSidecarProgramRunUnsure
}

// The refusal of a run of page that ended with err, nil where the browser's key was
// the reason (FailedReason). due is what the run was asked with, places those it could
// be asked for.
func newSidecarProgramRunRefusal(err error, page *SidecarProgramPage, due time.Time, places []*SidecarProgramRunPlace, now time.Time) *SidecarProgramRunRefusal {
	if err == nil || page == nil || sidecarSaveKeyReason(err) != "" {
		return nil
	}
	refusal := &SidecarProgramRunRefusal{ReasonId: SidecarProgramRunRefusedFailed}
	refused := sidecarProgramRunRefused(err)
	if refused == nil {
		switch {
		case errors.Is(err, errSidecarProgramRunUnsure):
			refusal.ReasonId = SidecarProgramRunRefusedUnsure
		case !due.IsZero() && !sidecarDueFits(due, now):
			refusal.ReasonId, refusal.WayId = SidecarProgramRunRefusedDue, SidecarProgramRunWayDue
		}
		return refusal
	}
	agent, input := sidecarSessionLine(refused.Agent), sidecarSessionLine(refused.Input)
	model, place := sidecarSessionLine(refused.Model), sidecarSessionLine(refused.Place)
	// of its first agent the page can change the model, of another only the rules help
	modelWay := SidecarProgramRunWayModels
	if page.Models != nil && page.entry != "" && agent == page.entry {
		modelWay = SidecarProgramRunWayModel
	}
	// set only with all that its sentence names
	set := func(reasonId string, wayId string, named ...string) {
		if !slices.Contains(named, "") {
			refusal.ReasonId, refusal.WayId = reasonId, wayId
		}
	}
	switch refused.Code {
	case sidecar.ProgramRunRefusedInput:
		if slices.ContainsFunc(page.inputs, func(one *SidecarProgramInput) bool { return one.Name == refused.Input }) {
			set(SidecarProgramRunRefusedInput, SidecarProgramRunWayInputs, input)
			// as the form's row has it, for the app to find
			input = refused.Input
		}
	case sidecar.ProgramRunRefusedNothing:
		set(SidecarProgramRunRefusedNothing, SidecarProgramRunWayNone)
	case sidecar.ProgramRunRefusedProfile:
		way := SidecarProgramRunWayEnclave
		if len(places) != 0 {
			way = SidecarProgramRunWayPlace
		}
		if set(SidecarProgramRunRefusedProfile, way, agent); place != "" {
			set(SidecarProgramRunRefusedProfileHere, SidecarProgramRunWayPlace, agent)
		}
	case sidecar.ProgramRunRefusedModel:
		set(SidecarProgramRunRefusedModel, modelWay, agent, model)
	case sidecar.ProgramRunRefusedDisclosure:
		set(SidecarProgramRunRefusedDisclosure, SidecarProgramRunWayDisclosure, refused.DisclosureId)
		refusal.DisclosureId = refused.DisclosureId
		refusal.NeedsTiers = refused.DisclosureId == sidecar.ComputeDisclosureIdModelTiers
	case sidecar.ProgramRunRefusedTools:
		set(SidecarProgramRunRefusedTools, modelWay, agent, model)
	case sidecar.ProgramRunRefusedImport:
		// the way there is the page's own
		set(SidecarProgramRunRefusedImport, SidecarProgramRunWayImport, page.ImportName)
	case sidecar.ProgramRunRefusedPlace:
		set(SidecarProgramRunRefusedPlace, SidecarProgramRunWayPlace, place)
	case sidecar.ProgramRunRefusedSkillPlace:
		set(SidecarProgramRunRefusedPlaceOfSkill, SidecarProgramRunWayPlace, place)
	case sidecar.ProgramRunRefusedTier:
		set(SidecarProgramRunRefusedTier, SidecarProgramRunWayPlace, place)
	case sidecar.ProgramRunRefusedChanged:
		set(SidecarProgramRunRefusedChanged, SidecarProgramRunWayNone)
	case sidecar.ProgramRunRefusedUnsure:
		set(SidecarProgramRunRefusedUnsure, SidecarProgramRunWayNone)
	}
	refusal.Agent, refusal.Input, refusal.Model, refusal.Place = agent, input, model, place
	return refusal
}

// Takes back a refusal that asks for the page of the privacy tiers once the page is
// accepted. The form stands as it was, and nothing starts by itself.
func (self *SidecarProgramViewController) waitTiers() {
	needs := func() bool {
		refusal := self.current().refusal
		return refusal != nil && refusal.NeedsTiers
	}
	if !needs() {
		self.tierWaits.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.tierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		if accepted && err == nil && needs() {
			self.change(func(state *sidecarProgramState) { state.forgetRefusal() })
		}
	})
}
