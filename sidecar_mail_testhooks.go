//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

package sdk

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// NewSidecarLocalWithMailForTest opens a native app whose mail component runs on mail, as a host that receives mail for its
// network sets it.
func NewSidecarLocalWithMailForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, mail *sidecar.MailSettings) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithMailForTest runs only in a test binary")
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings, &sidecarLocalOptions{
			componentFactories: map[string]sidecarComponentFactory{
				SidecarComponentMail: func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
					// the first call makes the client on mail, and the app's own then answers it
					if _, err := local.MailWith(mail); err != nil {
						return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
					}
					return newSidecarMailComponent(ctx, local, settings)
				},
			},
		})
	})
}
