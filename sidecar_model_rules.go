//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_rules.go -- the person's models settings inside a controller of
// the model screens: read, checked, and changed so that a change shows at once,
// is sent after the ones before it, and goes back when it was not saved.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

var errSidecarModelRules = errors.New("models: the settings contradict themselves")

// The settings in a controller's state.
type sidecarModelRules struct {
	read     sidecarRead
	settings *sidecar.InferModelsSettings
	// as the person set them, while that is being saved
	changing *sidecar.InferModelsSettings
}

// The settings as they are shown, nil before they were read.
func (self *sidecarModelRules) now() *sidecar.InferModelsSettings {
	if self.changing != nil {
		return self.changing
	}
	return self.settings
}

// The settings where the person may change them, else nil.
func (self *sidecarModelRules) open() *sidecar.InferModelsSettings {
	if now := self.now(); now != nil && !now.Unreadable {
		return now
	}
	return nil
}

type sidecarModelRulesSource interface {
	settings(ctx context.Context) (*sidecar.InferModelsSettings, error)
	set(ctx context.Context, change *sidecar.InferModelsChange) error
}

// The reads of the settings, or of one type's models.
type sidecarModelReads struct {
	asks       sidecarViewAsks
	answeredAt time.Time
	// the settings or the files changed since it was read
	stale bool
}

// Reads and changes the settings of a controller. For its goroutine alone.
type sidecarModelRulesEditor[S any] struct {
	view    *sidecarView[S]
	source  sidecarModelRulesSource
	rulesOf func(state *S) *sidecarModelRules
	// what is shown goes by the settings, and they changed
	shown func()

	reads sidecarModelReads
	// every write of the models' settings, picks among them
	sends sidecarViewSends
}

func (self *sidecarModelRulesEditor[S]) read(asked bool) {
	self.view.change(func(state *S) {
		self.rulesOf(state).read.begin(asked)
	})
	sidecarViewAsk(self.view, &self.reads.asks, func(ctx context.Context) (*sidecar.InferModelsSettings, error) {
		settings, err := self.source.settings(ctx)
		if err != nil {
			return nil, err
		}
		return settings, sidecarCheckModelSettings(settings)
	}, func(settings *sidecar.InferModelsSettings, err error) {
		if err == nil {
			self.reads.answeredAt = time.Now()
		}
		self.view.change(func(state *S) {
			rules := self.rulesOf(state)
			if err != nil {
				if rules.read.fail(err, self.reads.answeredAt) {
					rules.settings = nil
				}
				return
			}
			sidecarReadAnswered(state, func(state *S) *sidecarRead { return &self.rulesOf(state).read }, self.reads.answeredAt, func() bool {
				rules.settings = settings
				return false
			})
		})
		self.shown()
	})
}

// Makes a change of the settings, which show as apply sets them until it is
// saved. done has its error, on the goroutine.
func (self *sidecarModelRulesEditor[S]) set(change *sidecar.InferModelsChange, apply func(settings *sidecar.InferModelsSettings), done func(err error)) {
	next := *self.rulesOf(self.view.current()).now()
	apply(&next)
	self.view.change(func(state *S) {
		self.rulesOf(state).changing = &next
	})
	self.shown()
	sidecarViewSend(self.view, &self.sends, func(ctx context.Context) (bool, error) {
		return true, self.source.set(ctx, change)
	}, func(_ bool, err error) {
		self.view.change(func(state *S) {
			rules := self.rulesOf(state)
			if err == nil {
				rules.settings = &next
			}
			if rules.changing == &next {
				rules.changing = nil
			}
		})
		done(err)
		self.shown()
	})
}

// What an older daemon calls the tier Not private being off.
const sidecarModelRuleTeeOnly sidecar.ComputeModelRule = "tee_only"

// Checks the settings as a device or its daemon gave them. A rule this version
// does not know is never read as none.
func sidecarCheckModelSettings(settings *sidecar.InferModelsSettings) error {
	if settings == nil {
		return errSidecarModelRules
	}
	for _, raw := range []json.RawMessage{settings.Residency, settings.NetworkResidency} {
		if _, err := sidecarModelResidencyOf(raw); err != nil {
			return err
		}
	}
	switch settings.McpReadRule {
	case "":
		return nil
	case sidecar.ComputeModelRuleFloor, sidecar.ComputeModelRuleTier, sidecarModelRuleTeeOnly:
		if !settings.Unreadable && (sidecarModelNotPrivateOff(settings) || settings.McpReadRule == sidecar.ComputeModelRuleFloor) {
			return nil
		}
	}
	return errSidecarModelRules
}

// -- where models may run (DESIGN-UI T62)

// Where models may run (SidecarModelResidency.Rule). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarModelResidencyAnywhere = "anywhere"
	// only on machines a named company holds
	SidecarModelResidencyCustodian = "custodian"
	// only, or never, in the places
	SidecarModelResidencyAllow = "allow"
	SidecarModelResidencyDeny  = "deny"

	// the one place that is no country
	SidecarModelPlaceEurope = "EU/EEA"
)

// A rule of where models may run. Immutable.
type sidecarModelResidency struct {
	rule string
	// sorted, and none for a rule without places
	places []string
}

// Reads a rule as the settings write it, "" for anywhere. The core checks it,
// and puts its places in order.
func sidecarModelResidencyOf(raw json.RawMessage) (*sidecarModelResidency, error) {
	if len(raw) == 0 {
		return &sidecarModelResidency{rule: SidecarModelResidencyAnywhere}, nil
	}
	key := &sidecar.HarnessModelsKey{}
	if err := (&sidecar.InferModelsChange{Residency: raw}).Apply(key); err != nil {
		return nil, errSidecarModelRules
	}
	if key.Residency == "" {
		return &sidecarModelResidency{rule: SidecarModelResidencyAnywhere}, nil
	}
	places := map[string][]string{}
	if json.Unmarshal([]byte(key.Residency), &places) != nil {
		return &sidecarModelResidency{rule: SidecarModelResidencyCustodian}, nil
	}
	for _, rule := range []string{SidecarModelResidencyAllow, SidecarModelResidencyDeny} {
		if 0 < len(places[rule]) {
			return &sidecarModelResidency{rule: rule, places: places[rule]}, nil
		}
	}
	return nil, errSidecarModelRules
}

