// The OpenVPN profile calls of the api (Api.CreateProxyOpenVpnProfile,
// Api.RevokeProxyOpenVpnProfiles, and their Sync forms) against a local
// server: what each sends and what each returns, and the create's key. A new
// profile is shown only in the answer that makes it, since the server keeps
// neither its private key nor its tls-crypt-v2 key, so the create is one keyed
// operation (the server's routeidempotency "POST /network/proxy/openvpn-profile"
// records it in Postgres, in its transaction). The revoke takes no key: a
// repeat revokes nothing more. The tests name the key's header themselves
// (api_idempotency_test.go), so they also run against an sdk that sends the
// create without a key, where they fail.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const (
	proxyOpenVpnProfileTestPath       = "/network/proxy/openvpn-profile"
	proxyOpenVpnProfileTestRevokePath = "/network/proxy/openvpn-profile/revoke"
)

// One entry point of the create: the callback form the apps call, or the Sync
// form.
type proxyOpenVpnProfileTestCreate struct {
	name   string
	create func(ctx context.Context, api *Api, args *CreateProxyOpenVpnProfileArgs) (*CreateProxyOpenVpnProfileResult, error)
}

func proxyOpenVpnProfileTestCreates() []*proxyOpenVpnProfileTestCreate {
	return []*proxyOpenVpnProfileTestCreate{
		{
			name: "CreateProxyOpenVpnProfile",
			create: func(ctx context.Context, api *Api, args *CreateProxyOpenVpnProfileArgs) (*CreateProxyOpenVpnProfileResult, error) {
				callback, results := connect.NewBlockingApiCallback[*CreateProxyOpenVpnProfileResult](ctx)
				api.CreateProxyOpenVpnProfile(args, callback)
				// a retry inside the call waits a second
				// (connect.DefaultIdempotentOperationSettings)
				select {
				case result := <-results:
					return result.Result, result.Error
				case <-time.After(time.Minute):
					return nil, errors.New("the new profile never called back")
				}
			},
		},
		{
			name: "CreateProxyOpenVpnProfileSync",
			create: func(ctx context.Context, api *Api, args *CreateProxyOpenVpnProfileArgs) (*CreateProxyOpenVpnProfileResult, error) {
				return api.CreateProxyOpenVpnProfileSync(args)
			},
		},
	}
}

// One entry point of the revoke.
type proxyOpenVpnProfileTestRevoke struct {
	name   string
	revoke func(ctx context.Context, api *Api, args *RevokeProxyOpenVpnProfilesArgs) (*RevokeProxyOpenVpnProfilesResult, error)
}

func proxyOpenVpnProfileTestRevokes() []*proxyOpenVpnProfileTestRevoke {
	return []*proxyOpenVpnProfileTestRevoke{
		{
			name: "RevokeProxyOpenVpnProfiles",
			revoke: func(ctx context.Context, api *Api, args *RevokeProxyOpenVpnProfilesArgs) (*RevokeProxyOpenVpnProfilesResult, error) {
				callback, results := connect.NewBlockingApiCallback[*RevokeProxyOpenVpnProfilesResult](ctx)
				api.RevokeProxyOpenVpnProfiles(args, callback)
				select {
				case result := <-results:
					return result.Result, result.Error
				case <-time.After(time.Minute):
					return nil, errors.New("the revoke never called back")
				}
			},
		},
		{
			name: "RevokeProxyOpenVpnProfilesSync",
			revoke: func(ctx context.Context, api *Api, args *RevokeProxyOpenVpnProfilesArgs) (*RevokeProxyOpenVpnProfilesResult, error) {
				return api.RevokeProxyOpenVpnProfilesSync(args)
			},
		},
	}
}

// A request as the test server read it.
type proxyOpenVpnProfileTestRequest struct {
	method string
	path   string
	// the request carried the network credential the api holds
	networkCredential bool
	key               string
	body              map[string]any
}

