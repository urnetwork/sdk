//go:build !ios_extension && !js

package sdk

import (
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// ur.io and the browser extension link the sign-in's person and not the core, so the sdk reads a token's member by
// itself: for every token it names whom the core does, and nobody where the core does.
func TestSidecarPersonIsTheCoresMember(t *testing.T) {
	networkId, userId, memberId := connect.NewId().String(), connect.NewId().String(), connect.NewId().String()
	named := 0
	compare := func(name string, token string) {
		t.Helper()
		coreId, coreOk := sidecar.SidecarTokenMemberId(token)
		person, ok := sidecarPersonOf(token)
		if ok != coreOk || person.memberId != connect.Id(coreId) {
			t.Errorf("%s: the sdk names %s (%t), the core %s (%t)", name, person.memberId, ok, coreId, coreOk)
		}
		if ok {
			named += 1
		}
	}
	for name, claims := range map[string]gojwt.MapClaims{
		"a personal network's owner": {"user_id": userId},
		"a team's member":            {"user_id": userId, "member_id": memberId},
		"no user and a member":       {"member_id": memberId},
		"a member that is null":      {"user_id": userId, "member_id": nil},
		"a member that is no id":     {"user_id": userId, "member_id": "someone"},
		"a member that is a number":  {"user_id": userId, "member_id": 7},
		"a member of zeros":          {"user_id": userId, "member_id": connect.Id{}.String()},
		"nobody":                     {},
	} {
		claims["network_id"] = networkId
		token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic-person-key"))
		if err != nil {
			t.Fatal(err)
		}
		compare(name, token)
	}
	compare("no token", "")
	compare("no JWT", "not.a.token")
	if named != 3 {
		t.Fatalf("CONTROL FAILED: %d tokens name a member, and three do", named)
	}
}
