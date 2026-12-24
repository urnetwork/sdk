//go:build !ios_extension

package sdk

// sidecar_model_names.go -- a model's name as every screen shows it, made from
// the catalog's own name for it: "chutes-qwen3.8-27b-tee-high" is "Qwen3.8 27B"
// (DESIGN-UI T1, T4, T49, T69). A pill, a bar or a sentence says it alone. A
// list of models has the full names under it, and the model's page has each to
// copy (Q-UI-11).

import (
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The model lines by the first word of their names, as their makers write them.
// Whoever adds a model of a new line to the core's catalog adds its line here,
// with a case in TestSidecarModelShownNames. Without it nothing is wrong or
// lost: the title is the catalog's own name after the provider, as it is there.
var sidecarModelLines = map[string]string{
	"claude": "Claude", "deepseek": "DeepSeek", "devstral": "Devstral", "gemini": "Gemini", "gemma": "Gemma", "glm": "GLM", "gpt": "GPT",
	"grok": "grok", "kimi": "Kimi", "llama": "Llama", "minimax": "MiniMax", "mistral": "Mistral", "nemotron": "Nemotron", "qwen": "Qwen",
}

// Words that no rule about their form gets right.
var sidecarModelWords = map[string]string{"mini": "mini", "nano": "nano", "it": "IT", "vl": "VL", "moe": "MoE"}

var (
	sidecarModelLineVersion = &lazyRegexp{expression: `^([a-z]+)([0-9][0-9.]*)$`}
	sidecarModelVersion     = &lazyRegexp{expression: `^[0-9][0-9.]*[a-z]?$`}
	// 27b, a3b, e4b, v4.1, k3
	sidecarModelSize      = &lazyRegexp{expression: `^([0-9][0-9.]*[bmt]|[ae][0-9]+b|[a-z][0-9][0-9.]*)$`}
	sidecarModelClaudeOne = &lazyRegexp{expression: `^claude-([a-z]+)-([0-9]+)(?:-([0-9]{1,2}))?(?:-[0-9]{8})?$`}
)

// The model's name without its provider, its effort and where it runs, which a
// row says beside it. name is one of the model's catalog names, "" for the
// entry's own; entry is nil where only the name is known. A name of an unknown
// form comes back as it is, and only no name gives none.
func sidecarModelShownName(entry *sidecar.InferModelsEntry, name string) string {
	if entry != nil && entry.Attached != nil {
		return sidecarShownText(entry.Attached.Model)
	}
	provider := ""
	if entry != nil {
		provider = entry.Provider
		if name == "" {
			name = entry.Name
		}
		if entry.Alias != "" && (name == entry.Name || slices.Contains(entry.Names, name)) {
			name = entry.Alias
		}
	}
	return sidecarModelNameOf(provider, sidecarShownText(name))
}

// The lines under a row's title: the catalog's name of each model it stands for,
// whole and in the order that they run. There are none for a single model whose
// title says the same.
func sidecarModelFullNames(title string, names ...string) *StringList {
	fullNames := NewStringList()
	for _, name := range names {
		if full := sidecarShownText(name); full != "" && (1 < len(names) || full != title) {
			fullNames.Add(full)
		}
	}
	return fullNames
}

func sidecarModelNameOf(provider string, name string) string {
	model := name
	if provider != "" {
		model = strings.TrimPrefix(model, provider+"-")
	}
	bare, _ := sidecarModelBase(strings.ToLower(model[strings.LastIndexByte(model, '/')+1:]))
	words := strings.Split(bare, "-")
	line, version := sidecarModelLine(words[0])
	if provider == "" && 1 < len(words) && (line == "" || words[0] == words[1]) {
		// one word before the line is its provider's, which grok's has the name of
		if line, version = sidecarModelLine(words[1]); line != "" {
			words = words[1:]
		}
	}
	if line == "" {
		return model
	}
	base, rest := strings.Join(words, "-"), words[1:]
	switch line {
	case "Claude":
		one := sidecarModelClaudeOne.FindStringSubmatch(base)
		if one == nil {
			return model
		}
		if one[3] != "" {
			one[2] += "." + one[3]
		}
		return sidecarModelWord(one[1]) + " " + one[2]
	case "grok":
		return base
	case "GPT", "GLM":
		if len(rest) == 0 || !sidecarModelVersion.MatchString(rest[0]) {
			return base
		}
		line, rest = line+"-"+rest[0], rest[1:]
	}
	shown := []string{line + version}
	for _, word := range rest {
		shown = append(shown, sidecarModelWord(word))
	}
	return strings.Join(shown, " ")
}

// The model line of a word such as "gemma" or "qwen3.8", with the version that
// is written onto it, or "" for none.
func sidecarModelLine(word string) (string, string) {
	if parts := sidecarModelLineVersion.FindStringSubmatch(word); parts != nil {
		return sidecarModelLines[parts[1]], parts[2]
	}
	return sidecarModelLines[word], ""
}

// A name without the effort it runs at and the enclave it runs in, and that
// effort, "" for none. Qwen4 Max is a model, and no effort of Qwen4.
func sidecarModelBase(model string) (string, string) {
	for _, effort := range []sidecar.InferEffort{
		sidecar.InferEffortOff, sidecar.InferEffortMinimal, sidecar.InferEffortLow, sidecar.InferEffortMedium, sidecar.InferEffortHigh,
		sidecar.InferEffortXhigh, sidecar.InferEffortMax,
	} {
		base, found := strings.CutSuffix(model, "-"+string(effort))
		if !found {
			continue
		}
		line, version := sidecarModelLine(base[strings.LastIndexByte(base, '-')+1:])
		if effort == sidecar.InferEffortMax && line == "Qwen" && version != "" {
			break
		}
		return strings.TrimSuffix(base, "-tee"), string(effort)
	}
	return strings.TrimSuffix(model, "-tee"), ""
}

func sidecarModelWord(word string) string {
	if shown, found := sidecarModelWords[word]; found {
		return shown
	}
	if sidecarModelSize.MatchString(word) {
		return strings.ToUpper(word)
	}
	if word == "" || word[0] < 'a' || 'z' < word[0] {
		return word
	}
	return strings.ToUpper(word[:1]) + word[1:]
}
