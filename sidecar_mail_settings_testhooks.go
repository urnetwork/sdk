//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// A hosted Go test runs an app's own mail component on settings the test makes: a DNS resolver that knows the test's
// domains, and the wait its receiver's key needs.
package sdk

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// NewSidecarLocalWithMailSettingsForTest opens a native app over adjusted core settings, nil for none, whose mail runs
// with mailSettings' answer. The app attaches and binds that mail as it does its own, and again each time it is opened.
func NewSidecarLocalWithMailSettingsForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, adjust func(*sidecar.SidecarSettings),
	mailSettings func() (*sidecar.MailSettings, error)) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithMailSettingsForTest runs only in a test binary")
	}
	mail := func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
		clientSettings, err := mailSettings()
		if err != nil {
			return nil, err
		}
		client, err := local.MailWith(clientSettings)
		if err != nil {
			// no network or identity yet, as newSidecarMailComponent has it
			return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
		}
		return client, nil
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings, &sidecarLocalOptions{
			adjustCoreSettings: adjust, componentFactories: map[string]sidecarComponentFactory{SidecarComponentMail: mail},
		})
	})
}
