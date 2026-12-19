//go:build !ios_extension && !js && sidecar_http

package sdk

// No native terminal or retained confirmation in this forwarding leg.
type sidecarSshControl struct{}

// A terminal cannot be opened on this build.
type SidecarSshSession struct{}

// Matches the native listener's JSON event shape.
type SidecarSshListener interface{ OnEvent(eventJson string) }

// A forwarded API alone never grants an interactive session.
func openSidecarSsh(*sidecarComputeArgs, string, string, int, int, SidecarSshListener) (*SidecarSshSession, error) {
	return nil, ErrSidecarComputeNotBuilt
}