// Whether the rule has places to choose.
func (self *sidecarModelResidency) placed() bool {
	return self.rule == SidecarModelResidencyAllow || self.rule == SidecarModelResidencyDeny
}

// The rule as the settings write it, nil for one that can't be saved: no known
// rule, or one with places and none chosen. A rule that named a code from
// before keeps it until the person takes it off, so it is the core that says
// whether a place is one, and not the list to choose from.
func (self *sidecarModelResidency) json() json.RawMessage {
	var value any = self.rule
	switch {
	case self.placed():
		value = map[string][]string{self.rule: self.places}
	case self.rule != SidecarModelResidencyAnywhere && self.rule != SidecarModelResidencyCustodian:
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	if self.placed() {
		if _, err := sidecar.ParseComputeResidencyProjection(string(raw)); err != nil {
			return nil
		}
	}
	return raw
}

func (self *sidecarModelResidency) equal(other *sidecarModelResidency) bool {
	return self.rule == other.rule && (!self.placed() || slices.Equal(self.places, other.places))
}

// Every place the apps offer for a rule: EU/EEA, and the countries of today by
// their two letters. The apps have their names.
var sidecarModelPlaces = sync.OnceValue(func() []string {
	return append([]string{SidecarModelPlaceEurope}, sidecar.ComputeResidencyCountries()...)
})

// The places to choose from with these rules in force: all of the above, then
// the codes the rules name that are not among them ("SU"), so that a person sees
// them and can take them off.
func sidecarModelPlacesWith(residencies ...*sidecarModelResidency) []string {
	places := sidecarModelPlaces()
	for _, residency := range residencies {
		if residency == nil || !residency.placed() {
			continue
		}
		for _, place := range residency.places {
			if !slices.Contains(places, place) {
				// the list above is everyone's
				places = append(slices.Clip(places), place)
			}
		}
	}
	return places
}

// -- where a model's calls leave (DESIGN-UI T24)

// How a model's calls leave (SidecarModelExit.Kind).
const (
	// this device's own address, or its VPN's
	SidecarModelExitDevice = "device"
	// an exit URnetwork picks, in a country where one is chosen
	SidecarModelExitAuto = "auto"
	// an exit of the network, by its name
	SidecarModelExitNamed = "exit"
	// one of the person's enclaves, by its name
	SidecarModelExitEnclave = "enclave"
	// one this version does not know: shown as it is, and never chosen
	SidecarModelExitUnknown = "unknown"

	// the settings' name for every provider together
	sidecarModelEveryProvider = "default"
	// a plan whose calls only leave from the machine it runs on
	sidecarModelGooglePlan = "google"
)

// The kind and the country or name of an exit as the settings write it.
func sidecarModelExitOf(egress string) (kind string, target string) {
	kind, target, named := strings.Cut(egress, ":")
	switch {
	case !named && (kind == SidecarModelExitDevice || kind == SidecarModelExitAuto):
		return kind, ""
	case named && kind == SidecarModelExitAuto && len(target) == 2 && strings.Trim(target, "abcdefghijklmnopqrstuvwxyz") == "":
		return kind, target
	case named && (kind == SidecarModelExitNamed || kind == SidecarModelExitEnclave) &&
		target != "" && strings.TrimSpace(target) == target && !strings.ContainsAny(target, ":\n\r\t") &&
		(kind == SidecarModelExitEnclave || !strings.Contains(target, " ")):
		return kind, target
	}
	return SidecarModelExitUnknown, egress
}

// The exit a provider's calls take, "" for every provider's together, and
// whether the person chose it for that provider. plan is whether the calls use
// their own plan.
func sidecarModelExitFor(settings *sidecar.InferModelsSettings, provider string, plan bool) (egress string, own bool) {
	if provider == "" {
		provider = sidecarModelEveryProvider
	}
	key := &sidecar.HarnessModelsKey{Egress: settings.Egress}
	return string(key.ModelEgressFor(provider, plan)), settings.Egress[provider] != ""
}

// A provider whose models this device can call.
type sidecarModelExitProvider struct {
	provider string
	// every model of it is the person's own plan's, on their own provider key,
	// or in a TEE
	plan bool
	key  bool
	tee  bool
}

// The providers of the catalog that are not this device, in its order.
func sidecarModelExitProvidersOf(entries []*sidecar.InferModelsEntry) []*sidecarModelExitProvider {
	providers := []*sidecarModelExitProvider{}
	byName := map[string]*sidecarModelExitProvider{}
	for _, entry := range entries {
		if entry.Kind == sidecar.InferCatalogKindLocal || entry.Provider == "" || entry.Provider == sidecarModelEveryProvider {
			continue
		}
		provider := byName[entry.Provider]
		if provider == nil {
			provider = &sidecarModelExitProvider{provider: entry.Provider, plan: true, key: true, tee: true}
			byName[entry.Provider] = provider
			providers = append(providers, provider)
		}
		provider.plan = provider.plan && entry.Kind == sidecar.InferCatalogKindPlan
		provider.key = provider.key && entry.Kind == sidecar.InferCatalogKindKey
		provider.tee = provider.tee && entry.Kind == sidecar.InferCatalogKindTee
	}
	return providers
}
