package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func TestDeviceClientSettingsInstallsPeerKeyFetcherWithoutMutatingInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientStrategy := connect.NewClientStrategy(ctx, connect.DefaultClientStrategySettings())
	defer clientStrategy.Close()
	settings := connect.DefaultClientSettings()
	originalEncryptionSettings := settings.EncryptionSettings

	clientSettings := newDeviceClientSettings(settings, "https://api.example", clientStrategy)

	connect.AssertNotEqual(t, clientSettings, settings)
	connect.AssertNotEqual(t, clientSettings.EncryptionSettings, originalEncryptionSettings)
	connect.AssertEqual(t, settings.EncryptionSettings, originalEncryptionSettings)
	connect.AssertEqual(t, settings.EncryptionSettings.NewPeerClientPublicKeyFetcher == nil, true)
	connect.AssertEqual(t, clientSettings.EncryptionSettings.NewPeerClientPublicKeyFetcher != nil, true)
}

// Device and window clients get the post-quantum identity listing, as the
// operator settings give it. Without it a required window client reads every
// provider as listing no post-quantum key and seals on Ed25519 alone, so a
// listed provider's missing proof would never be refused (connect/PQ-IDENTITY.md).
func TestDeviceClientSettingsInstallsPeerKeyListingFetcher(t *testing.T) {
	listingHash := bytes.Repeat([]byte{9}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/key/") {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(&connect.GetClientKeyResult{
			PublicKey:      []byte{1, 2, 3},
			PostQuantumKey: &connect.GetClientPostQuantumKeyResult{Kind: "ml-dsa-87", Hash: listingHash},
		})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.EnableResilient = false
	clientStrategy := connect.NewClientStrategy(ctx, strategySettings)
	defer clientStrategy.Close()
	settings := connect.DefaultClientSettings()

	clientSettings := newDeviceClientSettings(settings, server.URL, clientStrategy)

	connect.AssertEqual(t, settings.EncryptionSettings.NewPeerClientKeyListingFetcher == nil, true)
	if clientSettings.EncryptionSettings.NewPeerClientKeyListingFetcher == nil {
		t.Fatal("no listing fetcher installed")
	}
	listing, err := clientSettings.EncryptionSettings.NewPeerClientKeyListingFetcher(connect.NewId())(ctx)
	if err != nil || listing.PostQuantumKey == nil || listing.PostQuantumKey.Hash != [32]byte(listingHash) {
		t.Fatalf("listing %+v %v", listing, err)
	}
}

func TestDeviceClientSettingsPreservesConfiguredPeerKeyFetcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientStrategy := connect.NewClientStrategy(ctx, connect.DefaultClientStrategySettings())
	defer clientStrategy.Close()
	settings := connect.DefaultClientSettings()
	settings.EncryptionSettings.NewPeerClientPublicKeyFetcher = func(peerId connect.Id) func(context.Context) ([]byte, error) {
		return func(context.Context) ([]byte, error) {
			return peerId.Bytes(), nil
		}
	}

	clientSettings := newDeviceClientSettings(settings, "https://api.example", clientStrategy)
	clientId := connect.NewId()
	publicKey, err := clientSettings.EncryptionSettings.NewPeerClientPublicKeyFetcher(clientId)(ctx)

	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, publicKey, clientId.Bytes())
}

func TestNewDeviceLocalWithKeyMaterialRestoresClientKeySeed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	// Key restoration does not need the automatic network refresh worker.
	connect.AssertEqual(t, networkSpace.GetApi().CloseAndWait(ctx), nil)

	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i)
	}
	keyMaterial := NewDeviceLocalKeyMaterial(seed, nil, nil)

	clientId := connect.NewId()
	deviceLocal, err := NewDeviceLocalWithKeyMaterial(
		networkSpace,
		testingByJwt(clientId),
		"",
		"",
		"",
		NewId(),
		false,
		keyMaterial,
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	seed[0] = 99

	got := deviceLocal.GetClientKeySeed()
	connect.AssertEqual(t, got, []byte{
		0, 1, 2, 3, 4, 5, 6, 7,
		8, 9, 10, 11, 12, 13, 14, 15,
		16, 17, 18, 19, 20, 21, 22, 23,
		24, 25, 26, 27, 28, 29, 30, 31,
	})

	got[2] = 99
	connect.AssertEqual(t, deviceLocal.GetClientKeySeed()[2], byte(2))
}

func TestDeviceLocalSetKeyMaterialRestoresClientKeySeedAndNotifies(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, networkSpace.GetApi().CloseAndWait(ctx), nil)

	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(31 - i)
	}

	clientId := connect.NewId()
	deviceLocal, err := NewDeviceLocalWithDefaults(
		networkSpace,
		testingByJwt(clientId),
		"",
		"",
		"",
		NewId(),
		false,
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	listener := &testing_provideSecretKeysListener{}
	sub := deviceLocal.AddProvideSecretKeysListener(listener)
	defer sub.Close()

	deviceLocal.SetKeyMaterial(NewDeviceLocalKeyMaterial(seed, nil, nil))

	got := deviceLocal.GetClientKeySeed()
	connect.AssertEqual(t, got, seed)
	listener.with(func() {
		connect.AssertEqual(t, listener.event, true)
		connect.AssertNotEqual(t, listener.provideSecretKeyList, nil)
	})
}

