//go:build !js && !ios_extension && (android || sidecar_http || (ios && !macos) || (sdk_mobile_bind && !macos && !(darwin && !ios)))

package sdk

// sidecar_browsers_app_none.go -- a phone serves no web browser of its own
// (sidecar_browsers_app.go).

func sidecarAppBrowsersOf(owner *Sidecar) sidecarBrowsersHolder {
	return nil
}
