package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SignIn is how the egress signs in with an agent key and gets the hosted
// proxy it relays to (DESIGN-COMPUTE §51.5, §51.13).
//
// TODO(track A, server branch feat/agents-accounts-1218): agent keys add a
// name, caps in dollars and GiB, allowed locations, an expiry, one-switch
// revoke and a payment cap to today's `urn_` API key, and an OAuth
// client_credentials grant for MCP. The server enforces all of them on the
// requests below, so the egress needs no change for caps, expiry or revoke. When
// the key's allowed locations can be read, a location the key doesn't allow
// should be refused here before anything is created, and the egress's default
// location should be the key's own. Until then APIKeySignIn is the stub: today's
// `urn_` key as a bearer on the api, the same request ur.io's Proxies page makes.
type SignIn interface {
	// CreateProxy creates the hosted proxy the egress relays to.
	CreateProxy(ctx context.Context, location Location) (*Proxy, error)
	// RemoveProxy removes it when the egress stops.
	RemoveProxy(ctx context.Context, proxy *Proxy) error
}

// Location picks where the hosted proxy exits. Empty is best available.
type Location struct {
	CountryCode string
	LocationId  string
}

func (self Location) String() string {
	switch {
	case self.LocationId != "":
		return "location " + self.LocationId
	case self.CountryCode != "":
		return "country " + strings.ToUpper(self.CountryCode)
	default:
		return "best available location"
	}
}

// Proxy is the hosted proxy. HttpsProxyUrl carries the proxy's token in its
// host name, so it is a credential: never print it.
type Proxy struct {
	ClientId      string
	HttpsProxyUrl string
}

// RefusalError is the api refusing to create the proxy, or refusing the key.
type RefusalError struct {
	Reason string
}

func (self *RefusalError) Error() string {
	return self.Reason
}

// APIKeySignIn signs in with today's `urn_` API key (POST /account/api-key).
type APIKeySignIn struct {
	ApiUrl string
	Key    string
	Client *http.Client
}

func (self *APIKeySignIn) client() *http.Client {
	if self.Client != nil {
		return self.Client
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (self *APIKeySignIn) post(ctx context.Context, path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	u, err := url.JoinPath(self.ApiUrl, path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+self.Key)
	req.Header.Set("User-Agent", "urnetwork-egress/"+Version)
	res, err := self.client().Do(req)
	if err != nil {
		return fmt.Errorf("the api did not answer: %w", err)
	}
	defer res.Body.Close()
	resBody, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return &RefusalError{Reason: fmt.Sprintf("the api refused the key (HTTP %d): it may be revoked, expired or mistyped", res.StatusCode)}
	case res.StatusCode == http.StatusPaymentRequired:
		return &RefusalError{Reason: "the api answered 402: the key's network needs a plan or a top-up for this"}
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("the api answered HTTP %d", res.StatusCode)
	}
	if err := json.Unmarshal(resBody, out); err != nil {
		return fmt.Errorf("the api's answer is not json: %w", err)
	}
	return nil
}

type authClientError struct {
	ClientLimitExceeded bool   `json:"client_limit_exceeded"`
	UpgradeRequired     bool   `json:"upgrade_required"`
	Message             string `json:"message"`
}

type authClientResult struct {
	ClientId          string           `json:"client_id"`
	Error             *authClientError `json:"error"`
	ProxyConfigResult *struct {
		ClientId      string `json:"client_id"`
		HttpsProxyUrl string `json:"https_proxy_url"`
	} `json:"proxy_config_result"`
}

func (self *APIKeySignIn) CreateProxy(ctx context.Context, location Location) (*Proxy, error) {
	state := map[string]any{}
	switch {
	case location.LocationId != "":
		state["location"] = map[string]any{"connect_location_id": map[string]any{"location_id": location.LocationId}}
	case location.CountryCode != "":
		state["country_code"] = strings.ToLower(location.CountryCode)
	default:
		state["location"] = map[string]any{"connect_location_id": map[string]any{"best_available": true}}
	}
	args := map[string]any{
		"description": "egress",
		"device_spec": "urnetwork-egress/" + Version,
		"proxy_config": map[string]any{
			"initial_device_state": state,
		},
	}
	var result authClientResult
	if err := self.post(ctx, "/network/auth-client", args, &result); err != nil {
		return nil, err
	}
	if e := result.Error; e != nil {
		switch {
		case e.UpgradeRequired:
			return nil, &RefusalError{Reason: "the api refused the proxy: the network's plan doesn't allow another one (upgrade_required)"}
		case e.ClientLimitExceeded:
			return nil, &RefusalError{Reason: "the api refused the proxy: the network is at its proxy or client limit (client_limit_exceeded); remove one and try again"}
		case e.Message != "":
			return nil, &RefusalError{Reason: "the api refused the proxy: " + e.Message}
		default:
			return nil, &RefusalError{Reason: "the api refused the proxy"}
		}
	}
	p := result.ProxyConfigResult
	if p == nil || p.HttpsProxyUrl == "" {
		return nil, errors.New("the api created no proxy")
	}
	clientId := p.ClientId
	if clientId == "" {
		clientId = result.ClientId
	}
	return &Proxy{ClientId: clientId, HttpsProxyUrl: p.HttpsProxyUrl}, nil
}

func (self *APIKeySignIn) RemoveProxy(ctx context.Context, proxy *Proxy) error {
	if proxy == nil || proxy.ClientId == "" {
		return nil
	}
	var result struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := self.post(ctx, "/network/remove-client", map[string]any{"client_id": proxy.ClientId}, &result); err != nil {
		return err
	}
	if result.Error != nil {
		return fmt.Errorf("the api did not remove the proxy: %s", result.Error.Message)
	}
	return nil
}
