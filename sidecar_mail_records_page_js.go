//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_records_page_js.go -- a custom domain's mail in ur.io's page
// Worker. The server changes it for the person's own sign-in, which stays in the
// page: the page makes the requests here by their names (SidecarPageNetwork).
//
//   - Nobody signed what the page answers. It is held to what this device asked
//     for, and is only shown: a host and its owner to agree to, a link to the DNS
//     host's own page, or records to copy. This device signs and publishes nothing
//     from it. What a DNS serves is checked on its own (checkRecords).
//   - Who may is the role in the network's signed log, read first, and the server
//     decides again for the sign-in.
//   - The next step of a DMARC policy asks the page for nothing: this device works
//     it out from the reports that it can open.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// The names of the requests in the frame's closed list (networkAsks in
// sidecar.ur.io's loader.js).
const (
	sidecarPageNetworkDns              = "dns"
	sidecarPageNetworkDnsConnect       = "dns_connect"
	sidecarPageNetworkDnsDmarcManage   = "dns_dmarc_manage"
	sidecarPageNetworkDnsCustomHostAdd = "dns_custom_host_add"
)

// The longest that one of them is waited for: a read as a Team's own request is, and a
// change until the person signed in again, which the page may ask of them before it
// sends the change once more (owner decision 1356). The page itself gives up a request
// that gets no answer, long before.
const (
	sidecarPageNetworkDnsReadTimeout   = 30 * time.Second
	sidecarPageNetworkDnsChangeTimeout = 10 * time.Minute
)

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

// The requests that the page makes for a change of the mail of a domain of the
// network that this device is enrolled in.
type sidecarPageDns struct {
	network   SidecarPageNetwork
	networkId sidecar.Id
}

func (self *sidecarMailOwnerSource) pageDns() (*sidecarPageDns, error) {
	network := self.owner.pageNetwork()
	if network == nil || self.owner.core == nil {
		return nil, errSidecarMailUnavailable
	}
	networkId := self.owner.core.NetworkId()
	if networkId == nil {
		return nil, errSidecarMailUnavailable
	}
	return &sidecarPageDns{network: network, networkId: *networkId}, nil
}

// Has the page send one request, and reads what it says that the server answered.
// After an error that is unknown, a change may have been made.
func (self *sidecarPageDns) ask(ctx context.Context, name string, request any, answer any) error {
	var body []byte
	timeout := sidecarPageNetworkDnsReadTimeout
	if request != nil {
		encoded, err := json.Marshal(request)
		if err != nil {
			return err
		}
		body = encoded
		timeout = sidecarPageNetworkDnsChangeTimeout
	}
	askCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, reply, err := self.network.Ask(askCtx, name, body)
	switch {
	case err != nil:
		return &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true, cause: err}
	case status == http.StatusUnauthorized, status == http.StatusForbidden && sidecarPageDnsAsksSignIn(reply):
		return &sidecarMailRefusal{code: SidecarTeamErrorSignInAgain}
	case status == http.StatusForbidden:
		return &sidecarMailRefusal{code: SidecarMailErrorRecordsRole}
	case http.StatusBadRequest <= status && status < http.StatusInternalServerError:
		return &sidecarMailRefusal{code: sidecarMailCodeUnavailable}
	case status != http.StatusOK:
		return &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true}
	}
	if err := json.Unmarshal(reply, answer); err != nil {
		return &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true, cause: err}
	}
	return nil
}

// Whether a refusal only asks for a recent sign-in in the place of the page's limited
// one (owner decision 1356): nothing was done, and the same press works after it.
func sidecarPageDnsAsksSignIn(reply []byte) bool {
	refusal := struct {
		Code string `json:"code"`
	}{}
	return json.Unmarshal(reply, &refusal) == nil && refusal.Code == SidecarTeamErrorSignInAgain
}

// What the network's zone says now of the domain's one mail host.
func (self *sidecarPageDns) binding(ctx context.Context, domain string) (*sidecarTeamMailBinding, error) {
	zone := &sidecarTeamMailZone{}
	if err := self.ask(ctx, sidecarPageNetworkDns, nil, zone); err != nil {
		return nil, err
	}
	binding := zone.binding(defaultSidecarMailDomainLimits(), self.networkId, domain)
	if binding == nil {
		return nil, &sidecarMailRefusal{code: sidecarMailCodeUnavailable}
	}
	return binding, nil
}

