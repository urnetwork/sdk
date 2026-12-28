//go:build !ios_extension && !js

package sdk

// sidecar_team_types.go -- the core's types that a Team's answers have. A browser's build, which has no core, has its
// own of the same fields (sidecar_team_types_js.go).

import (
	"context"
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

type sidecarTeamId = sidecar.Id

// What a link says of the device that lets its person in.
type sidecarTeamInviter = sidecar.SidecarInviter

// GET /network/dns, a verified domain in it, and a CNAME that the domain owes.
type (
	sidecarTeamDns          = sidecar.NetworkDns
	sidecarTeamCustomDomain = sidecar.DnsCustomDomain
	sidecarTeamDkimCname    = sidecar.DnsDkimCname
	sidecarTeamDnsMailZone  = sidecar.DnsMailZone
)

// A pre-approved auth key's Delegation, and what it takes to make one.
type (
	sidecarTeamPreApprovalSettings = sidecar.PreApprovalSettings
	sidecarTeamPreApprovalArgs     = sidecar.PreApprovalArgs
	sidecarTeamDelegation          = sidecar.DelegationState
)

// What only a member device reads and signs, part of sidecarTeamCore.
type sidecarTeamSigningCore interface {
	// the network's policy document (sidecar_team_policy.go)
	sidecarTeamPolicyCore
	// Where this device stands with its network's log (sidecar_team_join.go).
	deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error)
}

var (
	errSidecarTeamPlanNoMember       = sidecar.ErrMemberPlanNoMember
	errSidecarTeamPreApprovalRefused = sidecar.ErrPreApprovalRefused
)

func defaultSidecarTeamPreApprovalSettings() *sidecarTeamPreApprovalSettings {
	return sidecar.DefaultPreApprovalSettings()
}

// A context of timeout, which stands still while the daemon or its person is waited for.
func sidecarTeamTimeoutCtx(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return sidecar.WithRequestTimeout(ctx, nil, timeout)
}

// name as an auth key's name is filed, or why it can't be.
func sidecarTeamAuthKeyNameOf(name string) (string, error) {
	return sidecar.ConfigAuthKeyNameOf(name, nil)
}

// What the screen says of a connection key overdue to change since then, unix milliseconds.
func sidecarTeamSocketKeyOverdueNotice(sinceMillis int64) string {
	return sidecar.SocketKeyOverdueNotice(time.UnixMilli(sinceMillis))
}

// The limit a refusal's body names, false for a body that is none. known says that the key is one of the table's, no
// words of the server's, and sentence is this build's in English.
func sidecarTeamLimitOf(body []byte) (limit *sidecarTeamLimit, ok bool) {
	quota := &sidecar.QuotaRefusal{}
	if json.Unmarshal(body, quota) != nil {
		return nil, false
	}
	return &sidecarTeamLimit{
		key: quota.LimitKey, limit: quota.Limit, retryAfterMs: max(int64(quota.RetryAfterMs), 0), upgrade: quota.Upgrade,
		known: sidecar.LimitKeyKnown(quota.LimitKey), sentence: sidecar.LimitSentence(quota),
	}, true
}

// The Team's paid seats where err refuses a change for want of one, in this device's own words or api's; nil for any
// other error.
func sidecarTeamSeatsLimitOf(err error) *sidecarTeamLimit {
	refusal := sidecar.TeamSeatsRefusalOf(err)
	if refusal == nil {
		return nil
	}
	return &sidecarTeamLimit{key: refusal.LimitKey, limit: refusal.Limit, upgrade: refusal.Upgrade, known: true, sentence: sidecar.LimitSentence(refusal)}
}
