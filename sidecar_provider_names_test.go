//go:build !ios_extension

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// A company is named as it names itself, and one the app doesn't know as its
// slug.
func TestSidecarModelProviderNames(t *testing.T) {
	for provider, name := range map[string]string{"saygm": "SayGM", "chatgpt": "ChatGPT", "cathedral": "Cathedral", "hippius": "Hippius", "tee-a": "tee-a", "": ""} {
		connect.AssertEqual(t, sidecarModelProviderName(provider), name)
	}
}