// Allows the host that the person agreed to, where the zone still says the same.
func (self *sidecarPageDns) allow(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error) {
	binding, err := self.binding(ctx, domain)
	if err != nil {
		// nothing was asked for yet
		return nil, sidecarMailNotDone(err)
	}
	if *binding.deskHost() != *host || host.state != SidecarMailHostReview {
		return nil, &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
	}
	answer := &sidecar.DnsCustomHostAnswer{}
	if err := self.ask(ctx, sidecarPageNetworkDnsCustomHostAdd, &sidecar.DnsCustomHostAddRequest{
		Host: binding.host, Owner: binding.owner, Mode: sidecar.DnsCustomHostModeWeak, WeakDisclosureAccepted: true,
	}, answer); err != nil {
		return nil, err
	}
	if answer.Removed || answer.Disclosure != sidecar.DnsCustomHostWeakDisclosure || !binding.approved(answer.CustomHost) {
		return nil, &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true}
	}
	return &sidecarDeskMailHost{state: SidecarMailHostApproved, host: binding.host, owner: binding.owner}, nil
}

// Asks for groups of the domain's records, sorted, or with none for a change of who
// manages its policy.
func (self *sidecarPageDns) change(
	ctx context.Context,
	name string,
	domain string,
	groups []string,
	request map[string]any,
) (*sidecarDeskDomainChange, error) {
	answer := &sidecarMailDomainAnswer{}
	if err := self.ask(ctx, name, request, answer); err != nil {
		return nil, err
	}
	if !answer.answers(domain, groups, defaultSidecarMailDomainLimits()) {
		return nil, &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true}
	}
	return answer.change(), nil
}

// It as the person reads it. The challenge is of every fact that it was read from,
// so that what they agree to is what is sent.
func (self *sidecarTeamMailBinding) deskHost() *sidecarDeskMailHost {
	host := &sidecarDeskMailHost{state: self.state, host: self.host, owner: self.owner}
	if self.state == SidecarMailHostReview {
		facts := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q %q", self.host, self.owner, self.version, self.target, self.policyId))
		host.challenge = hex.EncodeToString(facts[:])
		host.disclosure = sidecar.DnsCustomHostWeakDisclosure
	}
	return host
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewHost(ctx context.Context, domain string) (*sidecarDeskMailHost, error) {
	dns, err := self.pageDns()
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	binding, err := dns.binding(ctx, domain)
	if err != nil {
		return nil, sidecarMailReadErrorOfCode(sidecarMailErrorIdOf(err), err)
	}
	return binding.deskHost(), nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) allowHost(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error) {
	dns, err := self.pageDns()
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	return dns.allow(ctx, domain, host)
}

// The step this device suggests for the domain's policy, or with the review that
// the person approved, its record.
func (self *sidecarMailOwnerSource) readGuided(ctx context.Context, domain string, review string) (*sidecarDeskPolicyStep, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskPolicyStep, error) {
		backend, ok := mail.backend.(*sidecarMailCoreBackend)
		if !ok || backend.client == nil || self.owner.core == nil {
			return nil, errSidecarMailUnavailable
		}
		networkId := self.owner.core.NetworkId()
		if networkId == nil {
			return nil, errSidecarMailUnavailable
		}
		policy, err := backend.client.GuidedMailPolicy(ctx, &sidecar.GuidedMailPolicyRequest{
			Network: networkId.String(), Domain: domain, Review: review,
		})
		if err != nil {
			return nil, err
		}
		if policy == nil || policy.Domain != domain || review != "" &&
			!guidedMailRecord(policy.Record, policy.Next, sidecar.DefaultMailGuidedSettings().RecordBytes) {
			return nil, errSidecarMailReadEmpty
		}
		return &sidecarDeskPolicyStep{current: policy.Current, next: policy.Next, challenge: policy.Review, record: policy.Record}, nil
	})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) previewStep(ctx context.Context, domain string) (*sidecarDeskPolicyStep, error) {
	return self.readGuided(ctx, domain, "")
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) copyStep(ctx context.Context, domain string, challenge string) (*sidecarDeskPolicyStep, error) {
	step, err := self.readGuided(ctx, domain, challenge)
	if err != nil {
		return nil, sidecarMailNotDone(err)
	}
	return step, nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) domainRecords(ctx context.Context, domain string, groups []string) (*sidecarDeskDomainChange, error) {
	dns, err := self.pageDns()
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	groups = slices.Sorted(slices.Values(groups))
	return dns.change(ctx, sidecarPageNetworkDnsConnect, domain, groups, map[string]any{"domain": domain, "groups": groups})
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) manageDomain(ctx context.Context, domain string, manage bool) (*sidecarDeskDomainChange, error) {
	dns, err := self.pageDns()
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	return dns.change(ctx, sidecarPageNetworkDnsDmarcManage, domain, nil, map[string]any{"domain": domain, "manage": manage})
}
