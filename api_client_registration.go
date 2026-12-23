//go:build !sidecar_page

package sdk

// Durable headless registration negotiates a dedicated server contract. The
// caller owns the immutable request before any transport may replay its bytes.
//
// A registration this API completed is never sent again: the same request
// takes its result from the API (apiClientRegistrations). A refusal of the
// network credential's rate, a 429, leaves the operation unresolved for the
// caller to replay, and the request seam holds that replay, and every other
// request of the credential to the route in the process, until the server's
// Retry-After and a backoff have passed (connect net_http_rate_limit.go).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const NetworkClientRegistrationSchema = "urnetwork-client-registration-v1"

// The dedicated server route admits this many encoded bytes, including JSON
// escaping and ownership fields, independently of the decoded field limits.
const networkClientRegistrationMaxRequestBytes = 16 * 1024

// The opaque request identifier is not a client identity or an authorization.
// Field order is the canonical request-hash format shared with the server.
type RegisterNetworkClientArgs struct {
	Schema            string `json:"schema"`
	RegistrationId    string `json:"registration_id"`
	ScopeSha256       string `json:"scope_sha256"`
	DeviceDescription string `json:"description"`
	DeviceSpec        string `json:"device_spec"`
	// a provider's registration: the server makes the client a provider
	// install, exempt from the device limits at creation and judged as a
	// provider at connection. Only true is encoded, so a request without it
	// keeps the bytes, and the hash, it had before the field.
	ProvideIntent bool `json:"provide_intent,omitempty"`
}

// Only these server-issued identities may be installed by the credential owner.
type RegisterNetworkClientResult struct {
	Schema         string                      `json:"schema"`
	RegistrationId string                      `json:"registration_id"`
	RequestSha256  string                      `json:"request_sha256"`
	ClientId       *Id                         `json:"client_id,omitempty"`
	DeviceId       *Id                         `json:"device_id,omitempty"`
	ByClientJwt    string                      `json:"by_client_jwt,omitempty"`
	Error          *RegisterNetworkClientError `json:"error,omitempty"`
}

// Application rejection is a completed response, distinct from an unknown
// request outcome. Callers must not replace the opaque operation after either.
type RegisterNetworkClientError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// A failed physical request may already have committed. Its only safe retry is
// the same persisted operation at this same dedicated versioned endpoint.
type NetworkClientRegistrationUnavailableError struct{ cause error }

func (self *NetworkClientRegistrationUnavailableError) Error() string {
	return "versioned client registration reply is unavailable; original operation remains unresolved"
}

func (self *NetworkClientRegistrationUnavailableError) Unwrap() error { return self.cause }

// Unsupported servers cannot fall back to legacy client creation.
type NetworkClientRegistrationUnsupportedError struct{ Status int }

func (self *NetworkClientRegistrationUnsupportedError) Error() string {
	return fmt.Sprintf("server does not support versioned client registration (HTTP %d)", self.Status)
}

