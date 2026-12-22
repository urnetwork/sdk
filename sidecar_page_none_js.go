//go:build !ios_extension && js && !sidecar_page

package sdk

// Nothing of the page's Worker (sidecar_page_js.go) is in sdk.wasm.
type sidecarPageCore struct{}
