package sdk

import (
	"encoding/json"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// An id's text is taken in either form, in either case, and in no other.
func TestIdTextIsTakenInEitherForm(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	for _, text := range []string{dashed, digits, "0A9F1C22-3B4D-4E5F-8A6B-7C8D9E0F1A2B", "0A9F1C223B4D4E5F8A6B7C8D9E0F1A2B"} {
		id, err := ParseId(text)
		if err != nil || id.String() != dashed || idTextOf(text) != dashed || idDigitsOf(text) != digits {
			t.Fatalf("%q was read as %v, %v", text, id, err)
		}
		var read Id
		if err := json.Unmarshal([]byte(`"`+text+`"`), &read); err != nil || read != *id || read.IdStr != dashed {
			t.Fatalf("%q in JSON was read as %v, %v", text, read, err)
		}
		if given, ok := givenId(text); !ok || given.String() != dashed {
			t.Fatalf("%q names no id", text)
		}
	}
	for _, text := range []string{
		"", "device", digits[1:], digits + "0", dashed + "0", "g" + digits[1:], " " + digits, digits + "\n", "{" + dashed + "}",
		"0a9f1c22x3b4dx4e5fx8a6bx7c8d9e0f1a2b", "0a9f1c223-b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c22-3b4d4e5f-8a6b7c8d9e0f1a2b",
	} {
		if _, err := ParseId(text); err == nil {
			t.Fatalf("%q was read as an id", text)
		}
		if _, ok := givenId(text); ok || idTextOf(text) != text || idDigitsOf(text) != text {
			t.Fatalf("%q was changed", text)
		}
	}
	for _, encoded := range []string{`null`, `""`, `12345678901234567890123456789012`, `1234567890123456789012345678901234`, `"\u0030a9f1c223b4d4e5f8a6b7c8d9e0f1"`} {
		var read Id
		if err := read.UnmarshalJSON([]byte(encoded)); err == nil {
			t.Fatalf("%s was read as an id", encoded)
		}
	}
	if _, ok := givenId("00000000000000000000000000000000"); ok {
		t.Fatal("the zero id names something")
	}
}

// A harness is one harness in both spellings of its device's id, and a name that is no device's stays as it is.
func TestSidecarHarnessNameHasOneText(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	if sidecarHarnessNameOf(sidecarSessionHolderDevice+digits) != sidecarSessionHolderDevice+dashed ||
		sidecarHarnessNameOf(sidecarSessionHolderDevice+dashed) != sidecarSessionHolderDevice+dashed {
		t.Fatal("the two spellings of a device's harness differ")
	}
	for _, name := range []string{"", digits, SidecarHarnessEnclave + ":" + digits, sidecarSessionHolderDevice + "laptop"} {
		if sidecarHarnessNameOf(name) != name {
			t.Fatalf("%q was changed", name)
		}
	}
}

// The confirmed Team is the sign-in's own in both spellings of its ids, and another one's in neither.
func TestTeamDeletionConfirmationTakesEitherSpelling(t *testing.T) {
	const network, member = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "1b9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b"
	byJwt := credentialTestJwt(t, gojwt.MapClaims{"network_id": network, "network_name": "team", "user_id": member, "member_id": member})
	for _, text := range []func(string) string{idTextOf, idDigitsOf} {
		for _, asked := range []struct {
			network string
			member  string
			want    bool
		}{{network, member, true}, {member, member, false}, {network, network, false}} {
			confirmation := &teamDeletionConfirmation{NetworkId: text(asked.network), NetworkName: "team", MemberId: text(asked.member)}
			if confirmation.matches(byJwt) != asked.want {
				t.Fatalf("the confirmation %+v matches: %t", confirmation, !asked.want)
			}
		}
	}
	// the personal network of a member's sign-in, never the Team itself in another spelling
	named := &NetworkDeleteResult{DeletedNetworkId: idDigitsOf(network)}
	if named.checkPersonalNetwork(byJwt, false); named.DeletedNetworkId != "" {
		t.Fatal("the active Team was named as the personal network")
	}
	named = &NetworkDeleteResult{DeletedNetworkId: idDigitsOf(member)}
	if named.checkPersonalNetwork(byJwt, false); named.DeletedNetworkId != member {
		t.Fatalf("the personal network was named as %q", named.DeletedNetworkId)
	}
}