// Validate and encode before the physical request boundary. A retained owner
// can compare these bytes with its durable request without exposing its token.
//
//gomobile:noexport
func EncodeNetworkClientRegistration(args *RegisterNetworkClientArgs) ([]byte, error) {
	validHash := func(value string) bool {
		raw, err := hex.DecodeString(value)
		return err == nil && len(raw) == sha256.Size && value == strings.ToLower(value) && value != strings.Repeat("0", 64)
	}
	if args == nil || args.Schema != NetworkClientRegistrationSchema || !validHash(args.RegistrationId) || !validHash(args.ScopeSha256) || len(args.DeviceDescription) > 1024 || len(args.DeviceSpec) > 4096 {
		return nil, errors.New("versioned registration request is incomplete or unsupported")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	if len(raw) > networkClientRegistrationMaxRequestBytes {
		return nil, errors.New("versioned registration encoded request exceeds the server route bound")
	}
	return raw, nil
}

// The durable scope pins the exact endpoint that will consume its request.
// No fallback or discovery can redirect creation to another API authority.
//
//gomobile:noexport
func (self *Api) NetworkClientRegistrationEndpoint() (string, error) {
	base, err := url.Parse(self.apiUrl)
	if err != nil || base == nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Scheme != "http" && base.Scheme != "https" {
		return "", errors.New("versioned registration API route is invalid")
	}
	return strings.TrimRight(self.apiUrl, "/") + "/network/register-client-v1", nil
}

// Transport failover may repeat only these exact bytes. Complete malformed,
// null, conflicting or mixed success/error responses stay integrity errors.
// This method never falls back to the non-idempotent legacy creation route.
// A request this API already registered returns its result without another
// request, and a request out with the same bytes is waited for rather than
// sent again (apiClientRegistrations).
//
//gomobile:noexport
func (self *Api) RegisterNetworkClientSyncWithContext(ctx context.Context, args *RegisterNetworkClientArgs) (*RegisterNetworkClientResult, error) {
	if ctx == nil {
		return nil, errors.New("versioned registration context is absent")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body, err := EncodeNetworkClientRegistration(args)
	if err != nil {
		return nil, err
	}
	endpoint, err := self.NetworkClientRegistrationEndpoint()
	if err != nil {
		return nil, err
	}
	byJwt, err := self.requestByJwt(http.MethodPost, endpoint, self.GetByJwt())
	if err != nil {
		return nil, err
	}
	key := newApiClientRegistrationKey(endpoint, byJwt, body)
	completed, end, err := self.clientRegistrations.begin(ctx, key)
	if err != nil {
		// a request with the same bytes is still out: its outcome, and so
		// this operation's, is unknown
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, &NetworkClientRegistrationUnavailableError{cause: err}
	}
	if completed != nil {
		return completed, nil
	}
	var registered *RegisterNetworkClientResult
	defer func() {
		end(registered)
	}()
	result, err := self.registerNetworkClient(ctx, args, body, endpoint, byJwt)
	if err == nil && result.Error == nil {
		registered = result
	}
	return result, err
}

// Sends one versioned registration with the credential the route carries.
func (self *Api) registerNetworkClient(ctx context.Context, args *RegisterNetworkClientArgs, body []byte, endpoint string, byJwt string) (*RegisterNetworkClientResult, error) {
	raw, err := self.getHttpPostRaw()(connect.WithHttpRedirectsDisabled(ctx), endpoint, bytes.Clone(body), byJwt)
	if err != nil {
		if clientControlErrorIsNil(err) {
			return nil, err
		}
		var invalid *ClientControlResponseError
		if errors.As(err, &invalid) {
			return nil, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, errors.Join(err, ctx.Err())
		}
		// A direct completed redirect is an endpoint contradiction. Do not
		// select one status from a joined cause tree or relabel it unavailable.
		if status, ok := err.(*connect.HttpStatusError); ok && http.StatusMultipleChoices <= status.StatusCode && status.StatusCode < http.StatusBadRequest {
			return nil, &ClientControlResponseError{detail: fmt.Sprintf("versioned registration refused HTTP %d redirect from its pinned endpoint", status.StatusCode)}
		}
		if status, complete := clientControlOnlyUnsupportedStatus(err); complete {
			return nil, &NetworkClientRegistrationUnsupportedError{Status: status}
		}
		if !transientClientControlRequestError(err) {
			return nil, err
		}
		// The complete physical cause tree is transient. No hard cause is
		// hidden by selecting one HTTP leaf from a joined error.
		return nil, &NetworkClientRegistrationUnavailableError{cause: err}
	}
	var result *RegisterNetworkClientResult
	if err := decodeClientControlJson(raw, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, &ClientControlResponseError{detail: "versioned registration returned a null response"}
	}
	digest := sha256.Sum256(body)
	if result.Schema != NetworkClientRegistrationSchema || result.RegistrationId != args.RegistrationId || result.RequestSha256 != hex.EncodeToString(digest[:]) {
		return nil, &ClientControlResponseError{detail: "versioned registration response differs from the original request"}
	}
	if result.Error != nil {
		if result.Error.Code == "" || result.ClientId != nil || result.DeviceId != nil || result.ByClientJwt != "" {
			return nil, &ClientControlResponseError{detail: "versioned registration mixed a refusal with client identity"}
		}
		return result, nil
	}
	if result.ClientId == nil || result.DeviceId == nil || result.ClientId.id == ([16]byte{}) || result.DeviceId.id == ([16]byte{}) || result.ByClientJwt == "" {
		return nil, &ClientControlResponseError{detail: "versioned registration omitted its server-issued identity"}
	}
	return result, nil
}

// The completed registrations of an API, and its registration requests out.
// A replay of a registration the server completed gets the same client and
// device again, and spends the network credential's rate for nothing: on
// 2026-12-05 registrations succeeded 15 times a second while about one an
// hour was a new client. So a request this API registered takes the result it
// got, and a request with the same bytes waits for the one out rather than
// sending them again. A result is kept, by its key
// (newApiClientRegistrationKey), while its client token has not expired, the
// newest CompletedResultCount of them. Only a success is kept: a refusal in a
// result, or a failure, leaves the operation for the caller to replay. Safe
// for concurrent use.
type apiClientRegistrations struct {
	settings *apiClientRegistrationSettings

	stateLock  sync.Mutex
	keyResults map[apiClientRegistrationKey]*RegisterNetworkClientResult
	// the keys of keyResults, oldest first
	resultKeys []apiClientRegistrationKey
	// the keys with a request out, each closed when its request ends
	keyRequests map[apiClientRegistrationKey]chan struct{}
}

type apiClientRegistrationSettings struct {
	// The most completed registrations an API keeps. An API registers one
	// client in the usual case, and 16 bounds the memory of a caller that
	// registers many with one API. Non-positive keeps none: every call sends
	// its request.
	CompletedResultCount int
}

func defaultApiClientRegistrationSettings() *apiClientRegistrationSettings {
	return &apiClientRegistrationSettings{
		CompletedResultCount: 16,
	}
}

func newApiClientRegistrations(settings *apiClientRegistrationSettings) *apiClientRegistrations {
	return &apiClientRegistrations{
		settings:    settings,
		keyResults:  map[apiClientRegistrationKey]*RegisterNetworkClientResult{},
		keyRequests: map[apiClientRegistrationKey]chan struct{}{},
	}
}

// The hash of a registration's endpoint, the credential its request carries
// and its exact bytes, so another sign-in or request never takes its result.
type apiClientRegistrationKey [sha256.Size]byte

func newApiClientRegistrationKey(endpoint string, byJwt string, body []byte) apiClientRegistrationKey {
	hash := sha256.New()
	for _, part := range [][]byte{[]byte(endpoint), []byte(byJwt), body} {
		hash.Write(part)
		hash.Write([]byte{0})
	}
	var key apiClientRegistrationKey
	hash.Sum(key[:0])
	return key
}

// Takes the turn of the registration with the key. Returns its completed
// result, a copy, when there is one. Else waits until no request of the key is
// out, and returns the end of this caller's request, which it must call with
// the result when the registration succeeded, nil otherwise. Returns ctx's
// error when ctx ends while it waits. An API built without its registrations
// (nil) sends every request.
func (self *apiClientRegistrations) begin(
	ctx context.Context,
	key apiClientRegistrationKey,
) (*RegisterNetworkClientResult, func(*RegisterNetworkClientResult), error) {
	if self == nil {
		return nil, func(*RegisterNetworkClientResult) {}, nil
	}
	for {
		completed, requestDone := func() (*RegisterNetworkClientResult, chan struct{}) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if result := self.keyResults[key]; result != nil {
				expirationTime := jwtExpiration(result.ByClientJwt)
				if expirationTime.IsZero() || time.Now().Before(expirationTime) {
					copied := *result
					return &copied, nil
				}
				self.removeResultWithLock(key)
			}
			if requestDone := self.keyRequests[key]; requestDone != nil {
				return nil, requestDone
			}
			self.keyRequests[key] = make(chan struct{})
			return nil, nil
		}()
		if completed != nil {
			return completed, nil, nil
		}
		if requestDone == nil {
			return nil, func(result *RegisterNetworkClientResult) {
				self.end(key, result)
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-requestDone:
		}
	}
}

// Ends the request of the key, keeping its result when it succeeded.
func (self *apiClientRegistrations) end(key apiClientRegistrationKey, result *RegisterNetworkClientResult) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if result != nil && 0 < self.settings.CompletedResultCount {
		self.removeResultWithLock(key)
		copied := *result
		self.keyResults[key] = &copied
		self.resultKeys = append(self.resultKeys, key)
		for self.settings.CompletedResultCount < len(self.resultKeys) {
			self.removeResultWithLock(self.resultKeys[0])
		}
	}
	if requestDone := self.keyRequests[key]; requestDone != nil {
		close(requestDone)
		delete(self.keyRequests, key)
	}
}

func (self *apiClientRegistrations) removeResultWithLock(key apiClientRegistrationKey) {
	if _, ok := self.keyResults[key]; !ok {
		return
	}
	delete(self.keyResults, key)
	for i, resultKey := range self.resultKeys {
		if resultKey == key {
			self.resultKeys = append(self.resultKeys[:i], self.resultKeys[i+1:]...)
			break
		}
	}
}
