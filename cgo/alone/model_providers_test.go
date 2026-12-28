//go:build sidecar_alone

package alone

// model_providers_test.go -- steps of the journeys in journey_model_providers_test.go that need more than a journey may import.

import (
	"net/url"
	"testing"
)

// The company says of the talk's next call that it wrote far more than it was asked for.
func (self *World) overcharge(t *testing.T, talk string) {
	t.Helper()
	self.ask(t, "/direct/overcharge", url.Values{"talk": {talk}})
}
