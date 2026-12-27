//go:build !ios_extension && !sidecar_page

package sdk

// Who writes to support, as the device's own sign-in says it: it is there where no Sidecar runs, and where the account's
// own credential names nobody.
type sidecarSupportPerson struct {
	networkId string
	userId    string
}

// Zero while nobody is signed in to api.
func sidecarSupportPersonOf(api *Api) sidecarSupportPerson {
	if api == nil {
		return sidecarSupportPerson{}
	}
	claims, ok := unverifiedCredentialClaims(api.GetByJwt())
	if !ok {
		return sidecarSupportPerson{}
	}
	networkId, _ := claims["network_id"].(string)
	userId, _ := claims["user_id"].(string)
	return sidecarSupportPerson{networkId: networkId, userId: userId}
}

// "" where the sign-in doesn't say it all: then no draft is kept for anybody.
func (self sidecarSupportPerson) id() string {
	if self.networkId == "" || self.userId == "" {
		return ""
	}
	return self.networkId + "/" + self.userId
}
