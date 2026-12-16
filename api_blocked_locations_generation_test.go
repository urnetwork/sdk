package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

type blockedLocationsTestRoute struct {
	name   string
	method string
	path   string
	call   func(*Api, *Id, func(error))
}

var blockedLocationsTestTimeout = testingScaled(15 * time.Second)

var blockedLocationsTestRoutes = []blockedLocationsTestRoute{
	{"list", http.MethodGet, "/network/blocked-locations", func(api *Api, _ *Id, done func(error)) {
		api.GetNetworkBlockedLocations(connect.NewApiCallback(func(_ *GetNetworkBlockedLocationsResult, err error) { done(err) }))
	}},
	{"block", http.MethodPost, "/network/block-location", func(api *Api, id *Id, done func(error)) {
		api.NetworkBlockLocation(&NetworkBlockLocationArgs{LocationId: id}, connect.NewApiCallback(func(_ *NetworkBlockLocationResult, err error) { done(err) }))
	}},
	{"unblock", http.MethodPost, "/network/unblock-location", func(api *Api, id *Id, done func(error)) {
		api.NetworkUnblockLocation(&NetworkUnblockLocationArgs{LocationId: id}, connect.NewApiCallback(func(_ *NetworkUnblockLocationResult, err error) { done(err) }))
	}},
}

func newBlockedLocationsTestApi(t *testing.T) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://blocked-locations.example")
	t.Cleanup(api.Close)
	return api
}

func (route blockedLocationsTestRoute) installTransport(api *Api, raw func(context.Context, string, []byte, string) ([]byte, error)) {
	if route.method == http.MethodPost {
		api.setHttpPostRaw(raw)
	} else {
		api.setHttpGetRaw(func(ctx context.Context, url string, byJwt string) ([]byte, error) {
			return raw(ctx, url, nil, byJwt)
		})
	}
}

func (route blockedLocationsTestRoute) request(api *Api, credential blockedLocationsCredential) func() error {
	url := api.apiUrl + route.path
	if route.method == http.MethodPost {
		raw := api.blockedLocationsPostRaw(credential)
		return func() error {
			_, err := raw(api.ctx, url, []byte(`{}`), credential.byJwt)
			return err
		}
	}
	raw := api.blockedLocationsGetRaw(credential)
	return func() error {
		_, err := raw(api.ctx, url, credential.byJwt)
		return err
	}
}

func (route blockedLocationsTestRoute) invoke(t *testing.T, api *Api) error {
	t.Helper()
	done := make(chan error, 1)
	route.call(api, NewId(), func(err error) { done <- err })
	return blockedLocationsTestResult(t, done)
}

func blockedLocationsTestResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(blockedLocationsTestTimeout):
		t.Fatal("the blocked locations call did not complete")
		return nil
	}
}

