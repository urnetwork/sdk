//go:build !ios_extension && !js

package sdk

import _ "embed"

// The page that every phone's engine loads, made by goapp/build.mjs (sidecar DESIGN-COMPUTE.md section 58, CO-194).
//
//go:embed goapp/engine.html
var goAppEnginePage []byte