// A test api signed in with the network credential, whose server reads each
// request to path and answers it with answer; any other path is 404.
func newProxyOpenVpnProfileTestApi(t *testing.T, path string, answer string) (context.Context, *Api, chan *proxyOpenVpnProfileTestRequest) {
	t.Helper()
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	requests := make(chan *proxyOpenVpnProfileTestRequest, 16)
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		request := &proxyOpenVpnProfileTestRequest{
			method:            r.Method,
			path:              r.URL.Path,
			networkCredential: r.Header.Get("Authorization") == "Bearer "+networkJwt,
			key:               r.Header.Get(apiIdempotencyTestKeyHeader),
		}
		if err := json.NewDecoder(r.Body).Decode(&request.body); err != nil {
			t.Errorf("%s: unreadable body: %v", path, err)
		}
		requests <- request
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprint(w, answer)
	}))
	api.SetByJwt(networkJwt)
	return ctx, api, requests
}

// The one request a call sent: a POST to path with the network credential and
// exactly wantBody.
func requireProxyOpenVpnProfileTestRequest(t *testing.T, name string, requests chan *proxyOpenVpnProfileTestRequest, path string, wantBody map[string]any) *proxyOpenVpnProfileTestRequest {
	t.Helper()
	var request *proxyOpenVpnProfileTestRequest
	select {
	case request = <-requests:
	default:
		t.Errorf("%s: the server read no request", name)
		return nil
	}
	select {
	case extra := <-requests:
		t.Errorf("%s: the server read a second request: %+v", name, extra)
	default:
	}
	if request.method != http.MethodPost || request.path != path {
		t.Errorf("%s: %s %s, want POST %s", name, request.method, request.path, path)
	}
	if !request.networkCredential {
		t.Errorf("%s: the request did not carry the network credential", name)
	}
	if !reflect.DeepEqual(request.body, wantBody) {
		t.Errorf("%s: body %v, want %v", name, request.body, wantBody)
	}
	return request
}

// A new profile is asked for with the proxy, and with transport and
// revoke_previous only when set; the call returns the profile with every
// field, when the one used until now stops, or the refusal. The create carries
// an idempotency key.
func TestCreateProxyOpenVpnProfileCallRoundTrip(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	for _, create := range proxyOpenVpnProfileTestCreates() {
		for _, c := range []struct {
			name     string
			args     *CreateProxyOpenVpnProfileArgs
			wantBody map[string]any
			answer   string
			check    func(t *testing.T, name string, result *CreateProxyOpenVpnProfileResult)
		}{
			{
				name:     "a tcp profile that ends the one used until now",
				args:     &CreateProxyOpenVpnProfileArgs{ClientId: clientId, Transport: OpenVpnTransportTcp, RevokePrevious: true},
				wantBody: map[string]any{"client_id": testOpenVpnClientId, "transport": "tcp", "revoke_previous": true},
				// the profile used until now ended now
				answer: `{"openvpn_profile": ` + testOpenVpnProfileJson + `}`,
				check: func(t *testing.T, name string, result *CreateProxyOpenVpnProfileResult) {
					if result.Error != nil || result.PreviousExpireTime != nil {
						t.Errorf("%s: error %+v, previous expire time %v; want neither", name, result.Error, result.PreviousExpireTime)
					}
					testAssertFullOpenVpnProfile(t, result.OpenVpnProfile)
				},
			},
			{
				name:     "a profile on the transport used until now",
				args:     &CreateProxyOpenVpnProfileArgs{ClientId: clientId},
				wantBody: map[string]any{"client_id": testOpenVpnClientId},
				answer:   `{"openvpn_profile": ` + testOpenVpnProfileJson + `, "previous_expire_time": "2027-01-09T18:22:05.123456Z"}`,
				check: func(t *testing.T, name string, result *CreateProxyOpenVpnProfileResult) {
					if result.Error != nil || result.PreviousExpireTime == nil {
						t.Errorf("%s: error %+v, previous expire time %v; want no error and when the previous profile stops", name, result.Error, result.PreviousExpireTime)
					}
					testAssertFullOpenVpnProfile(t, result.OpenVpnProfile)
				},
			},
			{
				name:     "a refusal",
				args:     &CreateProxyOpenVpnProfileArgs{ClientId: clientId},
				wantBody: map[string]any{"client_id": testOpenVpnClientId},
				answer:   `{"error": {"rate_limited": true, "message": "synthetic"}}`,
				check: func(t *testing.T, name string, result *CreateProxyOpenVpnProfileResult) {
					if result.OpenVpnProfile != nil || result.Error == nil || !result.Error.RateLimited || result.Error.Message != "synthetic" {
						t.Errorf("%s: result %+v, error %+v; want the rate limit's refusal and no profile", name, result, result.Error)
					}
				},
			},
		} {
			name := create.name + ": " + c.name
			ctx, api, requests := newProxyOpenVpnProfileTestApi(t, proxyOpenVpnProfileTestPath, c.answer)
			result, err := create.create(ctx, api, c.args)
			if err != nil || result == nil {
				t.Errorf("%s: result %v, err %v", name, result, err)
				continue
			}
			c.check(t, name, result)
			if request := requireProxyOpenVpnProfileTestRequest(t, name, requests, proxyOpenVpnProfileTestPath, c.wantBody); request != nil && request.key == "" {
				t.Errorf("%s: the create carried no idempotency key", name)
			}
		}
	}
}

