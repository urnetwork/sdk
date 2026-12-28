//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_git_address_js.go -- ur.io's page, which has no mail of its own here
// and changes no name.

import (
	"context"
)

// A browser has no connection of its own to a host whose port no exit carries.
const sidecarGitOwnNever = true

func (self *sidecarGitHostsSource) address(ctx context.Context, email string) (string, error) {
	return SidecarGitAddressUnknown, nil
}

func (self *sidecarGitHostsSource) makeAddress(ctx context.Context, email string) error {
	return errSidecarViewUnavailable
}
