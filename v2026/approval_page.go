package sdk

// approval_page.go — the desktop app's check of the approval page (windows
// ApprovalCheck.cpp): one GET of the page's descriptor, over Go's TLS. The
// Windows app made it with WinHTTP, whose Schannel has no TLS 1.3 on Windows
// 10, so the check would fail there once the page's name is TLS 1.3 only, and
// Windows 10 users would lose "Continue in browser". Go's TLS speaks TLS 1.3
// on every Windows. The app keeps reading the descriptor itself
// (ApprovalDescriptor.h); this is only the fetch, with the WinHTTP request's
// rules: no redirect followed, no cookie or credential sent, the app's user
// agent, Accept application/json, and one budget for the whole exchange.

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// The outcomes of a fetch of the approval page's descriptor: fetched, or the
// closed word for why not, the words the Windows app logs.
const (
	ApprovalPageFetchFetched      = "fetched"
	ApprovalPageFetchBadUrl       = "bad-url"
	ApprovalPageFetchNoConnection = "no-connection"
	ApprovalPageFetchTooSlow      = "too-slow"
	ApprovalPageFetchBadStatus    = "bad-status"
	ApprovalPageFetchUnreadable   = "unreadable"
)

// What one fetch of the approval page's descriptor found.
type ApprovalPageFetch struct {
	// ApprovalPageFetchFetched, or the closed word for why not
	Outcome string
	// the response's Content-Type, as sent; "" when it had none or the fetch
	// failed
	ContentType string
	// the body, at most maxBodyBytes + 1 bytes, which is enough to tell one
	// that is too large; "" when the fetch failed
	Body string
}

// FetchApprovalPageDescriptor GETs descriptorUrl, an https or http url, once,
// within timeoutMillis for everything from the dial to the body's end. No
// redirect is followed, so one reads as bad-status; no cookie or credential is
// sent; User-Agent is userAgent and Accept is application/json. The body is
// read up to maxBodyBytes + 1 bytes. A name of the platform's own
// (bringyour.com, ur.network) is held to TLS 1.3, any other keeps Go's floor;
// the system's roots and proxy settings of the environment apply. A
// non-positive timeoutMillis or maxBodyBytes is a bad url.
func FetchApprovalPageDescriptor(descriptorUrl string, userAgent string, timeoutMillis int64, maxBodyBytes int64) *ApprovalPageFetch {
	if timeoutMillis <= 0 || maxBodyBytes <= 0 {
		return &ApprovalPageFetch{Outcome: ApprovalPageFetchBadUrl}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMillis)*time.Millisecond)
	defer cancel()
	return fetchApprovalPageDescriptor(ctx, &approvalPageFetchSettings{
		descriptorUrl: descriptorUrl,
		userAgent:     userAgent,
		maxBodyBytes:  maxBodyBytes,
		proxy:         http.ProxyFromEnvironment,
	})
}

// One fetch's inputs. rootCas and dialContext are the system's when nil.
type approvalPageFetchSettings struct {
	descriptorUrl string
	userAgent     string
	maxBodyBytes  int64
	proxy         func(*http.Request) (*url.URL, error)
	rootCas       *x509.CertPool
	dialContext   func(ctx context.Context, network string, address string) (net.Conn, error)
}

// The fetch, which ends with ctx.
func fetchApprovalPageDescriptor(ctx context.Context, settings *approvalPageFetchSettings) *ApprovalPageFetch {
	parsedUrl, err := url.Parse(settings.descriptorUrl)
	if err != nil || (parsedUrl.Scheme != "https" && parsedUrl.Scheme != "http") || parsedUrl.Hostname() == "" {
		return &ApprovalPageFetch{Outcome: ApprovalPageFetchBadUrl}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedUrl.String(), nil)
	if err != nil {
		return &ApprovalPageFetch{Outcome: ApprovalPageFetchBadUrl}
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", settings.userAgent)

	tlsConfig := platformHostTlsConfig(parsedUrl.Hostname())
	tlsConfig.RootCAs = settings.rootCas
	transport := &http.Transport{
		Proxy:             settings.proxy,
		DialContext:       settings.dialContext,
		TLSClientConfig:   tlsConfig,
		ForceAttemptHTTP2: true,
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		// a redirect is a failure, not a hop: the page is where the app says,
		// or it is not live
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	// the outcome of a failure, by whether the budget ran out
	failed := func(otherwise string) *ApprovalPageFetch {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &ApprovalPageFetch{Outcome: ApprovalPageFetchTooSlow}
		}
		return &ApprovalPageFetch{Outcome: otherwise}
	}

	response, err := client.Do(request)
	if err != nil {
		return failed(ApprovalPageFetchNoConnection)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &ApprovalPageFetch{Outcome: ApprovalPageFetchBadStatus}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, settings.maxBodyBytes+1))
	if err != nil {
		return failed(ApprovalPageFetchUnreadable)
	}
	return &ApprovalPageFetch{
		Outcome:     ApprovalPageFetchFetched,
		ContentType: response.Header.Get("Content-Type"),
		Body:        string(body),
	}
}
