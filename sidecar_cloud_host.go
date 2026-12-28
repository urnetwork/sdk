//go:build !ios_extension && !js

package sdk

// sidecar_cloud_host.go -- what a machine's setup in the person's own cloud has of
// an app: the clouds' adapters in its own process, and the app's browser for a
// sign-in. ur.io's page has sidecar_cloud_host_page.go's.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The local wizard uses the same adapters as the daemon, backed by this device's keys. Constructing them
// lists the configured offers without a sign-in, VM operation or cloud request.
var sidecarCloudAdapterFactories = map[string]func(local *sidecar.Sidecar, hardware sidecar.CloudSigningKeyStore) (sidecar.CloudAdapter, error){
	sidecar.CloudGcp: (*sidecar.Sidecar).NewCloudGcpAdapterOn,
	sidecar.CloudAws: (*sidecar.Sidecar).NewCloudAwsAdapterOn,
}

// The local core's wizard over the registered adapters and hardware. The core supplies or refuses the
// authority for a VM invite. The app passes no network credential or invite through this interface.
func sidecarCloudLocalWizard(local *sidecar.Sidecar, hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
	adapters := map[string]sidecar.CloudAdapter{}
	for cloud, factory := range sidecarCloudAdapterFactories {
		adapter, err := factory(local, hardware)
		if err != nil {
			return nil, err
		}
		adapters[cloud] = adapter
	}
	return local.NewCloudWizardOn(&sidecar.CloudWizardHostArgs{Adapters: adapters, Hardware: hardware})
}

// What a sign-in's page is opened on, the browser seam's Open request (sidecar_connections_acts.go's shape), with the
// link that AWS's console comes back by. Google's page comes back to the core's loopback, which its url names.
type sidecarCloudOpen struct {
	Url         string `json:"url"`
	RedirectUri string `json:"redirect_uri"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

// The stack template's "Return to the app" link, before the values it adds (the core's cloudAwsConfig.ReturnUrl).
const sidecarCloudAwsReturnUrl = "ur://cloud/aws"

// Where the network's store is, nil where nothing says it.
func (self *Sidecar) cloudStoreStatus(ctx context.Context) *SidecarStorageStatus {
	storage := self.Storage()
	if storage == nil {
		return nil
	}
	view := storage.view()
	if view.Status == nil {
		// what it can't read stays unsaid
		_ = storage.refresh(ctx)
		view = storage.view()
	}
	return view.Status
}

// The app takes the link of AWS's console from the system and from the person.
const sidecarCloudTakesLinks = true

// Whether AWS's regions are compared here.
const sidecarCloudCompares = true

// A sign-in stays in the app's memory after a making that failed, so the next try may do with it.
const sidecarCloudSignInEndsWithMaking = false

// The app's browser seam for a cloud's sign-in.
type sidecarCloudAppHost struct {
	host SidecarConnectHost
}

// The app's own session, else its launcher, which opens AWS's console alone. Nil where the app set neither.
func (self *Sidecar) cloudSignInHost() sidecarCloudSignInHost {
	if host, _, _ := self.computeHosts(); host != nil {
		return &sidecarCloudAppHost{host: host}
	}
	if opener := self.pageOpenerNow(); opener != nil {
		return &sidecarCloudPageHost{opener: opener}
	}
	return nil
}

// Opens only the wizard's page. A browser failure never carries the URL into a result. The app ends the wait itself.
func (self *sidecarCloudAppHost) openCloudSignIn(ctx context.Context, start *sidecar.CloudSignInStart, loopback bool) (string, error) {
	open := &sidecarCloudOpen{Url: start.Url, ExpiresAtMs: start.ExpiresMs}
	if start.Cloud == sidecar.CloudAws {
		open.RedirectUri = sidecarCloudAwsReturnUrl
	}
	request, err := json.Marshal(open)
	if err != nil {
		return "", err
	}
	answer, err := self.host.Open(string(request))
	if err != nil || (!loopback && answer == "") {
		// the host's own error may name the page's url; the refusal names nothing of it
		return "", errSidecarCloudSignInLeft
	}
	return answer, nil
}

// ctx for an act that may let a machine in or open the network's storage on one: a computer's own app asks for the unlock.
func sidecarCloudLettingIn(owner *Sidecar, ctx context.Context) context.Context {
	if owner == nil {
		return ctx
	}
	if unlocker := owner.approvalUnlocker(); unlocker != nil {
		return unlocker.lettingIn(ctx)
	}
	return ctx
}

// An app asks the person before it calls, so no refusal of the engine's is about that.
func sidecarCloudKeyReason(err error) string {
	return ""
}
