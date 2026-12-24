//go:build !ios_extension

package sdk

// sidecar_no_answer.go -- tells a set-up that api's server gave no answer to from one that failed on this device, so a
// screen can say which it was and the host knows when to ask again (sidecar_app_host.go).

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The code of a set-up that api's server gave no answer to, or only a failure of its own. Asking again can mend it.
const SidecarErrorNoAnswer = "no_answer"

// The code of a set-up whose server showed a certificate this device doesn't trust. Something answered, so no page says
// that the server didn't: often this device's clock is wrong, or the network puts a page of its own in between. Asking
// again can mend it.
const SidecarErrorServerUntrusted = "server_untrusted"

var errSidecarNoAnswer = errors.New("api's server did not answer")

// Whether err ends a request that got no answer, or one that names a failure of the server's own. Each kind is named:
// a disk's error can look like a network's, and is not one.
func sidecarGotNoAnswer(err error) bool {
	if err == nil || sidecarServerUntrusted(err) {
		return false
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) && status != nil {
		return sidecarFailedAtServer(status.StatusCode)
	}
	var refusal *sidecar.SidecarApiError
	if errors.As(err, &refusal) && refusal != nil {
		return sidecarFailedAtServer(refusal.Status)
	}
	var exhausted *connect.HttpRequestExhaustedError
	var request *url.Error
	var op *net.OpError
	var lookup *net.DNSError
	return errors.Is(err, errSidecarNoAnswer) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.As(err, &exhausted) || errors.As(err, &request) || errors.As(err, &op) || errors.As(err, &lookup)
}

// Whether a request ended at a certificate, on any of the ways it was tried.
func sidecarServerUntrusted(err error) bool {
	var verification *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	return errors.As(err, &verification) || errors.As(err, &authority) || errors.As(err, &invalid) || errors.As(err, &host)
}

func sidecarFailedAtServer(httpStatus int) bool {
	return http.StatusInternalServerError <= httpStatus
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
