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

// NewSidecarLocalWithDnsWatchForTest is NewSidecarLocalWithCoreSettingsForTest with the zone watch of a host class that
// stays up on watch, whose default asks the public resolvers and is refused in a test binary.
func NewSidecarLocalWithDnsWatchForTest(t testing.TB, space *NetworkSpace, keyStore SidecarKeyStore,
	presenceSigner SidecarPresenceSigner, settings *SidecarSettings, adjust func(*sidecar.SidecarSettings), watch *sidecar.DnsWatchComponentSettings) (*Sidecar, error) {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarLocalWithDnsWatchForTest runs only in a test binary")
	}
	return traceWithReturnError(func() (*Sidecar, error) {
		return newSidecarLocal(context.Background(), space, keyStore, presenceSigner, settings,
			&sidecarLocalOptions{adjustCoreSettings: adjust, dnsWatchSettings: watch})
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

// NewSidecarComputeForTest gives a hosted test the compute screen an app reads and answers over a core it runs itself,
// as the phones do. The caller owns the core, which outlives the test's use of the accessor.
func NewSidecarComputeForTest(t testing.TB, core *sidecar.Sidecar) *SidecarCompute {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarComputeForTest runs only in a test binary")
	}
	compute := newSidecarCompute(&sidecarComputeArgs{ctx: t.Context(), local: core})
	t.Cleanup(compute.close)
	return compute
}
