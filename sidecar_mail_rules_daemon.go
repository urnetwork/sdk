//go:build !ios_extension && !js

package sdk

// sidecar_mail_rules_daemon.go -- mail's rules turned on through ur daemon
// (sidecar_mail_rules.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

var _ sidecarMailRulesBackend = (*sidecarMailRemoteBackend)(nil)

// See sidecarMailRulesBackend: the person's act in the app, so the call is a
// confirmed one. An absent reply never confirms it.
func (self *sidecarMailRemoteBackend) turnOnMailRules(ctx context.Context) error {
	status := &sidecar.AuthFeatureStatus{}
	params := &sidecarControlAdminSettingsParams{Network: self.network(), Feature: sidecar.AuthFeatureMailRules.String()}
	if err := self.remote.call(ctx, sidecarControlMethodAdminSettingsFeature, params, true, status); err != nil {
		return sidecarMailRemoteErr(err, "turn mail's rules on through its daemon")
	}
	if status.Name == "" {
		return errSidecarMailReadEmpty
	}
	return nil
}
