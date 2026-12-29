package sdk

// The identity rows carry the canonical hash in the forms the screens show, one
// rule for every app (owner 2026-12-08: "Fix now, through the SDK"). Each app
// grouped the hash itself, and Windows Settings grouped each provider's raw
// public key instead of its hash, so the identities it listed could not be
// compared with another device's.

// A post quantum identity device: the own key and client id, and the
// providers. Everything else panics.
type testing_postQuantumIdentityDevice struct {
	Device
	clientId           *Id
	publicKey          []byte
	providerIdentities *ProviderIdentityList
}

func (self *testing_postQuantumIdentityDevice) GetClientId() *Id {
	return self.clientId
}

func (self *testing_postQuantumIdentityDevice) GetPublicIdentityKey() []byte {
	return self.publicKey
}

func (self *testing_postQuantumIdentityDevice) GetPublicIdentityKeyHash() string {
	if len(self.publicKey) == 0 {
		return ""
	}
	return PublicIdentityKeyHash(self.publicKey)
}

func (self *testing_postQuantumIdentityDevice) GetProviderIdentities() *ProviderIdentityList {
	return self.providerIdentities
}

// the golden key of TestPublicIdentityKeyHash, 0x00..0x1f
func testing_identityKey(first byte) []byte {
	publicKey := make([]byte, 32)
	for i := range publicKey {
		publicKey[i] = first + byte(i)
	}
	return publicKey
}
