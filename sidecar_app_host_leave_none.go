//go:build js

package sdk

// ur.io's page hosts no Sidecar this way (sidecar_app_host_leave.go).
func sidecarAsksBeforeSignOut(byJwt string) bool { return false }
