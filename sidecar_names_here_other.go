//go:build !(darwin && (!ios || macos)) && !ios_extension && !js

package sdk

// On Windows and Linux ur's daemon opens the computer's names and links, and a phone opens none (sidecar_names_own.go).
const sidecarOpensToOthersHere = false
