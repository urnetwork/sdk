//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_cloud_sign_in_amazon.go -- the sign-in to a machine at AWS that stands,
// whose console opens in the person's browser in every app.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Whether the machine of stackId is AWS's, as the network's own record says.
func (self *sidecarCloudCoreSource) isAmazon(ctx context.Context, stackId sidecar.Id) bool {
	machine, err := self.machine(ctx, stackId.String())
	return err == nil && machine.CloudId == SidecarCloudAmazon
}

// Hands the link of AWS's console to the sign-in that waits for it.
func (self *sidecarCloudCoreSource) takeConsoleLink(link string) bool {
	setup, err := self.setup()
	if err != nil {
		return false
	}
	wait := setup.consoleWait()
	return wait != nil && wait.take(link)
}

// Opens the console's page once more.
func (self *sidecarCloudCoreSource) openConsoleAgain() {
	if setup, err := self.setup(); err == nil {
		setup.openConsoleAgain()
	}
}
