//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// One model has one name on every screen, whatever provider, effort or enclave
// its catalog name says.
func TestSidecarModelShownNames(t *testing.T) {
	for name, shown := range map[string]string{
		"":                               "",
		"chutes-qwen3.8-27b-tee-high":    "Qwen3.8 27B",
		"Qwen/Qwen3.5-397B-TEE":          "Qwen3.5 397B",
		"qwen4-35b-a3b-tee":              "Qwen4 35B A3B",
		"qwen4-max":                      "Qwen4 Max",
		"chutes-qwen4-max-high":          "Qwen4 Max",
		"local-gemma-4-e4b-off":          "Gemma 4 E4B",
		"gemma-4-31b":                    "Gemma 4 31B",
		"local-gemma":                    "Gemma",
		"engy-glm-5.2-xhigh":             "GLM-5.2",
		"glm-5.2-max":                    "GLM-5.2",
		"glm-5.3-flash-tee":              "GLM-5.3 Flash",
		"saygm-deepseek-v4.1-flash-1214": "DeepSeek V4.1 Flash 1214",
		"chutes-kimi-k3-tee-high":        "Kimi K3",
		"minimax-m2.5":                   "MiniMax M2.5",
		"chatgpt-gpt-6.2-sol-high":       "GPT-6.2 Sol",
		"gpt-4o-mini":                    "GPT-4o mini",
		"tinfoil-gpt-oss-120b-high":      "gpt-oss-120b",
		"grok-4.7":                       "grok-4.7",
		"grok-grok-4.7-high":             "grok-4.7",
		"google-gemini-4-carbon":         "Gemini 4 Carbon",
		"harness/claude/claude-opus-5-5": "Opus 5.5",
		"claude-haiku-4-5-20251001":      "Haiku 4.5",
		"claude-3-5-sonnet":              "claude-3-5-sonnet",
		"parallel-search":                "parallel-search",
		"local":                          "local",
		"some-house-model-7b-high":       "some-house-model-7b-high",
		"qwen3.8-27b\u202e":              "Qwen3.8 27B",
		"-":                              "-",
		"chutes--":                       "chutes--",
	} {
		connect.AssertEqual(t, sidecarModelShownName(nil, name), shown)
	}
}

// An entry says which part of a name is its provider, so a model of no known
// line keeps only its own part.
func TestSidecarModelShownNameOfAnEntry(t *testing.T) {
	entry := &sidecar.InferModelsEntry{
		Name: "saygm-house-7b-tee-high", Names: []string{"saygm-house-7b-tee-high", "saygm-house-7b-tee-low"}, Alias: "saygm-house-7b-tee", Provider: "saygm",
	}
	for _, name := range []string{"", entry.Name, "saygm-house-7b-tee-low", entry.Alias} {
		connect.AssertEqual(t, sidecarModelShownName(entry, name), "house-7b-tee")
	}
	entry = &sidecar.InferModelsEntry{Name: "engy-qwen4-max-max", Names: []string{"engy-qwen4-max-max"}, Alias: "engy-qwen4-max", Provider: "engy"}
	connect.AssertEqual(t, sidecarModelShownName(entry, ""), "Qwen4 Max")
	entry = &sidecar.InferModelsEntry{Name: "harness/claude/claude-opus-5-5", Attached: &sidecar.AttachedModelChoice{Model: "Opus 5.5"}}
	connect.AssertEqual(t, sidecarModelShownName(entry, ""), "Opus 5.5")
}

// The browser extension's program links no core, so the names' efforts are written twice.
func TestSidecarModelEffortsAreTheCores(t *testing.T) {
	efforts := []string{}
	for _, effort := range []sidecar.InferEffort{
		sidecar.InferEffortOff, sidecar.InferEffortMinimal, sidecar.InferEffortLow, sidecar.InferEffortMedium, sidecar.InferEffortHigh,
		sidecar.InferEffortXhigh, sidecar.InferEffortMax,
	} {
		efforts = append(efforts, string(effort))
	}
	connect.AssertEqual(t, sidecarModelEfforts, efforts)
	connect.AssertEqual(t, sidecarModelEffortMax, string(sidecar.InferEffortMax))
}
