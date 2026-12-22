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

// NewSidecarModelsForTest gives a hosted test the Settings > Models an app reads over a core it runs itself, as the
// phones do. The caller owns the core, which outlives the test's use of the accessor.
func NewSidecarModelsForTest(t testing.TB, core *sidecar.Sidecar) *SidecarModels {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarModelsForTest runs only in a test binary")
	}
	models := newSidecarModels(&sidecarComputeArgs{ctx: t.Context(), local: core})
	t.Cleanup(models.close)
	return models
}

// NewSidecarRedactionsForTest gives a hosted test the redactions an app lists and decides over a core it runs itself,
// as the phones do. The caller owns the core, which outlives the test's use of the accessor.
func NewSidecarRedactionsForTest(t testing.TB, core *sidecar.Sidecar) *SidecarRedactions {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarRedactionsForTest runs only in a test binary")
	}
	redactions := newSidecarRedactions(&sidecarComputeArgs{ctx: t.Context(), local: core})
	t.Cleanup(redactions.close)
	return redactions
}

// NewSidecarApprovalsForTest gives a hosted test the approvals an app shows and signs over a core it runs itself, as
// the phones do. The caller owns the core, which outlives the test's use of the accessor.
func NewSidecarApprovalsForTest(t testing.TB, core *sidecar.Sidecar) *SidecarApprovals {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarApprovalsForTest runs only in a test binary")
	}
	approvals := newSidecarApprovals(t.Context(), &sidecarApprovalsCoreBackend{local: core}, defaultSidecarApprovalsSettings(), nil)
	t.Cleanup(approvals.close)
	return approvals
}
