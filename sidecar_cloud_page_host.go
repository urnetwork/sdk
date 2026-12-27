//go:build !ios_extension && !js

package sdk

// sidecar_cloud_page_host.go -- AWS's console from a desktop app. The app's
// launcher opens the page in the person's own browser and hears nothing of it: the
// console's link comes back through the system, which opens the app with it, or from
// the person's hand (sidecar_cloud_console_link.go). Google's sign-in in a desktop app is
// ur's own (sidecar_cloud_sign_in.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarCloudPageHost struct {
	opener SidecarPageOpener
}

// See sidecarCloudSignInHost. It never has an answer of its own.
func (self *sidecarCloudPageHost) openCloudSignIn(ctx context.Context, start *sidecar.CloudSignInStart, loopback bool) (string, error) {
	if start.Cloud != sidecar.CloudAws || !sidecarPageAddress(start.Url) {
		return "", errSidecarCloudNoHost
	}
	self.opener.OpenPage(start.Url)
	return "", errSidecarCloudSignInLeft
}