// A revoke names the proxy, and the profile when it revokes only one; the call
// returns the profiles it revoked, or the refusal.
func TestRevokeProxyOpenVpnProfilesCallRoundTrip(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	profileId, err := ParseId(testOpenVpnProfileId)
	if err != nil {
		t.Fatal(err)
	}
	revokedIds := func(result *RevokeProxyOpenVpnProfilesResult) []string {
		ids := []string{}
		if result.RevokedProfileIds != nil {
			for i := 0; i < result.RevokedProfileIds.Len(); i += 1 {
				ids = append(ids, result.RevokedProfileIds.Get(i).String())
			}
		}
		return ids
	}
	for _, revoke := range proxyOpenVpnProfileTestRevokes() {
		for _, c := range []struct {
			name     string
			args     *RevokeProxyOpenVpnProfilesArgs
			wantBody map[string]any
			answer   string
			check    func(t *testing.T, name string, result *RevokeProxyOpenVpnProfilesResult)
		}{
			{
				name:     "one profile",
				args:     &RevokeProxyOpenVpnProfilesArgs{ClientId: clientId, ProfileId: profileId},
				wantBody: map[string]any{"client_id": testOpenVpnClientId, "profile_id": testOpenVpnProfileId},
				answer:   `{"revoked_profile_ids": ["` + testOpenVpnProfileId + `"]}`,
				check: func(t *testing.T, name string, result *RevokeProxyOpenVpnProfilesResult) {
					if ids := revokedIds(result); result.Error != nil || !reflect.DeepEqual(ids, []string{testOpenVpnProfileId}) {
						t.Errorf("%s: revoked %v, error %+v; want the one profile", name, ids, result.Error)
					}
				},
			},
			{
				name:     "every profile",
				args:     &RevokeProxyOpenVpnProfilesArgs{ClientId: clientId},
				wantBody: map[string]any{"client_id": testOpenVpnClientId},
				answer:   `{"revoked_profile_ids": ["` + testOpenVpnProfileId + `", "` + testOpenVpnReplacedProfileId + `"]}`,
				check: func(t *testing.T, name string, result *RevokeProxyOpenVpnProfilesResult) {
					if ids := revokedIds(result); result.Error != nil || !reflect.DeepEqual(ids, []string{testOpenVpnProfileId, testOpenVpnReplacedProfileId}) {
						t.Errorf("%s: revoked %v, error %+v; want both profiles", name, ids, result.Error)
					}
				},
			},
			{
				name:     "a refusal",
				args:     &RevokeProxyOpenVpnProfilesArgs{ClientId: clientId, ProfileId: profileId},
				wantBody: map[string]any{"client_id": testOpenVpnClientId, "profile_id": testOpenVpnProfileId},
				answer:   `{"revoked_profile_ids": [], "error": {"message": "Not an OpenVPN profile of this proxy."}}`,
				check: func(t *testing.T, name string, result *RevokeProxyOpenVpnProfilesResult) {
					if ids := revokedIds(result); result.Error == nil || result.Error.Message != "Not an OpenVPN profile of this proxy." || len(ids) != 0 {
						t.Errorf("%s: revoked %v, error %+v; want the refusal and nothing revoked", name, ids, result.Error)
					}
				},
			},
		} {
			name := revoke.name + ": " + c.name
			ctx, api, requests := newProxyOpenVpnProfileTestApi(t, proxyOpenVpnProfileTestRevokePath, c.answer)
			result, err := revoke.revoke(ctx, api, c.args)
			if err != nil || result == nil {
				t.Errorf("%s: result %v, err %v", name, result, err)
				continue
			}
			c.check(t, name, result)
			requireProxyOpenVpnProfileTestRequest(t, name, requests, proxyOpenVpnProfileTestRevokePath, c.wantBody)
		}
	}
}

