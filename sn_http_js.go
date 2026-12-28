//go:build js && !sidecar_page

package sdk

import (
	"net/http"
)

// snHttpClient is snHttpGet's client. Under js/wasm the browser's fetch carries
// the request, and the browser, not this process, decides its route. net/http
// reaches fetch only through a transport with no dialer of its own, so the
// client keeps the default transport (connect net_http_platform_js.go).
func snHttpClient() (client *http.Client, release func()) {
	return &http.Client{Timeout: snArtifactFetchTimeout}, func() {}
}
