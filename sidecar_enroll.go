//go:build !ios_extension && !js

// EnrollWithDevice (§18.5, §5.6's sdk host row, §7.4; CORE-M8-01): an app's sidecar enrolls as a child of its device
// client, admin_refused and strict_exp, so the sidecar role never holds the device's token or a network credential
// (I-6). The core runs Enroll's order, failing closed: its keys in memory, then the mint, which this file makes on the
// device's own Api with the device's token, naming the parent client and the marks, then the binding, and only once the mint's
// answer confirmed admin_refused and strict_exp the keychain and sidecar.json; without both marks it keeps nothing and
// removes the child. A re-pair, a later EnrollWithDevice on an enrolled sidecar, keeps the sidecar_id and identity key
// and binds generation n+1 on a new client (identity_enroll_child.go).
//
// The child's token goes into a new Api session, a session of the device's Api with none of its credentials, which
// becomes the host's TokenSource before the enrollment runs, so the generation that enrollment starts finds it; a
// refused enrollment drops it and keeps the session that was there. The device's Api never holds the child's token.
//
// The remote backend pairs instead (§5.8's pairing; pairWithDeviceApi in sidecar_remote.go), and after an enrollment or
// a pairing forwarding's setup runs for the device's VPN component (sidecar_forward_setup.go).

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The child client's description and spec, as api lists them beside the device's.
const (
	sidecarChildDescription = "sidecar"
	sidecarChildDeviceSpec  = "sdk"
)

// POST /network/auth-client's body for an app's sidecar: a child of the bearer's client, or, with no source, a client of
// the account's own, with §7.4's marks and §20.8's declaration.
type sidecarChildMintArgs struct {
	SourceClientId   *connect.Id `json:"source_client_id,omitempty"`
	Description      string      `json:"description"`
	DeviceSpec       string      `json:"device_spec"`
	AdminRefused     bool        `json:"admin_refused"`
	StrictExp        bool        `json:"strict_exp"`
	DeclaresNoEgress bool        `json:"declares_no_egress"`
	// the sidecar's ClientKey, by which api answers a repeat of a mint whose answer was lost with the client it made
	ClientPublicKey []byte `json:"client_public_key,omitempty"`
}

// Its answer.
type sidecarChildMintResult struct {
	ByClientJwt      string                  `json:"by_client_jwt,omitempty"`
	ClientId         *Id                     `json:"client_id,omitempty"`
	AdminRefused     bool                    `json:"admin_refused,omitempty"`
	StrictExp        bool                    `json:"strict_exp,omitempty"`
	DeclaresNoEgress bool                    `json:"declares_no_egress,omitempty"`
	ForwardOnly      bool                    `json:"forward_only,omitempty"`
	Error            *AuthNetworkClientError `json:"error,omitempty"`
}

// Enrolls this sidecar as a child of device's client, and answers with its sidecar_id. A refusal's result carries
// the API's code and message when minting was refused. The answer can come a moment before the state moves, which the
// state listeners tell, so an app shows what they say and nothing on the answer alone.
func (self *Sidecar) EnrollWithDevice(device Device, callback SidecarResultCallback) {
	trace(func() {
		go func() {
			result, err := traceWithReturnError(func() (*SidecarResult, error) {
				if device == nil {
					return sidecarEnrollResultOf("", errors.New("an enrollment needs the app's device")), nil
				}
				sidecarId, err := self.enrollWithDeviceApi(self.ctx, device.GetApi())
				if err == nil {
					// a new client generation makes forwarding's setup due for the device's VPN component
					// (sidecar_forward_setup.go)
					self.SetForwardingDevice(device)
				}
				return sidecarEnrollResultOf(sidecarId, err), nil
			})
			if callback != nil {
				callback.Result(result, err)
			}
		}()
	})
}

