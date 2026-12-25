//go:build !ios_extension && !js

// The network's indexer enclave's key, where an app launches one (DESIGN-COMPUTE §11.7 step 7, "The device's source").
// The key is made with the network credential of the Owner or Admin signed in to the app, which the app's Api holds and
// no Sidecar does. The app stands by for the one enclave it launches, runs the one command the launch names, and
// answers the key alone: to its own core's relay, or to `ur daemon` where that hosts the network
// (cli/cmd_enclave_key.go). An app nobody that may make the key is signed in to starts nothing.
package sdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/urnetwork/sidecar"
)

// The person signed in to the app cannot make an indexer's key.
var errSidecarEnclaveKeySignIn = errors.New("the indexer's key takes the sign-in of the Owner or Admin this device belongs to")

// What the app stands by for, and with enclave.key its key, empty where none was made.
type sidecarEnclaveKeyRequest struct {
	Network   string `json:"network,omitempty"`
	EnclaveId string `json:"enclave_id"`
	Key       string `json:"key,omitempty"`
}

// The admin command the launch names.
type sidecarEnclaveKeyCommand struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   []byte `json:"body"`
}

// Runs launch, and where the review says that it needs a key stands by to make it meanwhile. A key that could not be
// made is told with the launch's own refusal, which only says that none came.
func (self *SidecarEnclaves) launchWithKey(ctx context.Context, network string, review *sidecar.EnclaveLaunchReview, launch func(ctx context.Context) error) error {
	if !review.NeedsKey {
		return launch(ctx)
	}
	command, err := sidecar.EnclaveIndexerKeyCommand(review.EnclaveId, nil)
	if err != nil {
		return err
	}
	if self.args.team == nil {
		return errSidecarEnclaveKeySignIn
	}
	team := self.args.team()
	if _, _, refusal := team.memberSession(review.MemberId.String()); refusal != nil {
		return fmt.Errorf("%w: %s", errSidecarEnclaveKeySignIn, refusal.Message)
	}
	standCtx, cancel := context.WithCancel(ctx)
	answered := make(chan error, 1)
	go func() {
		// always answered, a panic too, since the launch waits for it below
		answered <- traceWithError(func() error { return self.answerKey(standCtx, team, network, review, command) })
	}()
	launchErr := func() error {
		if self.args.local != nil {
			// ur daemon does the same before it asks anybody
			if err := self.args.enclaveKeys.AwaitStand(ctx, review.EnclaveId); err != nil {
				return err
			}
		}
		return launch(ctx)
	}()
	cancel()
	keyErr := <-answered
	if launchErr != nil && keyErr != nil && !errors.Is(keyErr, context.Canceled) {
		return errors.Join(keyErr, launchErr)
	}
	return launchErr
}

// Stands by until the launch names the command, runs it if it is command to the byte, and answers the key. A key not
// made, by a panic too, is answered as well, so the launch need not wait for it.
func (self *SidecarEnclaves) answerKey(ctx context.Context, team *SidecarTeam, network string, review *sidecar.EnclaveLaunchReview, command *sidecar.AdminCommand) error {
	wanted, err := self.standForKey(ctx, network, review.EnclaveId)
	if err != nil {
		if ctx.Err() != nil {
			// the launch ended first, and the call's own error says only that its session did
			return ctx.Err()
		}
		return err
	}
	key, keyErr := traceWithReturnError(func() (string, error) {
		if wanted.Method != http.MethodPost || wanted.Method != command.Method || wanted.Path != command.Path || !bytes.Equal(wanted.Body, command.Body) {
			return "", errors.New("the launch asked for another command than the indexer's key, and it was not run")
		}
		memberId := review.MemberId.String()
		answer := &struct {
			AuthKey string                 `json:"auth_key"`
			Error   *sidecarTeamRouteError `json:"error"`
		}{}
		if _, refusal := team.callMemberRoute(ctx, &memberId, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			return api.teamAuthKeyCreateFor(ctx, command.Body, session)
		}, answer); refusal != nil {
			return "", fmt.Errorf("%w: %s", errSidecarEnclaveKeySignIn, refusal.Message)
		}
		if answer.Error != nil {
			return "", fmt.Errorf("%w: %s", errSidecarEnclaveKeySignIn, team.routeRefusal(answer.Error).Message)
		}
		if answer.AuthKey == "" {
			return "", errSidecarEnclaveKeySignIn
		}
		return answer.AuthKey, nil
	})
	if err := self.giveKey(ctx, network, review.EnclaveId, key); keyErr == nil {
		return err
	}
	return keyErr
}

// Waits for the launch to name its command, on the app's own relay or a control session of its own.
func (self *SidecarEnclaves) standForKey(ctx context.Context, network string, enclaveId sidecar.Id) (*sidecarEnclaveKeyCommand, error) {
	if self.args.local != nil {
		command, err := self.args.enclaveKeys.Stand(ctx, enclaveId)
		if err != nil {
			return nil, err
		}
		return &sidecarEnclaveKeyCommand{Method: command.Method, Path: command.Path, Body: command.Body}, nil
	}
	wanted := &sidecarEnclaveKeyCommand{}
	request := &sidecarEnclaveKeyRequest{Network: network, EnclaveId: enclaveId.String()}
	return wanted, self.act(ctx, "enclave.key_wanted", request, wanted)
}

// Answers the key, empty for none.
func (self *SidecarEnclaves) giveKey(ctx context.Context, network string, enclaveId sidecar.Id, key string) error {
	if self.args.local != nil {
		return self.args.enclaveKeys.Answer(enclaveId, key)
	}
	request := &sidecarEnclaveKeyRequest{Network: network, EnclaveId: enclaveId.String(), Key: key}
	return self.act(ctx, "enclave.key", request, &sidecarEnclaveLaunchResult{})
}
