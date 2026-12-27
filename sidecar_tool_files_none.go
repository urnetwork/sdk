//go:build !ios_extension && !sidecar_http && (js || ios || android || sdk_mobile_bind)

package sdk

// No coding tool attaches on a phone, in a browser or to the Mac app's own sidecar (the core's scrub_stores_off.go).
const sidecarToolFilesHere = false
