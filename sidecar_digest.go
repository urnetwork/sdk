//go:build !ios_extension

package sdk

// sidecar_digest.go -- the id of what a person saw. A press hands it back, so a
// yes is only for what was on the screen.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

func sidecarDigestOf(parts ...any) string {
	digest := sha256.New()
	for _, part := range parts {
		// %#v quotes a text, so no two lists of parts are written alike
		fmt.Fprintf(digest, "%#v\n", part)
	}
	return hex.EncodeToString(digest.Sum(nil)[:16])
}