// EnrollWithDevice on the device's Api.
func (self *Sidecar) enrollWithDeviceApi(ctx context.Context, deviceApi *Api) (string, error) {
	local, remote := self.backends()
	switch {
	case remote != nil:
		// §5.8's pairing: the device mints the child and gives it to the daemon (sidecar_remote.go)
		return self.pairWithDeviceApi(ctx, remote, deviceApi)
	case local == nil || self.host == nil:
		return "", sidecar.ErrSidecarClosed
	case deviceApi == nil:
		return "", errors.New("the device holds no client token to mint the sidecar's client with")
	}
	if !self.beginLocalWork() {
		return "", sidecar.ErrSidecarClosed
	}
	defer self.localWork.Done()
	self.enrollmentLock.Lock()
	defer self.enrollmentLock.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	deviceJwt := deviceApi.GetByJwt()
	if deviceJwt == "" {
		return "", errors.New("the device holds no client token to mint the sidecar's client with")
	}
	parentClientId, err := sidecarDeviceParent(deviceJwt)
	if err != nil {
		return "", err
	}
	// zero for a sign-in that names nobody: then the core asks the minted child
	memberId, _ := sidecar.SidecarTokenMemberId(deviceJwt)
	err = self.bindOnSession(local, deviceApi, func(session *sidecarApiSession) error {
		return local.Enroll(ctx, &sidecar.SidecarEnrollCredential{
			ParentClientId: sidecar.Id(parentClientId),
			MemberId:       memberId,
			MintChild: func(ctx context.Context, clientPublicKey []byte) (*sidecar.SidecarAuthClientResult, error) {
				result, err := mintSidecarChildForParent(ctx, deviceApi, deviceJwt, parentClientId, clientPublicKey)
				if err != nil {
					return nil, err
				}
				// only a child the core will keep is ever presented by the session; one a close of the Sidecar ended
				// meanwhile takes no token
				if result.AdminRefused && result.StrictExp {
					session.install(result.ByClientJwt)
				}
				return result, nil
			},
			// the child of a tap whose bind got no answer, which the core checked when it was minted
			UseChild: func(result *sidecar.SidecarAuthClientResult) {
				session.install(result.ByClientJwt)
			},
		})
	})
	if err != nil {
		return "", err
	}
	identity, err := awaitSidecarIdentity(ctx, local)
	if err != nil {
		return "", err
	}
	// the components that waited for a network, sockets among them, now the enrollment has given one
	self.addDeferredComponents(local)
	return identity.SidecarId.String(), nil
}

// Runs bind with a new session as the host's, which the generation it starts finds, and puts the session that was there
// back if bind is refused. enrollmentLock is held.
func (self *Sidecar) bindOnSession(local *sidecar.Sidecar, deviceApi *Api, bind func(session *sidecarApiSession) error) error {
	before := local.Enrollment()
	session := newSidecarApiSession(deviceApi.newSession(self.ctx))
	previous := self.host.swapSession(session)
	if err := bind(session); err != nil {
		if previous != nil && errors.Is(err, sidecar.ErrSidecarBindingPending) && local.Enrollment().Generation != before.Generation {
			// Recovery committed another generation. Its own token refreshes from the core's keychain.
			previous.close()
			previous = nil
		}
		self.host.swapSession(previous)
		session.close()
		return err
	}
	if previous != nil {
		previous.close()
	}
	return nil
}

