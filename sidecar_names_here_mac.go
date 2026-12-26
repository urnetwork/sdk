//go:build darwin && (!ios || macos) && !ios_extension && !js

package sdk

// A Mac's app opens its computer's names and links itself (sidecar_names_own.go).
const sidecarOpensToOthersHere = true
