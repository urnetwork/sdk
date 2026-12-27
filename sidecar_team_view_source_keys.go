//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_view_source_keys.go -- the keys a Team signs in to its provider
// with, as the settings read them and as the sign-in page changes them
// (sidecar_team_sign_in_keys.go).

import (
	"context"
	"strings"
)

// Takes the keys of the settings read; false for an incomplete one.
func (self *sidecarTeamIdp) readKeys(keys []*sidecarTeamIdpKey, keyUrl string) bool {
	seen := map[[16]byte]bool{}
	for _, key := range keys {
		if key == nil || !teamReadId(key.KeyId) || seen[key.KeyId.id] || key.Pem == "" || key.CreateTime == nil {
			return false
		}
		seen[key.KeyId.id] = true
	}
	if 0 < len(keys) && !strings.HasPrefix(keyUrl, "https://") {
		return false
	}
	self.Keys, self.KeyUrl = keys, keyUrl
	return true
}

// See sidecarTeamKeyChanger.
func (self *sidecarTeamCoreSource) makeKey(ctx context.Context, next bool) error {
	if err := self.bound(); err != nil {
		return err
	}
	return sidecarTeamWriteError(self.call(self.team.MakeIdpKey, &struct {
		Next bool `json:"next"`
	}{Next: next}, &sidecarTeamIdpChangeAnswer{}))
}

// See sidecarTeamKeyChanger.
func (self *sidecarTeamCoreSource) useKey(ctx context.Context, keyId string) error {
	if err := self.bound(); err != nil {
		return err
	}
	return sidecarTeamWriteError(self.call(self.team.UseIdpKey, &struct {
		KeyId string `json:"key_id"`
	}{KeyId: keyId}, &sidecarTeamIdpChangeAnswer{}))
}
