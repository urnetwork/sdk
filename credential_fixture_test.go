package sdk

import (
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// The network, people and clients of the credential tests. They stand apart from
// api_network_credential_test.go, whose cases don't build for a page, since the
// page's own tests use them too.
const (
	credentialTestNetworkId      = "00000000-0000-0000-0000-00000000a001"
	credentialTestOtherNetworkId = "00000000-0000-0000-0000-00000000a002"
	credentialTestUserId         = "00000000-0000-0000-0000-00000000b001"
	credentialTestClientId       = "00000000-0000-0000-0000-00000000c001"
	credentialTestDeviceId       = "00000000-0000-0000-0000-00000000d001"
	credentialTestKeyClientId    = "00000000-0000-0000-0000-00000000e001"
	credentialTestExplicitByJwt  = "explicit-owner-credential"
	// a local model file's SHA-256, for the compute model routes
	credentialTestModelSha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func credentialTestJwt(t *testing.T, claims gojwt.MapClaims) string {
	t.Helper()
	now := time.Now()
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(30 * 24 * time.Hour).Unix()
	token, err := gojwt.NewWithClaims(gojwt.SigningMethodNone, claims).SignedString(gojwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	return token
}
