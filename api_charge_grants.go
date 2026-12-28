//go:build !ios_extension && !sidecar_page

// The connected-apps routes (DESIGN §7.8) use the person's captured network sign-in.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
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
	GrantId        *apiChargeGrantWireId `json:"grant_id"`
	VisitorPays    string                `json:"visitor_pays"`
	IssueTime      time.Time             `json:"issue_time"`
	RenewTime      time.Time             `json:"renew_time"`
	ExpireTime     time.Time             `json:"expire_time"`
	Revoked        *bool                 `json:"revoked"`
	MonthStart     string                `json:"month_start"`
	MonthByteCount *int64                `json:"month_byte_count"`
}

// Verifies required fields before any site enters the view.
func (self *apiChargeGrantsResult) valid() bool {
	return self.Sites != nil && !slices.ContainsFunc(self.Sites, func(site *apiChargeGrantSite) bool {
		if site == nil || site.Origin == "" || site.Host == "" || site.Port <= 0 || site.AcceptCharge == nil {
			return true
		}
		charge := site.Charge
		return charge != nil && (charge.GrantId == nil || charge.VisitorPays == "" ||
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
	GrantIds  []*apiChargeGrantWireId `json:"grant_ids"`
	Forgotten *bool                   `json:"forgotten"`
	Error     *struct {
		Code string `json:"code"`
	} `json:"error"`
}

// Requires the receipt's list and forgotten flag, also on typed refusals.
func (self *apiChargeGrantRevokeResult) valid() bool {
	return self.GrantIds != nil && self.Forgotten != nil && !slices.ContainsFunc(self.GrantIds, func(id *apiChargeGrantWireId) bool {
		return id == nil
	})
}

// A grant ID checked before the generic UUID decoder can normalize its separators.
type apiChargeGrantWireId struct {
	id *Id
}

func (self *apiChargeGrantWireId) UnmarshalJSON(encoded []byte) error {
	var text string
	if err := json.Unmarshal(encoded, &text); err != nil {
		return err
	}
	id := parseConnectedAppsId(text)
	if id == nil {
		return errors.New("invalid charge grant id")
	}
	self.id = id
	return nil
}

// Takes a nonzero grant or member ID spelled with canonical separators or as 32 hexadecimal digits.
func parseConnectedAppsId(text string) *Id {
	id, err := ParseId(text)
	if err != nil || id.id == [16]byte{} {
		return nil
	}
	canonical := id.String()
	if !strings.EqualFold(text, canonical) && !strings.EqualFold(text, strings.ReplaceAll(canonical, "-", "")) {
		return nil
	}
	return id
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
