//go:build !ios_extension && !sidecar_page && !js && !ios && !android

package sdk

// sidecar_connected_apps_view_source_api_test.go -- the Connected apps page over an
// account's sign-in alone, as in a browser: the person's sites and changes, nothing
// of an earlier person's, and nothing left running once the page is closed.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type testApiConnectedAppsView struct {
	*SidecarConnectedAppsViewController
	t       *testing.T
	apps    *sidecarConnectedAppsOfApi
	changed chan struct{}
}

// The page as a browser opens it, for whoever api is signed in as.
func openTestApiConnectedAppsView(t *testing.T, ctx context.Context, api *Api) *testApiConnectedAppsView {
	t.Helper()
	apps := &sidecarConnectedAppsOfApi{ctx: ctx, api: api}
	view := &testApiConnectedAppsView{t: t, apps: apps, changed: make(chan struct{}, 1)}
	view.SidecarConnectedAppsViewController = newSidecarConnectedAppsViewController(ctx, newSidecarConnectedAppsCoreSource(apps.hold, api),
		newSidecarAccountRowsMember(api), defaultSidecarConnectedAppsViewSettings())
	t.Cleanup(view.Close)
	view.AddListener(testConnectedAppsViewListener(func() {
		select {
		case view.changed <- struct{}{}:
		default:
		}
	}))
	view.Start()
	return view
}

func (self *testApiConnectedAppsView) await(what string, match func(snapshot *SidecarConnectedAppsSnapshot) bool) *SidecarConnectedAppsSnapshot {
	self.t.Helper()
	ctx, cancel := context.WithTimeout(self.t.Context(), testSidecarTimeout)
	defer cancel()
	for {
		if snapshot := self.GetSnapshot(); match(snapshot) {
			return snapshot
		}
		select {
		case <-self.changed:
		case <-ctx.Done():
			self.t.Fatalf("%s was not shown: %s", what, sidecarTestJson(self.t, self.GetSnapshot()))
		}
	}
}

func (self *sidecarConnectedAppsOfApi) held() (*SidecarConnectedApps, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.apps, self.useCount
}

// Whether the last site page let go of its workers.
func (self *testApiConnectedAppsView) awaitEnded() {
	self.t.Helper()
	apps, _ := self.apps.held()
	select {
	case <-apps.ctx.Done():
	case <-time.After(testSidecarTimeout):
		self.t.Fatal("the sites are still read once nothing shows them")
	}
	if _, useCount := self.apps.held(); useCount != 0 {
		self.t.Fatalf("%d uses are left", useCount)
	}
}

func TestSidecarConnectedAppsOfASignInAlone(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	token := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	grantId := NewId()
	var revoked, sent, answer = make(chan struct{}), make(chan string, 4), make(chan struct{})
	api.setHttpGetRaw(func(_ context.Context, url string, credential string) ([]byte, error) {
		if !strings.HasSuffix(url, apiChargeGrantsPath) {
			// the names of the devices
			return []byte(`{"clients":[]}`), nil
		}
		if credential != token {
			t.Error("the sites were read with another sign-in")
		}
		select {
		case <-revoked:
			return testConnectedAppsMemberSite(grantId, true), nil
		default:
			return testConnectedAppsMemberSite(grantId, false), nil
		}
	})
	api.setHttpPostRaw(func(ctx context.Context, url string, body []byte, credential string) ([]byte, error) {
		if url != api.apiUrl+apiChargeGrantRevokePath || credential != token {
			t.Error("the change took another route or sign-in")
		}
		var args apiChargeGrantRevokeArgs
		if err := json.Unmarshal(body, &args); err != nil || args.GrantId == nil {
			t.Errorf("the change was %s", body)
			return nil, err
		}
		sent <- args.GrantId.String()
		<-answer
		close(revoked)
		return []byte(`{"grant_ids":[],"forgotten":false}`), nil
	})
	api.SetByJwt(token)
	view := openTestApiConnectedAppsView(t, ctx, api)
	view.await("the site", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.SiteCount == 1 && snapshot.Read.State == SidecarReadContent
	})
	view.OpenSite(testConnectedAppsOrigin)
	view.OpenChange(SidecarConnectedAppsRevoke)
	change := view.await("the question", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Change != nil }).Change
	if len(sent) != 0 {
		t.Fatal("a change was sent before the person confirmed it")
	}
	view.ConfirmChange(change.Id)
	view.ConfirmChange(change.Id)
	if id := <-sent; id != grantId.String() {
		t.Fatalf("took back %s", id)
	}
	close(answer)
	view.await("the change's end", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.Change != nil && snapshot.Change.StateId == SidecarConnectedAppsDone
	})
	view.await("the site without its payment", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.PayingCount == 0 && snapshot.SiteCount == 1
	})
	if len(sent) != 0 {
		t.Fatal("one confirmation sent two changes")
	}
	view.Close()
	view.awaitEnded()
}

