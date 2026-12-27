//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

// Coding tools attach to a sidecar in this build and keep files of their own beside it (the core's scrub_stores.go).
const sidecarToolFilesHere = true