// The identity an enrollment made, once the core's run loop has adopted it, which it does before the new
// generation's first state event.
func awaitSidecarIdentity(ctx context.Context, local *sidecar.Sidecar) (*sidecar.SidecarIdentity, error) {
	changed := make(chan struct{}, 1)
	remove := local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer remove()
	for {
		if identity := local.Identity(); identity != nil {
			return identity, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// POST /network/auth-client on the device's token: a new child of the device's client, admin_refused, strict_exp and
// declaring no egress, for the sidecar whose ClientKey clientPublicKey is. Only the child's answer comes back; the
// device's token stays its Api's.
func mintSidecarChild(ctx context.Context, deviceApi *Api, clientPublicKey []byte) (*sidecar.SidecarAuthClientResult, error) {
	deviceJwt := deviceApi.GetByJwt()
	parentClientId, err := sidecarDeviceParent(deviceJwt)
	if err != nil {
		return nil, err
	}
	return mintSidecarChildForParent(ctx, deviceApi, deviceJwt, parentClientId, clientPublicKey)
}

func sidecarDeviceParent(deviceJwt string) (connect.Id, error) {
	parentClientId, err := parseByJwtClientId(deviceJwt)
	if err != nil || parentClientId == (connect.Id{}) {
		return connect.Id{}, errors.New("the device's token names no parent client")
	}
	return parentClientId, nil
}

// Mints against the same device token that supplied the recorded parent, even if the device signs in again meanwhile.
// clientPublicKey is nil where the sidecar's key is not the caller's to know, as a daemon's that pairs.
func mintSidecarChildForParent(ctx context.Context, deviceApi *Api, deviceJwt string, parentClientId connect.Id, clientPublicKey []byte) (*sidecar.SidecarAuthClientResult, error) {
	return mintSidecarClient(ctx, deviceApi, deviceJwt, &parentClientId, sidecarChildDescription, clientPublicKey)
}

// A child of parentClientId's on its device's token, or a client of the account's own on its sign-in, byJwt being either.
func mintSidecarClient(ctx context.Context, deviceApi *Api, byJwt string, parentClientId *connect.Id, description string,
	clientPublicKey []byte) (*sidecar.SidecarAuthClientResult, error) {
	rawPost := deviceApi.getHttpPostRaw()
	withCodedError := func(ctx context.Context, url string, body []byte, byJwt string) ([]byte, error) {
		encoded, err := rawPost(ctx, url, body, byJwt)
		var status *connect.HttpStatusError
		if !errors.As(err, &status) || status == nil || sidecarFailedAtServer(status.StatusCode) {
			return encoded, err
		}
		// API results nest error fields. Session refusals can put the code next to a plain error string.
		var envelope struct {
			Code        string          `json:"code"`
			Message     string          `json:"message"`
			Error       json.RawMessage `json:"error"`
			ByClientJwt string          `json:"by_client_jwt"`
		}
		if json.Unmarshal(status.Body, &envelope) != nil {
			return encoded, err
		}
		var refusal *AuthNetworkClientError
		if json.Unmarshal(envelope.Error, &refusal) != nil || refusal == nil {
			if envelope.Code == "" && !status.PaymentRequired() {
				return encoded, err
			}
			refusal = &AuthNetworkClientError{}
			_ = json.Unmarshal(envelope.Error, &refusal.Message)
		}
		if refusal.Code == "" {
			refusal.Code = envelope.Code
		}
		if refusal.Message == "" {
			refusal.Message = envelope.Message
		}
		if status.PaymentRequired() && refusal.Code == "" && !refusal.ClientLimitExceeded {
			refusal.UpgradeRequired = true
		}
		return json.Marshal(&sidecarChildMintResult{ByClientJwt: envelope.ByClientJwt, Error: refusal})
	}
	reply, err := connect.HttpPostWithRawFunction(
		ctx,
		withCodedError,
		fmt.Sprintf("%s/network/auth-client", deviceApi.apiUrl),
		&sidecarChildMintArgs{
			SourceClientId:   parentClientId,
			Description:      description,
			DeviceSpec:       sidecarChildDeviceSpec,
			AdminRefused:     true,
			StrictExp:        true,
			DeclaresNoEgress: true,
			ClientPublicKey:  clientPublicKey,
		},
		byJwt,
		&sidecarChildMintResult{},
		connect.NewNoopApiCallback[*sidecarChildMintResult](),
	)
	if err != nil {
		var status *connect.HttpStatusError
		if !errors.As(err, &status) || status == nil {
			return nil, err
		}
		if sidecarFailedAtServer(status.StatusCode) {
			// without the body, which can repeat the token
			return nil, fmt.Errorf("%w (HTTP %d)", errSidecarNoAnswer, status.StatusCode)
		}
		if !status.PaymentRequired() {
			return nil, fmt.Errorf("api refused the sidecar's client (HTTP %d)", status.StatusCode)
		}
		// Some older servers return an unstructured 402. It still means an upgrade lifts the refusal.
		reply = &sidecarChildMintResult{Error: &AuthNetworkClientError{UpgradeRequired: true}}
	}
	if reply != nil && reply.Error != nil {
		code, message := reply.Error.Code, reply.Error.Message
		fallbackCode, fallbackMessage := "", "api refused the sidecar's client"
		switch {
		case reply.Error.UpgradeRequired:
			fallbackCode, fallbackMessage = "upgrade_required", "the network is at its plan's client limit"
		case reply.Error.ClientLimitExceeded:
			fallbackCode, fallbackMessage = "client_limit_exceeded", "the network has no room for another client"
		}
		holdsToken := func(value string) bool {
			return strings.Contains(value, byJwt) || reply.ByClientJwt != "" && strings.Contains(value, reply.ByClientJwt)
		}
		if code == "" || holdsToken(code) {
			code = fallbackCode
		}
		if message == "" || holdsToken(message) {
			message = fallbackMessage
		}
		refused := &sidecarChildMintRefusal{code: code, message: message}
		if limitKey := reply.Error.LimitKey; limitKey != "" && !holdsToken(limitKey) {
			refused.limit = sidecarDeviceLimitOf(reply.Error)
		}
		return nil, refused
	}
	if reply == nil || reply.ByClientJwt == "" {
		return nil, errors.New("api answered no token for the sidecar's client")
	}
	result := &sidecar.SidecarAuthClientResult{
		ByClientJwt:      reply.ByClientJwt,
		AdminRefused:     reply.AdminRefused,
		StrictExp:        reply.StrictExp,
		DeclaresNoEgress: reply.DeclaresNoEgress,
		ForwardOnly:      reply.ForwardOnly,
	}
	if reply.ClientId != nil {
		result.ClientId = sidecar.Id(reply.ClientId.id)
	}
	return result, nil
}

// An enrollment's result, with SidecarErrorNoAnswer where the server gave none, and SidecarErrorServerUntrusted.
func sidecarEnrollResultOf(sidecarId string, err error) *SidecarResult {
	result := sidecarResultOf(sidecarId, err)
	switch {
	case result.Ok || result.Code != "":
	case sidecarServerUntrusted(err):
		result.Code = SidecarErrorServerUntrusted
	case sidecarGotNoAnswer(err):
		result.Code = SidecarErrorNoAnswer
	}
	return result
}

// The limit that refused a new device. A sign-in says it in the apps' own words with
// the list of devices (ClientLimitPrompt).
func sidecarDeviceLimitOf(refusal *AuthNetworkClientError) *sidecar.QuotaRefusal {
	return &sidecar.QuotaRefusal{LimitKey: refusal.LimitKey, Limit: refusal.Limit, Used: refusal.Used, Upgrade: refusal.UpgradeRequired}
}
