//go:build !ios_extension

package sdk

import (
	"encoding/hex"
	"strings"

	"github.com/urnetwork/connect"
)

// Whether tag is an opaque tag id: 32 lowercase hex characters, as POST /network/auth-keys takes them. In every build, ur.io's
// page program too.
func sidecarTeamTagIdValid(tag string) bool {
	decoded, err := hex.DecodeString(tag)
	return err == nil && len(decoded) == len(connect.Id{}) && tag == strings.ToLower(tag)
}
