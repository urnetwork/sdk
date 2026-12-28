//go:build !ios_extension && js && sidecar_page

package sdk

// None here: ur.io serves the page itself, to a frame of its own (sidecar DESIGN-COMPUTE.md section 58, CO-194).
var goAppEnginePage []byte
