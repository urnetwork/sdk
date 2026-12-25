//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// Hosted Go tests can configure their own core before the SDK starts it.
package sdk

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// NewSidecarLocalWithCoreSettingsForTest opens a native app over adjusted core settings.
func NewSidecarLocalWithCoreSettingsForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, adjust func(*sidecar.SidecarSettings)) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithCoreSettingsForTest runs only in a test binary")
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings,
			&sidecarLocalOptions{adjustCoreSettings: adjust})
	})
}

// NewSidecarLocalWithMailForTest opens a native app whose mail runs with the settings that mail makes. A test binary asks no
// public resolver, so a test whose app sends or receives internet mail names its own there.
func NewSidecarLocalWithMailForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, mail func() *sidecar.MailSettings) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithMailForTest runs only in a test binary")
	}
	component := func(ctx context.Context, local *sidecar.Sidecar, settings *SidecarSettings) (sidecar.SidecarComponent, error) {
		if _, err := local.MailWith(mail()); err != nil {
			return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
		}
		return newSidecarMailComponent(ctx, local, settings)
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings,
			&sidecarLocalOptions{componentFactories: map[string]sidecarComponentFactory{SidecarComponentMail: component}})
	})
}

// NewSidecarLocalWithSearchWindowObserverForTest reports the real time used to set each SDK background window's deadline.
// The caller owns starts and keeps it open. A ready receiver or buffer gets the sample without delaying the SDK.
func NewSidecarLocalWithSearchWindowObserverForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, starts chan<- time.Time) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithSearchWindowObserverForTest runs only in a test binary")
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings,
			&sidecarLocalOptions{searchNow: func() time.Time {
				at := time.Now()
				select {
				case starts <- at:
				default:
				}
				return at
			}})
	})
}

// NewSidecarEvsForTest gives a hosted test the same app wrapper and client backend as GetEvs.
// The caller owns the native client. The wrapper closes before the test releases that client.
func NewSidecarEvsForTest(t testing.TB, client *sidecar.EvsClient) *SidecarEvs {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarEvsForTest runs only in a test binary")
	}
	evs := newSidecarEvs(t.Context(), &sidecarEvsClientBackend{client: client}, defaultSidecarEvsSettings())
	t.Cleanup(evs.close)
	return evs
}