// An end of access that did not go through leaves the site as it was and says so, and
// the person may ask again.
func TestSidecarConnectedAppsOfASignInKeepASiteWhoseChangeFailed(t *testing.T) {
	refused := `{"grant_ids":[],"forgotten":false,"error":{"code":"unavailable"}}`
	for _, act := range []string{SidecarConnectedAppsRevoke, SidecarConnectedAppsForget} {
		for name, answer := range map[string]func() ([]byte, error){
			"no answer":  func() ([]byte, error) { return nil, errors.New("the network is gone") },
			"no receipt": func() ([]byte, error) { return []byte(`{}`), nil },
			"a refusal":  func() ([]byte, error) { return []byte(refused), nil },
		} {
			t.Run(act+" with "+name, func(t *testing.T) {
				ctx, api := newTestApi(t, http.NotFoundHandler())
				grantId := NewId()
				sent := make(chan string, 4)
				api.setHttpGetRaw(func(_ context.Context, url string, _ string) ([]byte, error) {
					if !strings.HasSuffix(url, apiChargeGrantsPath) {
						return []byte(`{"clients":[]}`), nil
					}
					return testConnectedAppsMemberSite(grantId, false), nil
				})
				api.setHttpPostRaw(func(_ context.Context, _ string, body []byte, _ string) ([]byte, error) {
					sent <- string(body)
					return answer()
				})
				api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
				view := openTestApiConnectedAppsView(t, ctx, api)
				stands := func(snapshot *SidecarConnectedAppsSnapshot) bool {
					return snapshot.SiteCount == 1 && snapshot.PayingCount == 1 && snapshot.Site != nil && snapshot.Site.Paying
				}
				view.await("the site", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.SiteCount == 1 })
				view.OpenSite(testConnectedAppsOrigin)
				view.await("the site's page", stands)
				for range 2 {
					view.OpenChange(act)
					change := view.await("the question", func(snapshot *SidecarConnectedAppsSnapshot) bool {
						return snapshot.Change != nil && snapshot.Change.StateId == SidecarConnectedAppsConfirm
					}).Change
					view.ConfirmChange(change.Id)
					after := view.await("that the change is not confirmed", func(snapshot *SidecarConnectedAppsSnapshot) bool {
						return snapshot.Change != nil && snapshot.Change.StateId == SidecarConnectedAppsUnconfirmed
					})
					if !stands(after) || after.Rows.Len() != 1 {
						t.Fatalf("the site is gone although its change failed: %s", sidecarTestJson(t, after))
					}
					if len(sent) != 1 {
						t.Fatalf("one confirmation sent %d changes", len(sent))
					}
					<-sent
					view.CloseChange(change.Id)
				}
				view.await("the site as it was", func(snapshot *SidecarConnectedAppsSnapshot) bool {
					return snapshot.Change == nil && stands(snapshot)
				})
			})
		}
	}
}

// A page that is opened again reads again, and one that is closed reads nothing.
func TestSidecarConnectedAppsOfASignInEndWithTheirPage(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.setHttpGetRaw(func(_ context.Context, _ string, _ string) ([]byte, error) {
		return testConnectedAppsMemberSite(NewId(), false), nil
	})
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	view := openTestApiConnectedAppsView(t, ctx, api)
	shown := func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.SiteCount == 1 }
	view.await("the site", shown)
	first, _ := view.apps.held()
	view.Stop()
	view.awaitEnded()
	view.Start()
	view.await("the site again", shown)
	if again, useCount := view.apps.held(); again == first || useCount == 0 {
		t.Fatal("the page that is shown again has no sites of its own")
	}
	view.Close()
	view.awaitEnded()
}

// The next person of the browser sees nothing of the one before, whose page can
// not change anything any more.
func TestSidecarConnectedAppsOfAnEarlierSignIn(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	first := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	second := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)
	api.setHttpGetRaw(func(_ context.Context, _ string, _ string) ([]byte, error) {
		return testConnectedAppsMemberSite(NewId(), false), nil
	})
	api.setHttpPostRaw(func(_ context.Context, _ string, _ []byte, _ string) ([]byte, error) {
		t.Error("the page of the person before changed something")
		return []byte(`{"grant_ids":[],"forgotten":false}`), nil
	})
	api.SetByJwt(first)
	view := openTestApiConnectedAppsView(t, ctx, api)
	view.await("the site", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.SiteCount == 1 })
	view.OpenSite(testConnectedAppsOrigin)
	view.OpenChange(SidecarConnectedAppsForget)
	change := view.await("the question", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Change != nil }).Change
	api.SetByJwt(second)
	view.ConfirmChange(change.Id)
	view.await("nothing of the person before", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.Read.State == SidecarReadUnavailable && snapshot.SiteCount == 0 && snapshot.Site == nil && snapshot.Change == nil
	})
	next := openTestApiConnectedAppsView(t, ctx, api)
	next.await("the next person's own", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.SiteCount == 1 })
}
