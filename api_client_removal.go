//go:build !sidecar_page

package sdk

// api_client_removal.go -- the end of a network's device or hosted proxy, for the list that every app has
// (manage_devices_view_controller.go). A person's own ends by their sign-in. In a Team, another person's, or a device that
// belongs to nobody, needs a statement that a device of theirs signs for this removal alone, since a sign-in can be stolen
// (DESIGN.md 7.10). The app's Sidecar is that device, or its daemon's. The server knows whose a client is, so the removal
// goes without one first, and a statement is made where the server asks for it.

import (
	"context"
	"errors"
)

// What POST /network/remove-client answers where the removal needs a statement, as server's NetworkMemberActCodeNeeded.
const apiClientRemovalStatementNeeded = "statement_needed"

// A removal that the server didn't do, in its words.
type apiClientRemovalError struct {
	code    string
	message string
}

func (self *apiClientRemovalError) Error() string {
	return self.message
}

// Nobody here can sign the removal: the app has no Sidecar, or one that isn't let in to the Team.
var errApiClientRemovalUnsigned = errors.New("this device can't sign the removal of another person's device")

// The app's Sidecar, as the removal of clients needs it.
type apiClientRemovalSigner interface {
	// The statement that clientIds end, which the person confirmed in the app, with their presence key where the device
	// has one.
	signClientRemoval(ctx context.Context, clientIds []*Id) ([]byte, error)
}

// Has signer sign the removals that this Api asks for.
func (self *Api) setClientRemovalSigner(signer apiClientRemovalSigner) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.clientRemovalSigner = signer
}

// Lets signer go, where it is still the one.
func (self *Api) dropClientRemovalSigner(signer apiClientRemovalSigner) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if self.clientRemovalSigner == signer {
		self.clientRemovalSigner = nil
	}
}

// Removes a client that the person chose in the app and confirmed there, with byJwt. sendContext bounds each request, and
// not the time that the person takes for a presence check. nil once it is gone, or was before.
func (self *Api) removeClientSigned(ctx context.Context, clientId *Id, byJwt string, sendContext func(ctx context.Context) (context.Context, context.CancelFunc)) error {
	remove := func(statement []byte) error {
		sendCtx, cancel := sendContext(ctx)
		defer cancel()
		result, err := self.RemoveNetworkClientSyncWithContextAndJwt(sendCtx, &RemoveNetworkClientArgs{ClientId: clientId, Statement: statement}, byJwt)
		if err != nil {
			return err
		}
		if result != nil && result.Error != nil && result.Error.Code != "" {
			return &apiClientRemovalError{code: result.Error.Code, message: result.Error.Message}
		}
		// a refusal without a code is a client that the network no longer has
		return nil
	}
	err := remove(nil)
	var refusal *apiClientRemovalError
	if !errors.As(err, &refusal) || refusal.code != apiClientRemovalStatementNeeded || clientId == nil {
		return err
	}
	signer := func() apiClientRemovalSigner {
		self.mutex.Lock()
		defer self.mutex.Unlock()
		return self.clientRemovalSigner
	}()
	if signer == nil {
		return errApiClientRemovalUnsigned
	}
	statement, err := signer.signClientRemoval(ctx, []*Id{clientId})
	if err != nil {
		return errors.Join(errApiClientRemovalUnsigned, err)
	}
	return remove(statement)
}
