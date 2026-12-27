//go:build !ios_extension && !js && sidecar_http

package sdk

import (
	"context"
)

// This build has no harness to open a session in.
func (self *sidecarSkillCoreSource) talk(ctx context.Context, request []byte) (string, error) {
	return "", &sidecarReadError{state: SidecarReadUnavailable}
}
