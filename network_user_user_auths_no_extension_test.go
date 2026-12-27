//go:build !ios_extension

// The tests of network_user_user_auths_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of network_user_user_auths_test.go
// builds there.
package sdk

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestNetworkUserViewControllerKeepsUserAuths(t *testing.T) {
	ctx, api := newTestApiForURL(t, "http://unused.invalid")
	// GET /network/user administers the account, so it carries the network
	// credential
	api.SetByJwt("synthetic-network-credential")
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if !strings.HasSuffix(requestUrl, "/network/user") {
			return nil, fmt.Errorf("unexpected request %s", requestUrl)
		}
		return []byte(networkUserAddedEmailResponse(NewId())), nil
	})

	vc := NewNetworkUserViewControllerWithApi(ctx, api)
	t.Cleanup(vc.Close)
	changed := make(chan struct{}, 1)
	sub := vc.AddNetworkUserListener(networkUserTestListener(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(sub.Close)

	vc.FetchNetworkUser()
	select {
	case <-changed:
	case <-time.After(30 * time.Second):
		t.Fatal("the network user was never fetched")
	}

	userAuths := jsonUserAuths(t, vc.GetNetworkUser())
	if len(userAuths) != 1 || userAuths[0]["user_auth"] != "added@example.com" || userAuths[0]["auth_type"] != "email" {
		t.Fatalf("the network user lost its password sign-ins: user_auths = %v", userAuths)
	}
}
