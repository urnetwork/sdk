//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_allowed_core.go -- how the domains whose mail server can't be
// authenticated are read, allowed and ended (sidecar_mail_allowed_view_controller.go):
// this Sidecar's own mail client, or `ur daemon`'s for an app that uses one. The
// choice is kept where it was made, so an app that uses a daemon sees and changes
// the daemon's.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// A backend that keeps the person's choices: both of this sdk's do.
type sidecarMailAllowedBackend interface {
	allowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error)
	// *sidecar.ApprovalPendingError while it waits for the person's approval, after
	// which the same domain and end make it.
	allowDomain(ctx context.Context, domain string, end time.Time) error
	// nil where none stands.
	endAllowedDomain(ctx context.Context, domain string) error
}

var (
	_ sidecarMailAllowedBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailAllowedBackend = (*sidecarMailRemoteBackend)(nil)
)

// ur daemon's methods, each the person's own act (sidecar cli/cmd_mail_tls.go).
const (
	sidecarControlMethodMailTlsAllow   = "mail.tls.allow"
	sidecarControlMethodMailTlsAllowed = "mail.tls.allowed"
	sidecarControlMethodMailTlsEnd     = "mail.tls.end"
)

// How many ends, a second apart, are tried for one choice: a person who ended one
// may make it again the same day, and the used approval makes its own end no more.
const sidecarMailAllowTryCount = 8

// See sidecarMailAllowedBackend.
func (self *sidecarMailCoreBackend) allowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	allowances, err := self.client.UnauthenticatedAllowances()
	if err != nil {
		return nil, err
	}
	domains := []*sidecarDeskAllowedDomain{}
	for _, allowance := range allowances {
		domain := &sidecarDeskAllowedDomain{domain: allowance.RecipientDomain}
		if !allowance.ExpireTime.IsZero() {
			domain.endMillis = allowance.ExpireTime.UnixMilli()
		}
		domains = append(domains, domain)
	}
	return domains, nil
}

// See sidecarMailAllowedBackend.
func (self *sidecarMailCoreBackend) allowDomain(ctx context.Context, domain string, end time.Time) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	// the person's own choice on this app's page, so this computer's own password may approve it
	ctx = sidecar.WithPersonStart(ctx, sidecar.SidecarActionMailTlsUnauthenticated)
	return self.client.AllowUnauthenticated(ctx, domain, end, sidecar.SidecarActConfirmed)
}

// See sidecarMailAllowedBackend.
func (self *sidecarMailCoreBackend) endAllowedDomain(ctx context.Context, domain string) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.EndUnauthenticated(ctx, domain, sidecar.SidecarActConfirmed)
}

type sidecarControlMailTlsParams struct {
	sidecarControlMailParams
	Domain      string `json:"domain,omitempty"`
	UntilMillis int64  `json:"until_ms,omitempty"`
}

// See sidecarMailAllowedBackend. An absent list is no answer: it is never read as
// none allowed.
func (self *sidecarMailRemoteBackend) allowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error) {
	var reply *struct {
		Domains *[]*struct {
			Domain      string `json:"domain"`
			UntilMillis int64  `json:"until_ms"`
		} `json:"domains"`
	}
	params := &sidecarControlMailTlsParams{sidecarControlMailParams: sidecarControlMailParams{Network: self.network()}}
	if err := self.remote.call(ctx, sidecarControlMethodMailTlsAllowed, params, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read the allowed domains through its daemon")
	}
	if reply == nil || reply.Domains == nil {
		return nil, errSidecarMailReadEmpty
	}
	domains := []*sidecarDeskAllowedDomain{}
	for _, domain := range *reply.Domains {
		if domain == nil || domain.Domain == "" {
			return nil, errSidecarMailReadEmpty
		}
		domains = append(domains, &sidecarDeskAllowedDomain{domain: domain.Domain, endMillis: domain.UntilMillis})
	}
	return domains, nil
}

// See sidecarMailAllowedBackend.
func (self *sidecarMailRemoteBackend) allowDomain(ctx context.Context, domain string, end time.Time) error {
	var reply *struct {
		ApprovalId *sidecar.Id `json:"approval_id"`
	}
	params := &sidecarControlMailTlsParams{
		sidecarControlMailParams: sidecarControlMailParams{Network: self.network()}, Domain: domain, UntilMillis: end.UnixMilli(),
	}
	if err := self.remote.call(ctx, sidecarControlMethodMailTlsAllow, params, true, &reply); err != nil {
		return sidecarMailRemoteErr(err, "allow a domain through its daemon")
	}
	if reply == nil {
		return errSidecarMailReadEmpty
	}
	if reply.ApprovalId != nil {
		return &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	}
	return nil
}

// See sidecarMailAllowedBackend.
func (self *sidecarMailRemoteBackend) endAllowedDomain(ctx context.Context, domain string) error {
	var reply *struct{}
	params := &sidecarControlMailTlsParams{sidecarControlMailParams: sidecarControlMailParams{Network: self.network()}, Domain: domain}
	if err := self.remote.call(ctx, sidecarControlMethodMailTlsEnd, params, true, &reply); err != nil {
		return sidecarMailRemoteErr(err, "end an allowed domain through its daemon")
	}
	if reply == nil {
		return errSidecarMailReadEmpty
	}
	return nil
}

// Whether the approval of this domain and this end was used, and holds no more.
func sidecarMailAllowUsed(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrSmtpTlsAllowanceNotKept) ||
		errors.As(err, &refusal) && strings.Contains(refusal.Message, sidecar.ErrSmtpTlsAllowanceNotKept.Error())
}

// The domains that mail goes to from this device although their mail server can't
// be authenticated (sidecar_mail_allowed_view_controller.go), for the member signed
// in to api: for the mail settings, and with ShowDomain for a message that wasn't
// sent. Close it with the screen.
func (self *Sidecar) OpenMailAllowedViewController(api *Api) *SidecarMailAllowedViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarMailAllowedViewController(self.ctx, source, defaultSidecarMailAllowedSettings())
}

// See sidecarMailAllowedSource.
func (self *sidecarMailOwnerSource) readAllowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskAllowedDomain, error) {
		backend, ok := mail.backend.(sidecarMailAllowedBackend)
		if !ok {
			return nil, errSidecarMailUnavailable
		}
		return backend.allowedDomains(ctx)
	})
}

// See sidecarMailAllowedSource.
func (self *sidecarMailOwnerSource) allowDomain(ctx context.Context, domain string, end time.Time) error {
	return self.writeAllowed(ctx, func(ctx context.Context, backend sidecarMailAllowedBackend) error {
		var err error
		for i := range sidecarMailAllowTryCount {
			if err = backend.allowDomain(ctx, domain, end.Add(time.Duration(i)*time.Second)); !sidecarMailAllowUsed(err) {
				break
			}
		}
		return err
	})
}

// See sidecarMailAllowedSource.
func (self *sidecarMailOwnerSource) endAllowedDomain(ctx context.Context, domain string) error {
	return self.writeAllowed(ctx, func(ctx context.Context, backend sidecarMailAllowedBackend) error {
		return backend.endAllowedDomain(ctx, domain)
	})
}

func (self *sidecarMailOwnerSource) writeAllowed(ctx context.Context, write func(ctx context.Context, backend sidecarMailAllowedBackend) error) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (struct{}, error) {
		backend, ok := mail.backend.(sidecarMailAllowedBackend)
		if !ok {
			return struct{}{}, errSidecarMailUnavailable
		}
		return struct{}{}, write(ctx, backend)
	})
	return err
}