func TestBlockedLocationsSendCapturedCredential(t *testing.T) {
	for _, route := range blockedLocationsTestRoutes {
		t.Run(route.name, func(t *testing.T) {
			api := newBlockedLocationsTestApi(t)
			admin := credentialTestNetworkJwt(t, credentialTestNetworkId)
			client := credentialTestClientJwt(t, credentialTestNetworkId, "blocked-locations")
			api.SetByJwt(admin)
			installTestDeviceByJwt(t, api, nil, client, nil)
			id := NewId()

			route.installTransport(api, func(_ context.Context, url string, body []byte, byJwt string) ([]byte, error) {
				if url != api.apiUrl+route.path {
					t.Error("the call used another route")
				}
				if route.method == http.MethodGet {
					if byJwt != client {
						t.Error("the list did not send the device client credential")
					}
					return []byte(`{"blocked_locations":[]}`), nil
				}
				var args struct {
					LocationId *Id `json:"location_id"`
				}
				if err := json.Unmarshal(body, &args); err != nil || args.LocationId == nil || args.LocationId.Cmp(id) != 0 {
					t.Error("the write changed its location argument")
				}
				if byJwt != admin {
					t.Error("the write did not send the kept network credential")
				}
				return []byte(`{}`), nil
			})
			done := make(chan error, 1)
			route.call(api, id, func(err error) { done <- err })
			if err := blockedLocationsTestResult(t, done); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBlockedLocationsRefuseStaleInvocation(t *testing.T) {
	for _, route := range blockedLocationsTestRoutes {
		for _, sameBearer := range []bool{false, true} {
			name := route.name + "/replacement"
			if sameBearer {
				name = route.name + "/same bearer after round trip"
			}
			t.Run(name, func(t *testing.T) {
				api := newBlockedLocationsTestApi(t)
				original := credentialTestNetworkJwt(t, credentialTestNetworkId)
				api.SetByJwt(original)
				route.installTransport(api, func(context.Context, string, []byte, string) ([]byte, error) {
					t.Error("a stale invocation reached transport")
					return nil, errors.New("unexpected transport")
				})
				credential := api.blockedLocationsCredential(route.method == http.MethodPost)
				run := route.request(api, credential)
				api.SetByJwt(credentialTestNetworkJwt(t, NewId().String()))
				if sameBearer {
					api.SetByJwt(original)
				}
				if err := run(); !errors.Is(err, errBlockedLocationsCredentialChanged) {
					t.Fatalf("the obsolete request returned %v", err)
				}
			})
		}
	}
}

func TestBlockedLocationsAdmissionFollowsRequestPreparation(t *testing.T) {
	for _, route := range blockedLocationsTestRoutes {
		t.Run(route.name, func(t *testing.T) {
			api := newBlockedLocationsTestApi(t)
			api.SetClientInfo(NewClientInfo("linux", "2026.12.06-1"))
			info := api.connectClientInfo()
			if info.DeviceType != "linux" {
				t.Fatal("the fixture requires distinct client metadata")
			}
			original := credentialTestNetworkJwt(t, credentialTestNetworkId)
			api.SetByJwt(original)
			route.installTransport(api, func(context.Context, string, []byte, string) ([]byte, error) {
				t.Error("the replacement raced past transport admission")
				return nil, errors.New("unexpected transport")
			})
			admin := route.method == http.MethodPost
			credential := api.blockedLocationsCredential(admin)
			admit := func(ctx context.Context) error {
				if connect.ClientInfoFromContext(ctx) != info {
					t.Error("admission ran before request preparation")
				}
				api.SetByJwt(original)
				return api.admitBlockedLocationsRequest(ctx, credential, admin)
			}
			url := api.apiUrl + route.path
			var err error
			if admin {
				_, err = api.getHttpPostRawWithAdmission(admit, credential.networkGeneration)(api.ctx, url, []byte(`{}`), credential.byJwt)
			} else {
				_, err = api.getHttpGetRawWithAdmission(admit, credential.networkGeneration)(api.ctx, url, credential.byJwt)
			}
			if !errors.Is(err, errBlockedLocationsCredentialChanged) {
				t.Fatalf("admission returned %v after equal-byte sign-in replacement", err)
			}
		})
	}
}

func TestBlockedLocationsSeparateClientAndAdminGenerations(t *testing.T) {
	api := newBlockedLocationsTestApi(t)
	admin := credentialTestNetworkJwt(t, credentialTestNetworkId)
	client := credentialTestClientJwt(t, credentialTestNetworkId, "blocked-locations")
	api.SetByJwt(admin)
	owner := installTestDeviceByJwt(t, api, nil, client, nil)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		t.Error("a request from the previous client generation reached transport")
		return nil, errors.New("unexpected transport")
	})
	api.setHttpPostRaw(func(_ context.Context, _ string, _ []byte, byJwt string) ([]byte, error) {
		if byJwt != admin {
			t.Error("a device update replaced the admin credential")
		}
		return []byte(`{}`), nil
	})
	listCredential := api.blockedLocationsCredential(false)
	postCredential := api.blockedLocationsCredential(true)
	list := blockedLocationsTestRoutes[0].request(api, listCredential)
	post := blockedLocationsTestRoutes[1].request(api, postCredential)

	if updated, err := api.replaceDeviceByJwt(owner, client, nil, nil); err != nil || !updated {
		t.Fatalf("the fixture could not replace the device credential: %v", err)
	}
	if err := list(); !errors.Is(err, errBlockedLocationsCredentialChanged) {
		t.Fatalf("the list returned %v after the device generation changed", err)
	}
	if err := post(); err != nil {
		t.Fatalf("the device-only update invalidated the admin request: %v", err)
	}
}

func TestBlockedLocationsMissingAdminNeverUsesLaterSignIn(t *testing.T) {
	for _, route := range blockedLocationsTestRoutes[1:] {
		t.Run(route.name, func(t *testing.T) {
			api := newBlockedLocationsTestApi(t)
			api.SetByJwt(credentialTestClientJwt(t, credentialTestNetworkId, "client-only"))
			route.installTransport(api, func(context.Context, string, []byte, string) ([]byte, error) {
				t.Error("an invocation without admin authority reached transport")
				return nil, errors.New("unexpected transport")
			})
			done := make(chan error, 1)
			route.call(api, NewId(), func(err error) { done <- err })
			if err := blockedLocationsTestResult(t, done); !errors.Is(err, ErrNetworkCredentialRequired) {
				t.Fatalf("the client-only invocation returned %v", err)
			}
			run := route.request(api, api.blockedLocationsCredential(true))
			api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
			if err := run(); !errors.Is(err, ErrNetworkCredentialRequired) {
				t.Fatalf("the invocation borrowed a later admin sign-in: %v", err)
			}
		})
	}
}

func TestBlockedLocationsWriteRefusesChangedAdminBearerWithinGeneration(t *testing.T) {
	api := newBlockedLocationsTestApi(t)
	api.networkRenewer.clock = newRenewalTestClock()
	api.networkRenewer.draw = func(string) float64 { return 1 }
	expiry := renewalTestBaseTime.Add(30 * 24 * time.Hour)
	admin := renewalTestNetworkJwt(t, renewalTestBaseTime, expiry, "original")
	client := credentialTestClientJwt(t, credentialTestNetworkId, "blocked-locations")
	api.SetByJwt(admin)
	store := newRenewalTestLocalState(t, t.TempDir(), admin, client)
	installTestDeviceByJwt(t, api, store, client, store.GetInstanceId())
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("an invocation with a superseded admin bearer reached transport")
		return nil, errors.New("unexpected transport")
	})
	credential := api.blockedLocationsCredential(true)
	run := blockedLocationsTestRoutes[1].request(api, credential)
	target, ok := api.currentNetworkRenewalTarget()
	if !ok || target.store != store || credential.byJwt != admin || target.generation != credential.networkGeneration {
		t.Fatal("the fixture did not install the persisted network credential")
	}
	renewed := renewalTestNetworkJwt(t, renewalTestBaseTime.Add(time.Hour), expiry.Add(time.Hour), "renewed")
	kept, committed, err := api.commitNetworkRenewal(target, renewed)
	if err != nil || !committed || kept != renewed || api.sessionCredentialGeneration() != credential.networkGeneration {
		t.Fatalf("the fixture did not commit an in-place renewal: %v", err)
	}
	if err := run(); !errors.Is(err, errBlockedLocationsCredentialChanged) {
		t.Fatalf("the write returned %v after its admin bearer changed", err)
	}
}

