//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http

package sdk

import (
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// The user_id and, in a team, the member_id a token names.
type testingSidecarMember struct {
	userId   *Id
	memberId *Id
}

func testingSidecarPersonToken(t *testing.T, networkId connect.Id, clientId *Id, member testingSidecarMember) string {
	t.Helper()
	claims := gojwt.MapClaims{
		"network_id": networkId.String(),
		"client_id":  clientId.String(),
		"user_id":    member.userId.String(),
	}
	if member.memberId != nil {
		claims["member_id"] = member.memberId.String()
	}
	token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic-network-menu-key"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}
