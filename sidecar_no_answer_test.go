//go:build !ios_extension && !js && !ios && !android

package sdk

// What counts as a set-up without an answer.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func TestSidecarGotNoAnswerNamesTheNetworksErrorsAlone(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		no   bool
	}{
		{name: "none"},
		{name: "every attempt failed", err: &connect.HttpRequestExhaustedError{}, no: true},
		{name: "a dial", err: &net.OpError{Op: "dial", Err: syscall.ENETUNREACH}, no: true},
		{name: "a name", err: &net.DNSError{Err: "no such host", Name: "api.example"}, no: true},
		{name: "a deadline", err: context.DeadlineExceeded, no: true},
		{name: "half an answer", err: io.ErrUnexpectedEOF, no: true},
		{name: "the server's failure", err: &connect.HttpStatusError{StatusCode: http.StatusBadGateway}, no: true},
		{name: "the server's failure, of the core", err: &sidecar.SidecarApiError{Status: http.StatusServiceUnavailable}, no: true},
		{name: "the server's refusal", err: &connect.HttpStatusError{StatusCode: http.StatusForbidden}},
		{name: "the server's refusal, of the core", err: &sidecar.SidecarApiError{Status: http.StatusConflict}},
		{name: "another member's", err: sidecar.ErrSidecarOtherMember},
		{name: "a full disk", err: &fs.PathError{Op: "write", Path: "sidecar.json", Err: syscall.ENOSPC}},
		{name: "closed meanwhile", err: context.Canceled},
		{name: "another", err: errors.New("the key store failed")},
	} {
		t.Run(c.name, func(t *testing.T) {
			connect.AssertEqual(t, sidecarGotNoAnswer(c.err), c.no)
			if c.err == nil {
				return
			}
			wrapped := fmt.Errorf("%w: %w", sidecar.ErrSidecarBindingPending, c.err)
			connect.AssertEqual(t, sidecarGotNoAnswer(wrapped), c.no)
			connect.AssertEqual(t, sidecarEnrollResultOf("", wrapped).Code == SidecarErrorNoAnswer, c.no)
			connect.AssertEqual(t, sidecarDaemonPairErrorOf(wrapped) == SidecarDaemonErrorPairNoAnswer, c.no)
		})
	}
}

// A server whose certificate isn't trusted did answer: the page says that the set-up failed, and not that nobody answered.
func TestSidecarAnUntrustedServerIsNoMissingAnswer(t *testing.T) {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	_, err := (&http.Client{Transport: &http.Transport{}}).Get(server.URL)
	if err == nil {
		t.Fatal("the test server's certificate is trusted")
	}
	for name, err := range map[string]error{
		"alone":          err,
		"beside a dial":  errors.Join(&net.OpError{Op: "dial", Err: syscall.ENETUNREACH}, err),
		"while it binds": fmt.Errorf("%w: %w", sidecar.ErrSidecarBindingPending, err),
	} {
		t.Run(name, func(t *testing.T) {
			connect.AssertEqual(t, sidecarGotNoAnswer(err), false)
			connect.AssertEqual(t, sidecarEnrollResultOf("", err).Code, SidecarErrorServerUntrusted)
			connect.AssertEqual(t, sidecarDaemonPairErrorOf(err) == SidecarDaemonErrorPairNoAnswer, false)
		})
	}
}