func TestBlockedLocationsAPIOnlyRenewalUsesKeptAdmin(t *testing.T) {
	const renewalDelay = 15 * 24 * time.Hour
	list := blockedLocationsTestRoutes[0]
	for _, route := range blockedLocationsTestRoutes[1:] {
		t.Run(route.name, func(t *testing.T) {
			api := newBlockedLocationsTestApi(t)
			clock := newRenewalTestClock()
			api.networkRenewer.clock = clock
			api.networkRenewer.draw = func(string) float64 { return 1 }
			renewalFinished := make(chan struct{}, 1)
			api.networkRenewer.testingAfterRenew = func() { renewalFinished <- struct{}{} }
			original := renewalTestRenewedJwt(t, renewalTestBaseTime, "original")
			renewed := renewalTestRenewedJwt(t, renewalTestBaseTime.Add(renewalDelay), "renewed")
			store := newRenewalTestLocalState(t, t.TempDir(), original, "")
			rejection := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "synthetic unauthorized"}
			oldSent := make(chan struct{}, 1)
			releaseOld := make(chan struct{})
			finishOld := sync.OnceFunc(func() { close(releaseOld) })
			t.Cleanup(finishOld)
			api.setHttpPostRaw(func(ctx context.Context, url string, _ []byte, byJwt string) ([]byte, error) {
				switch url {
				case api.apiUrl + "/auth/network-refresh":
					if byJwt != original {
						t.Error("renewal used a different network bearer")
					}
					return []byte(renewalTestReplyJwt(renewed)), nil
				case api.apiUrl + route.path:
					if byJwt == original {
						oldSent <- struct{}{}
						select {
						case <-releaseOld:
							return nil, rejection
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					if byJwt != renewed {
						t.Error("the write did not send the renewed network bearer")
					}
					return nil, rejection
				default:
					t.Error("an unexpected request reached the fixture")
					return nil, errors.New("unexpected route")
				}
			})
			list.installTransport(api, func(_ context.Context, url string, _ []byte, byJwt string) ([]byte, error) {
				if url != api.apiUrl+list.path || byJwt != original {
					t.Error("the list did not keep its established Client bearer")
				}
				return []byte(`{"blocked_locations":[]}`), nil
			})
			api.SetByJwt(original)
			api.SetNetworkCredentialStore(store)
			credential := api.blockedLocationsCredential(true)
			if credential.byJwt != original {
				t.Fatal("initial admin authority was not installed")
			}
			queued := route.request(api, credential)
			queuedList := list.request(api, api.blockedLocationsCredential(false))
			oldResult := make(chan error, 1)
			route.call(api, NewId(), func(err error) { oldResult <- err })
			select {
			case <-oldSent:
			case <-time.After(blockedLocationsTestTimeout):
				t.Fatal("the original write did not reach transport")
			}
			clock.requireArmed(t, renewalDelay)
			clock.Advance(renewalDelay)
			select {
			case <-renewalFinished:
			case <-time.After(blockedLocationsTestTimeout):
				t.Fatal("the network renewer did not finish")
			}
			current := api.blockedLocationsCredential(true)
			if current.byJwt != renewed || store.GetByJwt() != renewed || current.networkGeneration != credential.networkGeneration ||
				api.GetByJwt() != original || api.networkCredential() != original {
				t.Fatal("the API-only renewal did not split the kept and primary bearers within the same generation")
			}
			finishOld()
			if err := blockedLocationsTestResult(t, oldResult); !errors.Is(err, rejection) {
				t.Fatalf("the old transport rejection was not returned: %v", err)
			}
			if api.blockedLocationsCredential(true) != current || store.GetByJwt() != renewed || api.HasAccountSignInNotice() {
				t.Fatal("the old 401 affected the renewed network credential")
			}
			if err := queued(); !errors.Is(err, errBlockedLocationsCredentialChanged) {
				t.Fatalf("pre-renewal write returned %v", err)
			}
			if err := queuedList(); err != nil {
				t.Fatalf("network renewal changed the queued Client read: %v", err)
			}
			if err := route.invoke(t, api); !errors.Is(err, rejection) {
				t.Fatalf("the renewed admin's rejection was not returned: %v", err)
			}
			if target, tracked := api.networkRequestTarget(renewed); tracked || target.byJwt != "" ||
				store.GetByJwt() != "" || !api.HasAccountSignInNotice() {
				t.Fatal("the 401 did not retire the kept network bearer and its durable copy")
			}
			if err := route.invoke(t, api); !errors.Is(err, ErrNetworkCredentialRequired) {
				t.Fatalf("the write reused the old primary bearer after rejection: %v", err)
			}
			if err := list.invoke(t, api); err != nil {
				t.Fatalf("network rejection changed the Client read: %v", err)
			}
		})
	}
}

func TestBlockedLocationsAPIKey401PreservesDeviceClient(t *testing.T) {
	api := newBlockedLocationsTestApi(t)
	key := apiKeyPrefix + "blocked-locations-fixture"
	client := credentialTestClientJwt(t, credentialTestNetworkId, "blocked-locations")
	api.SetByJwt(key)
	installTestDeviceByJwt(t, api, nil, client, nil)
	rejection := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "synthetic unauthorized"}
	block := blockedLocationsTestRoutes[1]
	block.installTransport(api, func(_ context.Context, url string, _ []byte, byJwt string) ([]byte, error) {
		if url != api.apiUrl+block.path || byJwt != key {
			t.Error("the AppAdmin route did not carry the API key")
		}
		return nil, rejection
	})
	if err := block.invoke(t, api); !errors.Is(err, rejection) {
		t.Fatalf("the API key rejection was not returned: %v", err)
	}
	if api.HasNetworkCredential() || api.GetByJwt() != client || !api.HasAccountSignInNotice() {
		t.Fatal("the key rejection did not retire only the AppAdmin authority")
	}
	if err := block.invoke(t, api); !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Fatalf("block after rejected API key returned %v", err)
	}
	list := blockedLocationsTestRoutes[0]
	list.installTransport(api, func(_ context.Context, url string, _ []byte, byJwt string) ([]byte, error) {
		if url != api.apiUrl+list.path || byJwt != client {
			t.Error("the list did not retain the device client after the API key rejection")
		}
		return []byte(`{"blocked_locations":[]}`), nil
	})
	if err := list.invoke(t, api); err != nil {
		t.Fatal(err)
	}
}

