//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

const goAppsInPage = true

// What builds keep in memory between them, while the page is open: less than on a phone, since the page Worker's memory
// never shrinks.
const goAppKeptMaxByteCount = 32 * 1024 * 1024

func newGoAppWebBuilder(tools *goAppTools, openModuleSession func(ctx context.Context) (sidecar.FetchSession, error), changed func()) sidecar.GoAppBuilder {
	return newGoAppPageBuilder(tools, openModuleSession, changed)
}
