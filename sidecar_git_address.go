//go:build !ios_extension && !js

package sdk

// sidecar_git_address.go -- the address on the person's commits as one of
// Burner's, where the network's own is offered.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Whether this device can have no connection of its own to a host, as ur.io's page.
const sidecarGitOwnNever = false

// See sidecarGitSource.
func (self *sidecarGitHostsSource) address(ctx context.Context, email string) (string, error) {
	mail := self.owner.GetMail()
	localPart, _, ok := strings.Cut(email, "@")
	if mail == nil || !ok {
		return SidecarGitAddressUnknown, nil
	}
	address, isFree, reason, err := mail.Book().checkAddress(ctx, localPart)
	switch {
	case errors.Is(err, sidecar.ErrMailUnbound):
		return SidecarGitAddressNotReady, nil
	case err != nil:
		return SidecarGitAddressUnknown, err
	case address == "":
		return SidecarGitAddressNotReady, nil
	case !strings.EqualFold(address, email):
		// the network's mail is under another name than the one that is offered
		return SidecarGitAddressUnknown, nil
	case isFree:
		return SidecarGitAddressFree, nil
	case reason == "taken":
		// it is this network's, so its person's
		return SidecarGitAddressThere, nil
	}
	return SidecarGitAddressUnknown, nil
}

// See sidecarGitSource. The person made it, on the form that names it.
func (self *sidecarGitHostsSource) makeAddress(ctx context.Context, email string) error {
	mail := self.owner.GetMail()
	localPart, _, _ := strings.Cut(email, "@")
	if mail == nil {
		return errSidecarViewUnavailable
	}
	_, err := mail.backend.createAlias(sidecarMailPressed(ctx, ""), localPart)
	if err == nil {
		mail.Book().change()
	}
	return err
}
