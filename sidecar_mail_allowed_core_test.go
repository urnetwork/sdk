//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_allowed_core_test.go -- how the choices of
// sidecar_mail_allowed_view_controller.go reach the core and `ur daemon`: a choice made
// again after its end, the errors' names and what goes over the daemon's wire.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A device's mail that keeps choices.
type testMailAllowedBackend struct {
	sidecarMailBackend
	allow func(domain string, end time.Time) error
	ended []string
}

func (self *testMailAllowedBackend) allowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error) {
	return []*sidecarDeskAllowedDomain{{domain: "plain.example", endMillis: 7000}}, nil
}

func (self *testMailAllowedBackend) allowDomain(ctx context.Context, domain string, end time.Time) error {
	return self.allow(domain, end)
}

func (self *testMailAllowedBackend) endAllowedDomain(ctx context.Context, domain string) error {
	self.ended = append(self.ended, domain)
	return nil
}

// A choice that was ended and is made again the same day: its approval was used, so the next second is asked for, and the
// press after that approval finds the same second.
func TestMailAllowedAgainTheSameDayAsksAnew(t *testing.T) {
	end := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	approvalId := sidecar.NewId()
	for what, used := range map[string]error{
		"the core":   fmt.Errorf("%w: its use is done", sidecar.ErrSmtpTlsAllowanceNotKept),
		"the daemon": &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "mail.tls.allow: " + sidecar.ErrSmtpTlsAllowanceNotKept.Error()},
	} {
		asked, approved := []time.Duration{}, false
		backend := &testMailAllowedBackend{sidecarMailBackend: &testMailBackend{}, allow: func(domain string, at time.Time) error {
			asked = append(asked, at.Sub(end))
			switch {
			case at.Equal(end):
				return used
			case !approved:
				return &sidecar.ApprovalPendingError{ApprovalId: approvalId}
			}
			return nil
		}}
		source := newTestMailOwnerSource(t, backend)
		var refusal *sidecarMailRefusal
		if err := source.allowDomain(t.Context(), "plain.example", end); !errors.As(err, &refusal) || refusal.approvalId != newId([16]byte(approvalId)).String() {
			t.Errorf("%s: it waits as %v", what, err)
		}
		approved = true
		if err := source.allowDomain(t.Context(), "plain.example", end); err != nil {
			t.Errorf("%s: approved it is %v", what, err)
		}
		if !slices.Equal(asked, []time.Duration{0, time.Second, 0, time.Second}) {
			t.Errorf("%s: it asked for %v", what, asked)
		}
	}

	// one that is never kept ends too, and says so
	count := 0
	source := newTestMailOwnerSource(t, &testMailAllowedBackend{sidecarMailBackend: &testMailBackend{}, allow: func(domain string, at time.Time) error {
		count += 1
		return sidecar.ErrSmtpTlsAllowanceNotKept
	}})
	if err := source.allowDomain(t.Context(), "plain.example", end); sidecarMailTaskOf(err).state != SidecarMailTaskRefused || count != sidecarMailAllowTryCount {
		t.Errorf("never kept it is %v after %d", err, count)
	}
}

// The errors as the screen names them, the core's own and those of its daemon.
func TestMailAllowedErrorIds(t *testing.T) {
	for _, each := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrSmtpTlsAllowanceFull, SidecarMailErrorAllowedFull},
		{sidecar.ErrMailReceiverChoice, SidecarMailErrorReceiveHere},
	} {
		wrapped := fmt.Errorf("%w: another device of the network receives", each.err)
		remote := &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "mail.tls.allow: " + wrapped.Error()}
		if own, daemons := sidecarMailCodeOf(wrapped), sidecarMailCodeOf(remote); own != each.code || daemons != each.code {
			t.Errorf("%v: %q, over the daemon %q, want %q", each.err, own, daemons, each.code)
		}
	}
}

// Over ur daemon each call is confirmed, names the network and says what ur does; an answer without its list isn't "none".
func TestMailAllowedOverTheDaemon(t *testing.T) {
	asked, answer := []string{}, ""
	backend := &sidecarMailRemoteBackend{remote: &testMailAllowedDaemon{answer: func(method string, params any, confirmed bool, reply any) error {
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		asked = append(asked, fmt.Sprintf("%s%s %t", method, encoded, confirmed))
		return json.Unmarshal([]byte(answer), reply)
	}}}
	answer = `{"domains":[{"domain":"plain.example","until_ms":7000},{"domain":"z.example"}]}`
	domains, err := backend.allowedDomains(t.Context())
	if err != nil || len(domains) != 2 || *domains[0] != (sidecarDeskAllowedDomain{domain: "plain.example", endMillis: 7000}) || *domains[1] != (sidecarDeskAllowedDomain{domain: "z.example"}) {
		t.Errorf("it read %+v, %v", domains, err)
	}
	for _, answer = range []string{`{}`, `null`, `{"domains":[null]}`} {
		if domains, err := backend.allowedDomains(t.Context()); !errors.Is(err, errSidecarMailReadEmpty) {
			t.Errorf("%s: it read %+v, %v", answer, domains, err)
		}
	}
	asked = nil
	approvalId := sidecar.NewId()
	answer = fmt.Sprintf(`{"approval_id":%s}`, sidecarTestJson(t, approvalId))
	var pending *sidecar.ApprovalPendingError
	if err := backend.allowDomain(t.Context(), "plain.example", time.UnixMilli(7000)); !errors.As(err, &pending) || pending.ApprovalId != approvalId {
		t.Errorf("it waits as %v", err)
	}
	answer = `{}`
	if err := errors.Join(backend.allowDomain(t.Context(), "plain.example", time.UnixMilli(7000)), backend.endAllowedDomain(t.Context(), "plain.example")); err != nil {
		t.Error(err)
	}
	if want := []string{
		`mail.tls.allow{"network":"a-network","domain":"plain.example","until_ms":7000} true`,
		`mail.tls.allow{"network":"a-network","domain":"plain.example","until_ms":7000} true`,
		`mail.tls.end{"network":"a-network","domain":"plain.example"} true`,
	}; !slices.Equal(asked, want) {
		t.Errorf("it asked %s", strings.Join(asked, "\n"))
	}
}

type testMailAllowedDaemon struct {
	sidecarBackend
	answer func(method string, params any, confirmed bool, reply any) error
}

func (self *testMailAllowedDaemon) network() string {
	return "a-network"
}

func (self *testMailAllowedDaemon) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	return self.answer(method, params, confirmed, reply)
}
