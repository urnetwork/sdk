//go:build !sidecar_page

// Reads the signed-in network's rollout before a sidecar is enrolled.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urnetwork/connect"
)

// The version and closed reasons of the availability response. An open
// rollout has an empty reason.
const (
	SidecarAvailabilityVersion = 1

	SidecarAvailabilityReasonNotPreview        = "not_preview"
	SidecarAvailabilityReasonGateClosed        = "gate_closed"
	SidecarAvailabilityReasonClientUnsupported = "client_unsupported"
)

const sidecarAvailabilityPath = "/sidecar/availability"

var errSidecarAvailabilityResponse = errors.New("invalid sidecar availability response")

// The rollout decision and open component gates for the invoking sign-in.
type SidecarAvailabilityResult struct {
	Version    int32       `json:"v"`
	Available  bool        `json:"available"`
	Reason     string      `json:"reason"`
	Components *StringList `json:"components"`
}

// Receives the rollout result or the error of the read.
type GetSidecarAvailabilityCallback connect.ApiCallback[*SidecarAvailabilityResult]

// Reads the server's rollout decision with the current network sign-in.
func (self *Api) GetSidecarAvailability(callback GetSidecarAvailabilityCallback) {
	target := self.captureNetworkTarget()
	runAsyncApiRequest[*SidecarAvailabilityResult](callback, func(callback connect.ApiCallback[*SidecarAvailabilityResult]) {
		result, err := self.sidecarAvailabilityFor(self.ctx, target)
		callback.Result(result, err)
	})
}

// Dispatch and delivery belong to the same network sign-in generation.
func (self *Api) sidecarAvailabilityFor(ctx context.Context, target networkRenewalTarget) (*SidecarAvailabilityResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, current := self.currentNetworkTarget(target)
	if !current {
		return nil, fmt.Errorf("%w: GET %s", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
	}
	raw, err := self.requestSidecarAvailability(ctx, target)
	if err != nil {
		return nil, err
	}
	result, err := parseSidecarAvailability(raw)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !self.networkTargetCurrent(target) {
		return nil, fmt.Errorf("%w: GET %s", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
	}
	return result, nil
}

// The same question by this device's own client, where that is all that is kept of a sign-in over a restart
// (api_client_sign_in.go). Dispatch and delivery belong to the sign-in of that generation, whose token may be renewed
// meanwhile.
func (self *Api) sidecarAvailabilityForClient(ctx context.Context, generation uint64) (*SidecarAvailabilityResult, error) {
	held := func() (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		signedIn := self.signedIn()
		if !signedIn.byClient || signedIn.generation != generation {
			return "", fmt.Errorf("%w: GET %s", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
		}
		return signedIn.byJwt, nil
	}
	clientByJwt, err := held()
	if err != nil {
		return nil, err
	}
	admit := func(context.Context) error {
		_, err := held()
		return err
	}
	requestUrl := strings.TrimRight(self.apiUrl, "/") + sidecarAvailabilityPath
	raw, err := self.getHttpGetRawWithAdmission(admit)(ctx, requestUrl, clientByJwt)
	if err != nil {
		return nil, err
	}
	result, err := parseSidecarAvailability(raw)
	if err != nil {
		return nil, err
	}
	if _, err := held(); err != nil {
		return nil, err
	}
	return result, nil
}

func parseSidecarAvailability(raw []byte) (*SidecarAvailabilityResult, error) {
	// Pointers distinguish required values from absent or null fields.
	var wire struct {
		Version    int32     `json:"v"`
		Available  *bool     `json:"available"`
		Reason     *string   `json:"reason"`
		Components []*string `json:"components"`
	}
	if err := decodeClientControlJson(raw, &wire); err != nil {
		return nil, err
	}
	if wire.Version != SidecarAvailabilityVersion || wire.Available == nil || wire.Reason == nil || wire.Components == nil {
		return nil, errSidecarAvailabilityResponse
	}
	available, reason := *wire.Available, *wire.Reason
	if available != (reason == "") || available != (0 < len(wire.Components)) {
		return nil, errSidecarAvailabilityResponse
	}
	switch reason {
	case "", SidecarAvailabilityReasonNotPreview, SidecarAvailabilityReasonGateClosed, SidecarAvailabilityReasonClientUnsupported:
	default:
		return nil, errSidecarAvailabilityResponse
	}
	components := NewStringList()
	for _, component := range wire.Components {
		if component == nil {
			return nil, errSidecarAvailabilityResponse
		}
		components.Add(*component)
	}
	return &SidecarAvailabilityResult{
		Version:    wire.Version,
		Available:  available,
		Reason:     reason,
		Components: components,
	}, nil
}

// Admits the prepared sign-in at the transport handoff. The server verifies the JWT and its credential class.
func (self *Api) requestSidecarAvailability(ctx context.Context, target networkRenewalTarget) ([]byte, error) {
	admit := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, ok := self.networkRequestTarget(target.byJwt)
		if !ok || current != target || strings.HasPrefix(target.byJwt, apiKeyPrefix) {
			return fmt.Errorf("%w: GET %s needs a network sign-in token", ErrNetworkCredentialRequired, sidecarAvailabilityPath)
		}
		return nil
	}
	requestUrl := strings.TrimRight(self.apiUrl, "/") + sidecarAvailabilityPath
	return self.getHttpGetRawWithAdmission(admit, target.generation)(ctx, requestUrl, target.byJwt)
}