func TestDeviceLocalKeyMaterialClonesBytes(t *testing.T) {
	keyMaterial := NewDeviceLocalKeyMaterial([]byte{1}, []byte{2}, []byte{3})

	clientKeySeed := keyMaterial.GetClientKeySeed()
	provideTlsCertificate := keyMaterial.GetProvideTlsCertificatePem()
	provideTlsPrivateKey := keyMaterial.GetProvideTlsPrivateKeyPem()
	clientKeySeed[0] = 9
	provideTlsCertificate[0] = 9
	provideTlsPrivateKey[0] = 9

	connect.AssertEqual(t, keyMaterial.GetClientKeySeed(), []byte{1})
	connect.AssertEqual(t, keyMaterial.GetProvideTlsCertificatePem(), []byte{2})
	connect.AssertEqual(t, keyMaterial.GetProvideTlsPrivateKeyPem(), []byte{3})
}

func TestLocalStatePersistsDeviceLocalKeyMaterial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	localState := newLocalState(ctx, t.TempDir())
	defer localState.Close()

	keyMaterial := NewDeviceLocalKeyMaterial([]byte{1}, []byte{2}, []byte{3})
	connect.AssertEqual(t, localState.SetDeviceLocalKeyMaterial(keyMaterial), nil)

	got := localState.GetDeviceLocalKeyMaterial()
	connect.AssertEqual(t, got.GetClientKeySeed(), []byte{1})
	connect.AssertEqual(t, got.GetProvideTlsCertificatePem(), []byte{2})
	connect.AssertEqual(t, got.GetProvideTlsPrivateKeyPem(), []byte{3})

	connect.AssertEqual(t, localState.SetDeviceLocalKeyMaterial(nil), nil)
	connect.AssertEqual(t, localState.GetDeviceLocalKeyMaterial(), (*DeviceLocalKeyMaterial)(nil))
}

func TestLocalStateLogoutClearsDeviceLocalKeyMaterial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	localState := newLocalState(ctx, t.TempDir())
	defer localState.Close()

	connect.AssertEqual(t, localState.SetDeviceLocalKeyMaterial(NewDeviceLocalKeyMaterial([]byte{1}, nil, nil)), nil)
	connect.AssertEqual(t, localState.Logout(), nil)
	connect.AssertEqual(t, localState.GetDeviceLocalKeyMaterial(), (*DeviceLocalKeyMaterial)(nil))
}

// TestDeviceLocalKeyMaterialIdentityStableAcrossRestart pins the
// device-identity persistence contract the apps rely on: the material a
// device EXPORTS (generated seed + provide TLS pems) is non-empty (the
// app-side save guard depends on it), restoring it reproduces the same
// public identity key and the same provide TLS cert commitment, and a start
// without material generates a fresh identity.
func TestDeviceLocalKeyMaterialIdentityStableAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, networkSpace.GetApi().CloseAndWait(ctx), nil)

	newDevice := func(keyMaterial *DeviceLocalKeyMaterial) *DeviceLocal {
		deviceLocal, err := NewDeviceLocalWithKeyMaterial(
			networkSpace,
			testingByJwt(connect.NewId()),
			"",
			"",
			"",
			NewId(),
			false,
			keyMaterial,
		)
		connect.AssertEqual(t, err, nil)
		return deviceLocal
	}

	// first start: no persisted material
	d1 := newDevice(nil)
	key1 := d1.GetPublicIdentityKey()
	cert1 := d1.GetProvideTlsCertificatePem()
	keyMaterial := d1.GetKeyMaterial()
	testingCloseAndJoin(t, "d1", d1)

	connect.AssertEqual(t, 0 < len(key1), true)
	connect.AssertNotEqual(t, keyMaterial, (*DeviceLocalKeyMaterial)(nil))
	connect.AssertEqual(t, keyMaterial.IsEmpty(), false)

	// second start with the exported material: same identity key and the
	// same provide TLS cert commitment
	d2 := newDevice(keyMaterial)
	key2 := d2.GetPublicIdentityKey()
	cert2 := d2.GetProvideTlsCertificatePem()
	testingCloseAndJoin(t, "d2", d2)
	connect.AssertEqual(t, key2, key1)
	connect.AssertEqual(t, cert2, cert1)

	// a start without material generates a fresh identity
	d3 := newDevice(nil)
	key3 := d3.GetPublicIdentityKey()
	testingCloseAndJoin(t, "d3", d3)
	connect.AssertNotEqual(t, key3, key1)
}

func testingByJwt(clientId connect.Id) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	// Match the server's client/device identity shape without registered
	// dates, which remain optional for legacy-era clients. No signing claim
	// is made: these offline tests exercise key material, not server admission.
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(
		`{"client_id":"%s","device_id":"00000000-0000-0000-0000-000000000002","network_id":"00000000-0000-0000-0000-000000000004","user_id":"00000000-0000-0000-0000-000000000003"}`,
		clientId,
	)))
	return fmt.Sprintf("%s.%s.", header, payload)
}
