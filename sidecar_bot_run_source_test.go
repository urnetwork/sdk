//go:build !ios_extension && !js

package sdk

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func testCoreModels(change func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing)) *sidecarBotRunModels {
	settings := &sidecar.InferModelsSettings{Default: "engy-glm-5.2-off", Picks: map[string]string{"chat": "qwen-4b"}}
	listing := &sidecar.InferModelsListing{
		Recommended: "qwen-4b-q4",
		Entries: []*sidecar.InferModelsEntry{
			{Name: "qwen-4b", Names: []string{"qwen-4b", "qwen-4b-q4"}, Kind: sidecar.InferCatalogKindLocal, Label: sidecar.ComputeLabelLocal, Signed: true, Local: &sidecar.InferModelsLocal{State: sidecar.InferPullFileWhole}},
			{Name: "engy-glm-5.2-off", Names: []string{"engy-glm-5.2-off", "engy-glm-5.2-high"}, Alias: "engy-glm-5.2", Provider: "engy", Label: sidecar.ComputeLabelNone, Efforts: []sidecar.InferEffort{"off", "high"}},
			{Name: "tinfoil-gpt-oss-high", Names: []string{"tinfoil-gpt-oss-high"}, Provider: "tinfoil", Label: sidecar.ComputeLabelA2},
			{Name: "trusted-high", Names: []string{"trusted-high"}, Provider: "trusted", Label: sidecar.ComputeLabelAp},
			{Name: "harness/claude/opus", Provider: "harness:claude", Kind: sidecar.InferCatalogKindAttached, Label: sidecar.ComputeLabelNone},
			nil,
		},
	}
	if change != nil {
		change(settings, listing)
	}
	return sidecarBotRunModelsOf(settings, listing)
}

func testBotUsable(models *sidecarBotRunModels) string {
	usable := ""
	for _, entry := range models.entries {
		if entry.usable {
			usable += entry.name + " "
		}
	}
	return usable
}

// The person's own rules hold at once, whatever the last listing said a model could do.
func TestSidecarBotRunModelsOfTheCore(t *testing.T) {
	models := testCoreModels(nil)
	if usable := testBotUsable(models); usable != "qwen-4b engy-glm-5.2-off tinfoil-gpt-oss-high trusted-high harness/claude/opus " {
		t.Fatalf("%q can be used", usable)
	}
	if models.recommended != "qwen-4b" || models.localOffer() != "qwen-4b" || !models.entry("harness/claude/opus").attached || models.unreadable {
		t.Fatalf("they are %+v", *models)
	}
	for name, seen := range map[string]string{
		"qwen-4b-q4": SidecarBotModelSeenDevice, "engy-glm-5.2": SidecarBotModelSeenProvider, "tinfoil-gpt-oss-high": SidecarBotModelSeenTee, "trusted-high": SidecarBotModelSeenTrusted,
	} {
		if entry := models.entry(name); entry == nil || entry.seen != seen {
			t.Fatalf("%q is seen by %+v", name, entry)
		}
	}
	models = testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		settings.Tiers = []sidecar.ModelTier{sidecar.ModelTierEnterprise, sidecar.ModelTierLight}
	})
	if usable := testBotUsable(models); usable != "qwen-4b tinfoil-gpt-oss-high trusted-high harness/claude/opus " || !models.tierOff || models.teamTierOff {
		t.Fatalf("in a TEE alone %q can be used", usable)
	}
	models = testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		settings.Allow = []string{"engy-*"}
		listing.Entries[4].RefusedBy = sidecar.ComputeModelRuleFloor
	})
	if usable := testBotUsable(models); usable != "engy-glm-5.2-off " || models.entry("harness/claude/opus").refused != SidecarBotHoldTeam || models.localOffer() != "" {
		t.Fatalf("with a list %q can be used", usable)
	}
	models = testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		settings.McpReadRule = "a new rule"
	})
	if usable := testBotUsable(models); usable != "" || !models.unreadable {
		t.Fatalf("under a rule that is not known %q can be used", usable)
	}
	models = testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		listing.Entries[0].Local.State = sidecar.InferPullFilePart
	})
	if models.localOffer() != "" {
		t.Fatal("a file that is not whole is offered")
	}
}

