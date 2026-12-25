//go:build !sidecar_page

package sdk

// The requests a remote sends through its device (HttpGetRaw, HttpPostRaw,
// HttpPostRawChunked) are API requests. A hosted device sends them only to the
// API address of its space, and takes the answer that address gives. Every
// other device sends them as they come.

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/urnetwork/connect"
)

var errHttpRequestApiAddress = errors.New("device rpc http requests go to the api address")

// The context a remote's request runs in, or the refusal of a request a hosted
// device does not send.
func (self *DeviceLocalRpc) httpRequestContext(requestUrl string) (context.Context, error) {
	if !self.settings.DisableHostedIncompatible {
		return self.ctx, nil
	}
	if !isApiAddress(self.deviceLocal.networkSpace.GetApiUrl(), requestUrl) {
		return nil, errHttpRequestApiAddress
	}
	return connect.WithHttpRedirectsDisabled(self.ctx), nil
}

// Whether requestUrl is at apiUrl's address: the same scheme, host and port,
// with no user info. Both are read as the request itself reads its url.
func isApiAddress(apiUrl string, requestUrl string) bool {
	api, err := url.Parse(apiUrl)
	if err != nil || api.Hostname() == "" {
		return false
	}
	request, err := url.Parse(requestUrl)
	if err != nil || request.User != nil || request.Opaque != "" {
		return false
	}
	return request.Scheme == api.Scheme &&
		strings.EqualFold(request.Hostname(), api.Hostname()) &&
		httpUrlPort(request) == httpUrlPort(api)
}

func httpUrlPort(httpUrl *url.URL) string {
	if port := httpUrl.Port(); port != "" {
		return port
	}
	switch httpUrl.Scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}