func TestBlockedLocationsAttributeRejectionToInvokingSignIn(t *testing.T) {
	for _, route := range blockedLocationsTestRoutes {
		for _, replace := range []bool{false, true} {
			name := route.name + "/current sign-in"
			if replace {
				name = route.name + "/equal-byte replacement"
			}
			t.Run(name, func(t *testing.T) {
				api := newBlockedLocationsTestApi(t)
				original := credentialTestNetworkJwt(t, credentialTestNetworkId)
				api.SetByJwt(original)
				sent := make(chan string, 1)
				release := make(chan struct{})
				finish := sync.OnceFunc(func() { close(release) })
				t.Cleanup(finish)
				rejection := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "synthetic unauthorized"}
				route.installTransport(api, func(ctx context.Context, _ string, _ []byte, byJwt string) ([]byte, error) {
					sent <- byJwt
					select {
					case <-release:
						return nil, rejection
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				})
				done := make(chan error, 1)
				route.call(api, NewId(), func(err error) { done <- err })
				select {
				case byJwt := <-sent:
					if byJwt != original {
						t.Fatal("the admitted call sent a different credential")
					}
				case <-time.After(blockedLocationsTestTimeout):
					t.Fatal("the admitted call did not reach its in-process transport")
				}
				if replace {
					api.SetByJwt(original)
				}
				finish()
				if err := blockedLocationsTestResult(t, done); !errors.Is(err, rejection) {
					t.Fatalf("the callback did not report the transport rejection: %v", err)
				}
				if replace {
					if api.GetByJwt() != original || !api.HasNetworkCredential() {
						t.Fatal("an old rejection cleared the replacement sign-in")
					}
				} else if api.GetByJwt() != "" || api.HasNetworkCredential() {
					t.Fatal("the current sign-in retained its rejected credential")
				}
			})
		}
	}
}
