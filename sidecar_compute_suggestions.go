//go:build !ios_extension && !js

// The first suggestions on Burner's and Bot's first screens (COMPUTE §48.16; DESIGN-UI T68): which cards show, in
// order. The app keeps what the person did with each card in its private storage, by member, and draws what this
// answers. No answer names a plan or a price: the third card opens the sheet Upsell chooses for its action.
package sdk

import (
	"github.com/urnetwork/sidecar"
)

// The cards.
const (
	// "Set up Burner": the person's address, on their devices.
	SidecarSuggestionBurner = "burner"
	// "Try Bot on this device": a local model, free.
	SidecarSuggestionBot = "bot"
	// "Run your mail around the clock and use bigger models".
	SidecarSuggestionCompute = "compute"
)

// What the person did with the cards so far. Onboarding shows none.
type sidecarSuggestionState struct {
	Onboarding       bool `json:"onboarding,omitempty"`
	BurnerUsed       bool `json:"burner_used,omitempty"`
	BurnerDismissed  bool `json:"burner_dismissed,omitempty"`
	BotUsed          bool `json:"bot_used,omitempty"`
	BotDismissed     bool `json:"bot_dismissed,omitempty"`
	ComputeUsed      bool `json:"compute_used,omitempty"`
	ComputeDismissed bool `json:"compute_dismissed,omitempty"`
}

// One card, and for the third the action whose sheet Upsell chooses.
type sidecarSuggestion struct {
	Id     string `json:"id"`
	Action string `json:"action,omitempty"`
}

type sidecarSuggestions struct {
	Suggestions []*sidecarSuggestion `json:"suggestions"`
}

// The cards that show now, in order. Burner and Bot show until one is used or both are dismissed, and only then does
// compute show, alone, until it is used or dismissed.
func (self *sidecarSuggestionState) cards() []*sidecarSuggestion {
	cards := []*sidecarSuggestion{}
	switch {
	case self.Onboarding:
	case self.BurnerUsed || self.BotUsed || (self.BurnerDismissed && self.BotDismissed):
		if !self.ComputeUsed && !self.ComputeDismissed {
			cards = append(cards, &sidecarSuggestion{Id: SidecarSuggestionCompute, Action: sidecar.ComputeActionEnclave})
		}
	default:
		if !self.BurnerDismissed {
			cards = append(cards, &sidecarSuggestion{Id: SidecarSuggestionBurner})
		}
		if !self.BotDismissed {
			cards = append(cards, &sidecarSuggestion{Id: SidecarSuggestionBot})
		}
	}
	return cards
}

// The first suggestions for state, the JSON the app keeps of what the person did with them ("" for nothing yet):
// onboarding, burner_used, burner_dismissed, bot_used, bot_dismissed, compute_used and compute_dismissed.
func (self *SidecarCompute) Suggestions(state string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		done := &sidecarSuggestionState{}
		if err := sidecarComputeDecode(state, done); err != nil {
			return "", err
		}
		return sidecarComputeJson(&sidecarSuggestions{Suggestions: done.cards()}, nil)
	})
}