// Profile n of the test server: its id, and the answer that makes it, with
// every field and n's own file and keys.
func proxyOpenVpnProfileTestId(n int) string {
	return fmt.Sprintf("0193d6b4-0000-7000-8000-%012d", n)
}

func proxyOpenVpnProfileTestAnswer(n int) string {
	return fmt.Sprintf(`{"openvpn_profile": {
		"profile_id": %q,
		"server_name": "proxy-1.example",
		"port": 7134,
		"transport": "udp",
		"create_time": "2026-12-10T18:22:05.123456Z",
		"ovpn": "synthetic profile %d",
		"ca_cert": "synthetic-ca",
		"client_cert": "synthetic-cert-%d",
		"client_key": "synthetic-key-%d",
		"tls_crypt_v2_key": "synthetic-tls-crypt-v2-%d",
		"verify_x509_name": "urnetwork-openvpn",
		"data_cipher": "AES-256-GCM",
		"tls_version_min": "1.3"
	}}`, proxyOpenVpnProfileTestId(n), n, n, n, n)
}

// The result holds profile n, with its file and its secret keys.
func requireProxyOpenVpnProfileTestProfile(t *testing.T, name string, result *CreateProxyOpenVpnProfileResult, n int) {
	t.Helper()
	if result == nil || result.Error != nil || result.OpenVpnProfile == nil || result.OpenVpnProfile.ProfileId == nil {
		t.Errorf("%s: result %+v, want profile %d", name, result, n)
		return
	}
	profile := result.OpenVpnProfile
	if profile.ProfileId.String() != proxyOpenVpnProfileTestId(n) ||
		profile.Ovpn != fmt.Sprintf("synthetic profile %d", n) ||
		profile.ClientKey != fmt.Sprintf("synthetic-key-%d", n) ||
		profile.TlsCryptV2Key != fmt.Sprintf("synthetic-tls-crypt-v2-%d", n) {
		t.Errorf("%s: profile %s (file %q, key %q, tls-crypt-v2 key %q), want profile %d whole", name, profile.ProfileId, profile.Ovpn, profile.ClientKey, profile.TlsCryptV2Key, n)
	}
}

