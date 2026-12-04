//go:build !ios_extension && !js

// The connected-apps routes (DESIGN §7.8) use the person's captured network sign-in.

package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"time"
)

const (
	apiChargeGrantsPath      = "/oauth/charge-grants"
	apiChargeGrantRevokePath = "/oauth/charge-grant-revoke"
)

// GET /oauth/charge-grants. A grant may be present without a remembered sign-in.
type apiChargeGrantsResult struct {
	Sites []*apiChargeGrantSite `json:"sites"`
}

// One origin and its remembered renewal decision.
type apiChargeGrantSite struct {
	Origin          string          `json:"origin"`
	Host            string          `json:"host"`
	Port            int             `json:"port"`
	FirstSignInTime *time.Time      `json:"first_sign_in_time"`
	LastSignInTime  *time.Time      `json:"last_sign_in_time"`
	ClientId        *Id             `json:"client_id"`
	AcceptCharge    *bool           `json:"accept_charge"`
	Charge          *apiChargeGrant `json:"charge"`
}

// The current or historical charge grant the server included for an origin.
type apiChargeGrant struct {
	GrantId        *Id       `json:"grant_id"`
	VisitorPays    string    `json:"visitor_pays"`
	IssueTime      time.Time `json:"issue_time"`
	RenewTime      time.Time `json:"renew_time"`
	ExpireTime     time.Time `json:"expire_time"`
	Revoked        *bool     `json:"revoked"`
	MonthStart     string    `json:"month_start"`
	MonthByteCount *int64    `json:"month_byte_count"`
}

// Verifies required fields before any site enters the view.
func (self *apiChargeGrantsResult) valid() bool {
	return self.Sites != nil && !slices.ContainsFunc(self.Sites, func(site *apiChargeGrantSite) bool {
		if site == nil || site.Origin == "" || site.Host == "" || site.Port <= 0 || site.AcceptCharge == nil {
			return true
		}
		charge := site.Charge
		return charge != nil && (!apiChargeGrantIdValid(charge.GrantId) || charge.VisitorPays == "" ||
			charge.IssueTime.IsZero() || charge.RenewTime.IsZero() || charge.ExpireTime.IsZero() ||
			charge.Revoked == nil || charge.MonthStart == "" || charge.MonthByteCount == nil)
	})
}

// POST /oauth/charge-grant-revoke. The server accepts exactly one of grant ID and origin.
type apiChargeGrantRevokeArgs struct {
	GrantId *Id    `json:"grant_id,omitempty"`
	Origin  string `json:"origin,omitempty"`
}

// The revoke/forget receipt and its typed refusal, where present.
type apiChargeGrantRevokeResult struct {
	GrantIds  []*Id `json:"grant_ids"`
	Forgotten *bool `json:"forgotten"`
	Error     *struct {
		Code string `json:"code"`
	} `json:"error"`
}

// Requires the receipt's list and forgotten flag, also on typed refusals.
func (self *apiChargeGrantRevokeResult) valid() bool {
	return self.GrantIds != nil && self.Forgotten != nil && !slices.ContainsFunc(self.GrantIds, func(id *Id) bool {
		return !apiChargeGrantIdValid(id)
	})
}

// Whether the reply or action names a real, nonzero grant ID.
func apiChargeGrantIdValid(id *Id) bool {
	return id != nil && id.id != [16]byte{}
}

// Lists this sign-in's sites or sends its revoke/forget request on the captured transport.
func apiChargeGrantRequest(ctx context.Context, session *apiTeamMemberSession, path string, args *apiChargeGrantRevokeArgs, result any) error {
	var body []byte
	if args != nil {
		var err error
		body, err = json.Marshal(args)
		if err != nil {
			return err
		}
	}
	response, err := session.send(ctx, session.api.apiUrl+path, body)
	if err != nil {
		return err
	}
	return json.Unmarshal(response, result)
}
