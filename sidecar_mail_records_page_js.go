//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_records_page_js.go -- a custom domain's mail in ur.io's page
// Worker, which shows it and does not change it. The person's sign-in to the
// network, which the server asks for, is the page's and stays out of the Worker,
// and what is checked first is a member device's, which the page is not.

import (
	"context"
)

// See sidecar_mail_records_team.go.
const sidecarMailDomainsInApp = true

func errSidecarMailDomainsInApp() error {
	return sidecarMailRefusalOf(errSidecarMailNotLanded("change a custom domain's mail"))
}

// See sidecarMailRecordsSource. The core refuses what the member may not do.
func (self *sidecarMailOwnerSource) readMailAdmin(ctx context.Context) (bool, error) {
	book, err := self.readBook(ctx)
	if err != nil {
		return false, err
	}
	return book.changesMail(), nil
}

// See sidecarMailRecordsSource. The page's Worker holds no sign-in of the person:
// the page itself does it, with NetworkMail (sidecar_network_mail_page_js.go).
func (self *sidecarMailOwnerSource) switchNetworkMail(ctx context.Context, on bool) error {
	return &sidecarMailRefusal{code: sidecarMailCodeRefused}
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewHost(ctx context.Context, domain string) (*sidecarDeskMailHost, error) {
	return nil, errSidecarMailDomainsInApp()
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) allowHost(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error) {
	return nil, errSidecarMailDomainsInApp()
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewStep(ctx context.Context, domain string) (*sidecarDeskPolicyStep, error) {
	return nil, errSidecarMailDomainsInApp()
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) copyStep(ctx context.Context, domain string, challenge string) (*sidecarDeskPolicyStep, error) {
	return nil, errSidecarMailDomainsInApp()
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) domainRecords(ctx context.Context, domain string, groups []string) (*sidecarDeskDomainChange, error) {
	return nil, errSidecarMailDomainsInApp()
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) manageDomain(ctx context.Context, domain string, manage bool) (*sidecarDeskDomainChange, error) {
	return nil, errSidecarMailDomainsInApp()
}
