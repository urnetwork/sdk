//go:build !ios_extension

package sdk

// sidecar_team_invite_text.go -- an invitation as a person pastes it: alone, as a
// link, or in the message it came in. Joining reads it, and so does the device that
// asks to be let in.

import (
	"encoding/base32"
	"strings"
)

// An invitation's form, which sidecar's config_invite.go describes. The bearer is
// before a "#" and all that the server is given: what follows is for the
// invited device alone.
const (
	sidecarTeamInvitePrefix          = "ur-invite-"
	sidecarTeamInviteIdByteCount     = 16
	sidecarTeamInviteSecretByteCount = 32
	// more than any message that has an invitation
	sidecarTeamInviteTextByteCount = 16 * 1024
)

var sidecarTeamInviteEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// The bearer of the invitation in text, "" for text that has none.
func sidecarTeamInviteOf(text string) string {
	i := strings.Index(text, sidecarTeamInvitePrefix)
	if i < 0 || sidecarTeamInviteTextByteCount < len(text) {
		return ""
	}
	rest := text[i+len(sidecarTeamInvitePrefix):]
	if end := strings.IndexFunc(rest, func(r rune) bool { return !('a' <= r && r <= 'z' || '2' <= r && r <= '7' || r == '-') }); 0 <= end {
		rest = rest[:end]
	}
	idText, secretText, _ := strings.Cut(rest, "-")
	if !sidecarTeamInvitePart(idText, sidecarTeamInviteIdByteCount) || !sidecarTeamInvitePart(secretText, sidecarTeamInviteSecretByteCount) {
		return ""
	}
	return sidecarTeamInvitePrefix + idText + "-" + secretText
}

// Whether text is byteCount bytes as an invitation writes them.
func sidecarTeamInvitePart(text string, byteCount int) bool {
	value, err := sidecarTeamInviteEncoding.DecodeString(text)
	defer clear(value)
	return err == nil && len(value) == byteCount && sidecarTeamInviteEncoding.EncodeToString(value) == text
}

// The invitation in text with its last part, which is not checked: what this
// device takes a "#" to separate, a link may write as "%23". "" for text without.
func sidecarTeamWholeInviteOf(text string) string {
	bearer := sidecarTeamInviteOf(text)
	if bearer == "" {
		return ""
	}
	_, rest, _ := strings.Cut(text, bearer)
	fragment, ok := strings.CutPrefix(rest, "#")
	if !ok {
		if fragment, ok = strings.CutPrefix(rest, "%23"); !ok {
			return ""
		}
	}
	if end := strings.IndexFunc(fragment, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_')
	}); 0 <= end {
		fragment = fragment[:end]
	}
	return bearer + "#" + fragment
}