// The root cause: a new profile is shown once, so a create whose answer is
// lost must get that answer back rather than make another. The test server
// deduplicates as the server's record does: a new key makes a profile and
// records its answer, and a repeat of the key gets the recorded answer
// (Idempotent-Replayed); a request without a key makes a profile every time.
// The call's first request makes profile 1 and its answer is lost (the server
// closes the connection). The call sends the request again under its key (the
// transport resends it, and the operation retries while the outcome is
// unknown) and returns profile 1 whole, and the server made no second profile.
// The call made again, as a user who tries again makes it, is a new operation
// with a new key, and makes profile 2. Without the key, the transport's resend
// makes profile 2 and the call returns it, and with revoke_previous profile 2
// revokes profile 1, whose keys went with the lost answer.
func TestCreateProxyOpenVpnProfileLostAnswerIsReplayedWithItsKey(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	for _, create := range proxyOpenVpnProfileTestCreates() {
		func() {
			var stateLock sync.Mutex
			keys := []string{}
			keyAnswers := map[string]string{}
			profileCount := 0
			counts := func() (int, []string) {
				stateLock.Lock()
				defer stateLock.Unlock()
				return profileCount, append([]string{}, keys...)
			}
			ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != proxyOpenVpnProfileTestPath {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				io.Copy(io.Discard, r.Body)
				key := r.Header.Get(apiIdempotencyTestKeyHeader)
				stateLock.Lock()
				keys = append(keys, key)
				first := len(keys) == 1
				answer, replayed := keyAnswers[key]
				if !replayed || key == "" {
					replayed = false
					profileCount += 1
					answer = proxyOpenVpnProfileTestAnswer(profileCount)
					if key != "" {
						keyAnswers[key] = answer
					}
				}
				stateLock.Unlock()
				if first {
					// made and recorded, then the answer is lost
					connection, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					connection.Close()
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				if replayed {
					w.Header().Set("Idempotent-Replayed", "true")
				}
				fmt.Fprint(w, answer)
			}))
			api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
			args := &CreateProxyOpenVpnProfileArgs{ClientId: clientId, RevokePrevious: true}

			result, err := create.create(ctx, api, args)
			if err != nil {
				t.Errorf("%s: the create whose answer was lost failed: %v", create.name, err)
				return
			}
			requireProxyOpenVpnProfileTestProfile(t, create.name+": the create whose answer was lost", result, 1)
			if made, seen := counts(); made != 1 {
				t.Errorf("%s: the server made %d profiles under keys %q, want the one the lost answer held", create.name, made, seen)
			}

			result, err = create.create(ctx, api, args)
			if err != nil {
				t.Errorf("%s: the create made again failed: %v", create.name, err)
				return
			}
			requireProxyOpenVpnProfileTestProfile(t, create.name+": the create made again", result, 2)
			made, seen := counts()
			if made != 2 || len(seen) != 3 || seen[0] == "" || seen[1] != seen[0] || seen[2] == "" || seen[2] == seen[0] {
				t.Errorf("%s: %d profiles under keys %q, want the retry inside the call to repeat its key and the create made again to carry a new one", create.name, made, seen)
			}
		}()
	}
}

// A create whose outcome is still unknown when its deadline allows no retry
// fails as its operation's failure and sends nothing more under its key:
// another copy is in progress, and the server asks for the retry an hour
// later, past the call's deadline (the strategy's request budget), so the
// order is the server's answer, not a timing. A user who tries again makes a
// new operation, with a new key.
func TestCreateProxyOpenVpnProfileReportsAnUnknownOutcomeAsFailed(t *testing.T) {
	clientId, err := ParseId(testOpenVpnClientId)
	if err != nil {
		t.Fatal(err)
	}
	for _, create := range proxyOpenVpnProfileTestCreates() {
		func() {
			keys := &apiIdempotencyTestKeys{}
			ctx, api := newApiIdempotencyMessageTestApi(t, proxyOpenVpnProfileTestPath, func(w http.ResponseWriter, r *http.Request) {
				if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
					w.Header().Set("Retry-After", "3600")
					apiIdempotencyMessageTestInProgress(w)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, proxyOpenVpnProfileTestAnswer(1))
			})
			if time.Hour <= api.idempotentOperationSettings.Timeout {
				t.Fatalf("the call's deadline is %s from its start, want it before the server's retry", api.idempotentOperationSettings.Timeout)
			}
			args := &CreateProxyOpenVpnProfileArgs{ClientId: clientId}

			if _, err := create.create(ctx, api, args); !errors.Is(err, connect.ErrIdempotentOperationFailed) {
				t.Errorf("%s: the create whose outcome stayed unknown ended with %v", create.name, err)
				return
			}
			result, err := create.create(ctx, api, args)
			if err != nil {
				t.Errorf("%s: the create made again failed: %v", create.name, err)
				return
			}
			requireProxyOpenVpnProfileTestProfile(t, create.name+": the create made again", result, 1)
			if seen := keys.seen(); len(seen) != 2 || seen[0] == "" || seen[1] == "" || seen[1] == seen[0] {
				t.Errorf("%s: keys %q, want one request with the failed create's key and a new key on the create made again", create.name, seen)
			}
		}()
	}
}
