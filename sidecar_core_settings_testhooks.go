//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// Hosted Go tests can configure their own core before the SDK starts it.
package sdk

import (
	"context"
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
