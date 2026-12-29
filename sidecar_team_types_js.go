//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_types_js.go -- see sidecar_team_types.go: the fields that a Team's screens read.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

type sidecarTeamId = connect.Id

// No browser is such a device (sidecar_team_joins_js.go).
type sidecarTeamInviter struct{}

type sidecarTeamDns struct {
	CustomDomains []sidecarTeamCustomDomain `json:"custom_domains,omitempty"`
}

type sidecarTeamCustomDomain struct {
	Domain              string                  `json:"domain"`
	AcmeChallengeTarget string                  `json:"acme_challenge_target"`
	DkimCnames          []sidecarTeamDkimCname  `json:"dkim_cnames,omitempty"`
	MailZone            *sidecarTeamDnsMailZone `json:"mail_zone,omitempty"`
}

type sidecarTeamDnsMailZone struct {
	Name        string   `json:"name"`
	NameServers []string `json:"name_servers"`
	Set         bool     `json:"set,omitempty"`
}

type sidecarTeamDkimCname struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// A browser signs none of these (sidecarTeamNoCore).
type (
	sidecarTeamPreApprovalSettings struct {
		LandTimeout    time.Duration
		DeliverTimeout time.Duration
	}
	sidecarTeamPreApprovalArgs struct {
		AuthKey  string
		TagIds   []sidecarTeamId
		MaxUses  int
		NotAfter time.Time
		Settings *sidecarTeamPreApprovalSettings
	}
	sidecarTeamDelegation struct {
		DelegationId   []byte
		TagIds         []sidecarTeamId
		NotAfter       time.Time
		AdmissionsLeft uint32
	}
	sidecarTeamSigningCore interface{}
)

var (
	errSidecarTeamPlanNoMember       = errors.New("no such member")
	errSidecarTeamPreApprovalRefused = errors.New("this device cannot pre-approve the auth key")
)

func defaultSidecarTeamPreApprovalSettings() *sidecarTeamPreApprovalSettings {
	return &sidecarTeamPreApprovalSettings{}
}

func sidecarTeamTimeoutCtx(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, timeout)
}

// A page files no name, so a request that has one is refused after this (sidecarTeamPageCore.authKeyNameRefusal).
func sidecarTeamAuthKeyNameOf(name string) (string, error) {
	return strings.TrimSpace(name), nil
}

// Never asked: no page knows of an overdue key.
func sidecarTeamSocketKeyOverdueNotice(sinceMillis int64) string {
	return ""
}

// See sidecar_team_types.go: without the table, a page knows the Team's own key alone and words it itself.
func sidecarTeamLimitOf(body []byte) (limit *sidecarTeamLimit, ok bool) {
	quota := &struct {
		LimitKey     string `json:"limit_key"`
		Limit        int64  `json:"limit"`
		RetryAfterMs int64  `json:"retry_after_ms"`
		Upgrade      bool   `json:"upgrade"`
	}{}
	if json.Unmarshal(body, quota) != nil {
		return nil, false
	}
	return &sidecarTeamLimit{
		key: quota.LimitKey, limit: quota.Limit, retryAfterMs: max(quota.RetryAfterMs, 0), upgrade: quota.Upgrade,
		known: quota.LimitKey == "team",
	}, true
}

// Never one: a page without a core gives nobody a role.
func sidecarTeamSeatsLimitOf(err error) *sidecarTeamLimit {
	return nil
}
