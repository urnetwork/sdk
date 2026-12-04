//go:build !ios_extension && !js

// The connected-apps routes (DESIGN §7.8) use the person's captured network sign-in.

package sdk

import (
	"context"
	"encoding/json"
	"time"
)

const (
	apiChargeGrantsPath      = "/oauth/charge-grants"
	apiChargeGrantRevokePath = "/oauth/charge-grant-revoke"
)

// GET /oauth/charge-grants. A grant may be present without a remembered sign-in.
type apiChargeGrantsResult struct {
	Sites []apiChargeGrantSite `json:"sites"`
}

type apiChargeGrantSite struct {
	Origin          string          `json:"origin"`
	Host            string          `json:"host"`
	Port            int             `json:"port"`
	FirstSignInTime *time.Time      `json:"first_sign_in_time"`
	LastSignInTime  *time.Time      `json:"last_sign_in_time"`
	ClientId        *Id             `json:"client_id"`
	Charge          *apiChargeGrant `json:"charge"`
}

type apiChargeGrant struct {
	GrantId        *Id       `json:"grant_id"`
	VisitorPays    string    `json:"visitor_pays"`
	IssueTime      time.Time `json:"issue_time"`
	RenewTime      time.Time `json:"renew_time"`
	ExpireTime     time.Time `json:"expire_time"`
	Revoked        bool      `json:"revoked"`
	MonthStart     string    `json:"month_start"`
	MonthByteCount int64     `json:"month_byte_count"`
}

// POST /oauth/charge-grant-revoke. The server accepts exactly one of grant ID and origin.
type apiChargeGrantRevokeArgs struct {
	GrantId *Id    `json:"grant_id,omitempty"`
	Origin  string `json:"origin,omitempty"`
}

type apiChargeGrantRevokeResult struct {
	GrantIds []*Id `json:"grant_ids"`
	Error    *struct {
		Code string `json:"code"`
	} `json:"error"`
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
