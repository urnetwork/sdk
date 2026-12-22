//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

package sdk

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// NewSidecarLocalWithMailSettingsForTest opens a native app whose mail runs on the settings mail answers, such as a
// receiver over the test's own DNS: a test binary refuses the public resolvers an app's receiver takes by itself.
func NewSidecarLocalWithMailSettingsForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, adjust func(*sidecar.SidecarSettings),
	mail func() (*sidecar.MailSettings, error)) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithMailSettingsForTest runs only in a test binary")
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings, &sidecarLocalOptions{
			adjustCoreSettings: adjust,
			componentFactories: map[string]sidecarComponentFactory{
				SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
					mailSettings, err := mail()
					if err != nil {
						return nil, err
					}
					client, err := local.MailWith(mailSettings)
					if err != nil {
						// as newSidecarMailComponent: built once the app is enrolled or its store opens
						return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
					}
					return client, nil
				},
			},
		})
	})
}
