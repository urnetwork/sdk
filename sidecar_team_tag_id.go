//go:build !ios_extension

package sdk

import (
	"github.com/urnetwork/connect"
)

// Whether tag is an opaque tag id. POST /network/auth-keys is sent its 32 digits (idDigitsOf). In every build, ur.io's page
// program too.
func sidecarTeamTagIdValid(tag string) bool {
	_, err := connect.ParseId(tag)
	return err == nil
}
