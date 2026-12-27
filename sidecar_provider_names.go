//go:build !ios_extension

package sdk

// sidecar_provider_names.go -- a seller of models or machines, or a plan's
// company, as the screens name it.

// The company's own name for a provider's slug, or the slug as written.
func sidecarModelProviderName(provider string) string {
	switch provider {
	case "chatgpt":
		return "ChatGPT"
	case "grok":
		return "Grok"
	case "google":
		return "Google AI"
	case "chutes":
		return "Chutes"
	case "saygm":
		return "SayGM"
	case "engy":
		return "Engy"
	case "cathedral":
		return "Cathedral"
	case "hippius":
		return "Hippius"
	case "lium":
		return "Lium"
	case "brave":
		return "Brave"
	case "parallel":
		return "Parallel"
	}
	return provider
}
