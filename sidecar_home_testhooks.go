//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

// What a hosted test of a home's devices (HOME-9 to HOME-11) gives its apps before they open: a mail component on the
// test world's resolver, and a VPN device whose forwarding is released.
package sdk

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// NewSidecarLocalWithMailSettingsForTest opens a native app whose core settings adjust changes and whose mail component
// runs on the settings mail answers for the enrolled core, which a hosted test needs to name its own resolver. Its app
// asks for its mail before anything else of it does: the core keeps the first settings its mail was opened with.
func NewSidecarLocalWithMailSettingsForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, adjust func(*sidecar.SidecarSettings),
	mail func(core *sidecar.Sidecar) (*sidecar.MailSettings, error)) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithMailSettingsForTest runs only in a test binary")
	}
	open := func(_ context.Context, local *sidecar.Sidecar, _ *SidecarSettings) (sidecar.SidecarComponent, error) {
		if local.Identity() == nil {
			return nil, errSidecarComponentNotEnrolled
		}
		mailSettings, err := mail(local)
		if err != nil {
			return nil, err
		}
		client, err := local.MailWith(mailSettings)
		if err != nil {
			// the keychain at a restart: it waits, as the app's own mail does
			return nil, fmt.Errorf("%w: %w", errSidecarComponentNotEnrolled, err)
		}
		return client, nil
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings,
			&sidecarLocalOptions{adjustCoreSettings: adjust, componentFactories: map[string]sidecarComponentFactory{SidecarComponentMail: open}})
	})
}

// EnableForwardingForTest opens the release gate of a device's forwarding, which a hosted test runs before a release does.
func EnableForwardingForTest(t testing.TB, settings *DeviceLocalSettings) {
	t.Helper()
	if !testing.Testing() {
		panic("EnableForwardingForTest runs only in a test binary")
	}
	settings.setBridgeReleaseGates(true, false, false)
}