func TestSidecarBotRunFirstPassIsTheCardsOwn(t *testing.T) {
	at := time.Date(2026, 4, 1, 17, 0, 0, 0, time.UTC)
	runId := sidecar.Id{15: 1}
	cardOf := func(change func(card *sidecar.HarnessRunCard)) *sidecar.HarnessRunCard {
		card := &sidecar.HarnessRunCard{
			Clock:   sidecar.HarnessDeadline{Run: runId, FirstReady: at},
			Results: []sidecar.HarnessPassResult{{Stage: "delivered", Checks: "passed", Notice: true, At: at}, {Index: 1, Stage: "failed"}},
		}
		change(card)
		return card
	}
	if !sidecarBotFirstPassReady(cardOf(func(card *sidecar.HarnessRunCard) {}), runId.String()) {
		t.Fatal("a first result that is ready is not told")
	}
	for name, change := range map[string]func(card *sidecar.HarnessRunCard){
		"another run":      func(card *sidecar.HarnessRunCard) { card.Clock.Run = sidecar.Id{15: 2} },
		"reviewed":         func(card *sidecar.HarnessRunCard) { card.Reviewed = true },
		"not ready":        func(card *sidecar.HarnessRunCard) { card.Clock.FirstReady = time.Time{} },
		"checks failed":    func(card *sidecar.HarnessRunCard) { card.Results[0].Checks = "failed" },
		"not to be told":   func(card *sidecar.HarnessRunCard) { card.Results[0].Notice = false },
		"another delivery": func(card *sidecar.HarnessRunCard) { card.Results[0].At = at.Add(time.Second) },
		"two of them":      func(card *sidecar.HarnessRunCard) { card.Results[1].Index = 0 },
	} {
		if sidecarBotFirstPassReady(cardOf(change), runId.String()) {
			t.Fatalf("%s is told", name)
		}
	}
}

// A long message doesn't go out a second time for its name, and no letter of it is cut in two.
func TestSidecarBotRunFirstWords(t *testing.T) {
	long := strings.Repeat("\u00fc", sidecarBotFirstWordsRunes)
	for text, want := range map[string]string{"": "", "Fix the login": "Fix the login", long: long, long + "x": long} {
		if words := sidecarBotFirstWords(text); words != want {
			t.Errorf("%d bytes have the first words %q", len(text), words)
		}
	}
}

// Only what the daemon answered, or what never left for it, is known not to have been taken.
func TestSidecarBotRunAnAnswerThatIsLostIsUnsure(t *testing.T) {
	remote, local := &SidecarHarness{}, &SidecarHarness{harness: &sidecar.Harness{}}
	lost := errors.Join(errSidecarRemoteOffline, errors.New("the connection closed"))
	notSent := errors.Join(errSidecarRemoteNotSent, errors.New("no socket"))
	refused := &sidecarControlError{Message: "no credit"}
	for _, given := range []struct {
		harness *SidecarHarness
		err     error
		want    error
	}{
		{remote, nil, nil}, {remote, lost, errSidecarBotRunUnsure}, {remote, notSent, notSent}, {remote, refused, refused}, {local, lost, lost},
		{remote, errSidecarHarnessAgent, errSidecarHarnessAgent},
	} {
		if err := sidecarBotWriteError(given.harness, given.err); err != given.want {
			t.Fatalf("%v is %v", given.err, err)
		}
	}
	if !sidecarIsOffline(notSent) {
		t.Fatal("a call that never left is not offline")
	}
}

func TestSidecarBotRunACostThatCannotBeIsNotShown(t *testing.T) {
	cost := &sidecar.HarnessModelSwitchCost{From: "a", To: "b", ContextTokens: 5, CachedPercent: 100, WriteNanoUsd: 3, ReadNanoUsd: 2}
	if shown, err := sidecarBotSwitchOf(cost); err != nil || *shown != (sidecarBotRunSwitch{fromModel: "a", toModel: "b", contextTokens: 5, cachedPercent: 100, writeNanoUsd: 3, readNanoUsd: 2}) {
		t.Fatalf("it is %+v, %v", shown, err)
	}
	cost.CachedPercent = 101
	if shown, err := sidecarBotSwitchOf(cost); err == nil {
		t.Fatalf("it is %+v", *shown)
	}
	cost.CachedPercent, cost.WriteNanoUsd = 0, 1<<63
	if shown, err := sidecarBotSwitchOf(cost); err == nil {
		t.Fatalf("it is %+v", *shown)
	}
}

// Stop is no end of the cost for a private model that URnetwork sells, and for it alone (decision 1283).
func TestSidecarBotRunStopIsChargedForAPrivateModelOfOurs(t *testing.T) {
	models := testCoreModels(func(settings *sidecar.InferModelsSettings, listing *sidecar.InferModelsListing) {
		listing.Entries = append(listing.Entries,
			&sidecar.InferModelsEntry{Name: "sold-tee", Names: []string{"sold-tee"}, Provider: "chutes", Kind: sidecar.InferCatalogKindTee, Label: sidecar.ComputeLabelA1, Signed: true},
			&sidecar.InferModelsEntry{Name: "sold-direct", Names: []string{"sold-direct"}, Provider: "engy", Kind: sidecar.InferCatalogKindDirect, Label: sidecar.ComputeLabelNone, Signed: true},
			&sidecar.InferModelsEntry{Name: "own-key", Names: []string{"own-key"}, Provider: "engy", Kind: sidecar.InferCatalogKindKey, Label: sidecar.ComputeLabelNone},
		)
	})
	for name, charged := range map[string]bool{"sold-tee": true, "sold-direct": false, "own-key": false, "qwen-4b": false, "harness/claude/opus": false, "gone": false} {
		state := &sidecarBotRunState{models: models, agentId: "agent", session: &sidecarBotRunAgent{agentId: "agent", runId: "run", model: name}}
		if shown := state.shownModel(); shown == nil || shown.StopCharged != charged {
			t.Errorf("%s: %+v", name, shown)
		}
	}
}
