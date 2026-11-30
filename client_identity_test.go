//go:build !js

package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A client credential of `networkId`, in the shape testingByJwt makes.
func testingByJwtForNetwork(clientId connect.Id, networkId connect.Id) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(
		`{"client_id":"%s","device_id":"00000000-0000-0000-0000-000000000002","network_id":"%s","user_id":"00000000-0000-0000-0000-000000000003"}`,
		clientId,
		networkId,
	)))
	return fmt.Sprintf("%s.%s.", header, payload)
}

// The network testingByJwt names.
var testingByJwtNetworkId = "00000000-0000-0000-0000-000000000004"

func testingSeed(first byte) []byte {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = first + byte(i)
	}
	return seed
}

const testingMeasurementKeyPem = "-----BEGIN PRIVATE KEY-----\nc3ludGhldGljIG1lYXN1cmVtZW50IGtleQ==\n-----END PRIVATE KEY-----\n"

// A local state that keeps every part of an identity.
func testingLocalStateWithIdentity(t *testing.T, ctx context.Context, networkId string) *LocalState {
	t.Helper()
	localState := newLocalState(ctx, t.TempDir())
	keyMaterial := NewDeviceLocalKeyMaterial(
		testingSeed(1),
		[]byte("synthetic provide tls certificate"),
		[]byte("synthetic provide tls private key"),
	)
	keyMaterial.networkId = networkId
	connect.AssertEqual(t, localState.SetDeviceLocalKeyMaterial(keyMaterial), nil)
	_, err := localState.GetOrCreateExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	extenderNetworkId, err := ParseId(networkId)
	connect.AssertEqual(t, err, nil)
	extenderNetworkSeed, err := connect.NewExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, localState.setExtenderNetworkKeySeed(extenderNetworkId.toConnectId(), extenderNetworkSeed, time.Unix(1_700_000_000, 0)), nil)
	connect.AssertEqual(t, os.WriteFile(
		filepath.Join(localState.localStorageDir, extenderMeasurementKeyFileName),
		[]byte(testingMeasurementKeyPem),
		LocalStorageFilePermissions,
	), nil)
	return localState
}

func TestClientIdentityMovesEveryPartBetweenLocalStates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := testingLocalStateWithIdentity(t, ctx, testingByJwtNetworkId)

	document, err := source.exportClientIdentity(nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, document.ClientKeySeed, testingSeed(1))
	connect.AssertEqual(t, document.NetworkId, testingByJwtNetworkId)
	connect.AssertNotEqual(t, document.ExtenderKeySeedHex, "")
	connect.AssertEqual(t, len(document.ExtenderNetworkKeys), 1)
	connect.AssertEqual(t, string(document.ExtenderMeasurementKeyPem), testingMeasurementKeyPem)
	documentJson, err := document.toJson()
	connect.AssertEqual(t, err, nil)

	destination := newLocalState(ctx, t.TempDir())
	// the destination had an identity of its own: every part is replaced
	_, err = destination.GetOrCreateExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	keyMaterial, err := ImportClientIdentityJson(destination, documentJson, testingByJwt(connect.NewId()))
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, keyMaterial.GetClientKeySeed(), testingSeed(1))
	connect.AssertEqual(t, keyMaterial.networkId, testingByJwtNetworkId)

	moved, err := destination.exportClientIdentity(nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, moved.equal(document), true)
	sourceSeed, err := source.GetOrCreateExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	destinationSeed, err := destination.GetOrCreateExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, destinationSeed, sourceSeed)
}

// One network's identity never runs under another network's client, and a
// refused document writes nothing.
func TestClientIdentityImportRefusesAnotherNetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := testingLocalStateWithIdentity(t, ctx, testingByJwtNetworkId)
	document, err := source.exportClientIdentity(nil)
	connect.AssertEqual(t, err, nil)
	documentJson, err := document.toJson()
	connect.AssertEqual(t, err, nil)

	destination := newLocalState(ctx, t.TempDir())
	_, err = ImportClientIdentityJson(destination, documentJson, testingByJwtForNetwork(connect.NewId(), connect.NewId()))
	connect.AssertNotEqual(t, err, nil)
	stored, err := destination.LoadDeviceLocalKeyMaterial()
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, stored == nil, true)
	_, err = os.Stat(filepath.Join(destination.localStorageDir, extenderKeyFileName))
	connect.AssertEqual(t, os.IsNotExist(err), true)
}

func TestClientIdentityParseErrorsDoNotQuoteTheDocument(t *testing.T) {
	secret := "c2VjcmV0LWtleS1ieXRlcy1ub3QtZm9yLWxvZ3M"
	for _, documentJson := range []string{
		`{"version":1,"client_key_seed":12,"network_id":"` + secret + `"}`,
		`{"version":"` + secret + `"}`,
		secret,
	} {
		_, err := parseClientIdentityJson(documentJson)
		connect.AssertNotEqual(t, err, nil)
		connect.AssertEqual(t, strings.Contains(err.Error(), secret), false)
	}
}

func TestClientIdentityRejectsMalformedDocuments(t *testing.T) {
	valid := func() *clientIdentityDocument {
		return &clientIdentityDocument{
			Version:       clientIdentityDocumentVersion,
			NetworkId:     testingByJwtNetworkId,
			ClientKeySeed: testingSeed(3),
		}
	}
	connect.AssertEqual(t, valid().validate(), nil)
	for _, c := range []struct {
		name   string
		change func(document *clientIdentityDocument)
	}{
		{"version", func(document *clientIdentityDocument) { document.Version = 2 }},
		{"no client key", func(document *clientIdentityDocument) { document.ClientKeySeed = nil }},
		{"short client key", func(document *clientIdentityDocument) { document.ClientKeySeed = testingSeed(3)[:31] }},
		{"network", func(document *clientIdentityDocument) { document.NetworkId = "not a network" }},
		{"half tls", func(document *clientIdentityDocument) { document.ProvideTlsCertificatePem = []byte("certificate") }},
		{"extender key", func(document *clientIdentityDocument) { document.ExtenderKeySeedHex = "zz" }},
		{"extender network", func(document *clientIdentityDocument) {
			document.ExtenderNetworkKeys = map[string]*extenderNetworkKeyState{"not a network": {SeedHex: connect.ExtenderKeySeedHex(testingSeed(4))}}
		}},
		{"extender network key", func(document *clientIdentityDocument) {
			document.ExtenderNetworkKeys = map[string]*extenderNetworkKeyState{testingByJwtNetworkId: {SeedHex: "zz"}}
		}},
		{"empty extender network key", func(document *clientIdentityDocument) {
			document.ExtenderNetworkKeys = map[string]*extenderNetworkKeyState{testingByJwtNetworkId: nil}
		}},
		{"oversized measurement key", func(document *clientIdentityDocument) {
			document.ExtenderMeasurementKeyPem = make([]byte, clientIdentityMeasurementKeyMaxBytes+1)
		}},
	} {
		document := valid()
		c.change(document)
		if document.validate() == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

// A part the document does not carry stays as the destination has it; the
// handed over parts converge when the other side hands its identity back.
func TestClientIdentityImportLeavesThePartsItDoesNotCarry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	destination := newLocalState(ctx, t.TempDir())
	measurementKeyPath := filepath.Join(destination.localStorageDir, extenderMeasurementKeyFileName)
	connect.AssertEqual(t, os.WriteFile(measurementKeyPath, []byte(testingMeasurementKeyPem), LocalStorageFilePermissions), nil)

	document := &clientIdentityDocument{
		Version:       clientIdentityDocumentVersion,
		ClientKeySeed: testingSeed(5),
	}
	documentJson, err := document.toJson()
	connect.AssertEqual(t, err, nil)
	keyMaterial, err := ImportClientIdentityJson(destination, documentJson, testingByJwt(connect.NewId()))
	connect.AssertEqual(t, err, nil)
	// a document that names no network takes the credential's
	connect.AssertEqual(t, keyMaterial.networkId, testingByJwtNetworkId)
	measurementKey, err := os.ReadFile(measurementKeyPath)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(measurementKey), testingMeasurementKeyPem)
}

// The tunnel answers the app with what its running client presents.
func TestExportClientIdentityJsonFromARunningDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, networkSpace.GetApi().CloseAndWait(ctx), nil)

	device, err := NewDeviceLocalWithKeyMaterial(
		networkSpace,
		testingByJwt(connect.NewId()),
		"",
		"",
		"",
		NewId(),
		false,
		NewDeviceLocalKeyMaterial(testingSeed(7), nil, nil),
	)
	connect.AssertEqual(t, err, nil)
	defer device.Close()

	identityJson, err := ExportClientIdentityJson(device)
	connect.AssertEqual(t, err, nil)
	document, err := parseClientIdentityJson(identityJson)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, document.ClientKeySeed, testingSeed(7))
	connect.AssertEqual(t, document.NetworkId, testingByJwtNetworkId)

	_, err = ExportClientIdentityJson(nil)
	connect.AssertNotEqual(t, err, nil)
}

// What the app hands the tunnel is what the tunnel's next device presents:
// the client key and the extender identity.
func TestImportedClientIdentityIsWhatTheNextDevicePresents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := testingLocalStateWithIdentity(t, ctx, testingByJwtNetworkId)
	document, err := source.exportClientIdentity(nil)
	connect.AssertEqual(t, err, nil)
	// the extender identity of the network, not a replacement key
	document.ExtenderNetworkKeys = nil
	documentJson, err := document.toJson()
	connect.AssertEqual(t, err, nil)

	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, networkSpace.GetApi().CloseAndWait(ctx), nil)
	byClientJwt := testingByJwt(connect.NewId())
	keyMaterial, err := ImportClientIdentityJson(networkSpace.asyncLocalState.localState, documentJson, byClientJwt)
	connect.AssertEqual(t, err, nil)

	device, err := NewDeviceLocalWithKeyMaterial(networkSpace, byClientJwt, "", "", "", NewId(), false, keyMaterial)
	connect.AssertEqual(t, err, nil)
	defer device.Close()
	connect.AssertEqual(t, device.GetClientKeySeed(), testingSeed(1))
	sourceExtenderSeed, err := source.GetOrCreateExtenderKeySeed()
	connect.AssertEqual(t, err, nil)
	// a space with local state presents its own `.extender_key`, the imported one
	connect.AssertEqual(t, networkSpace.extenderIdentityKeySeed(), sourceExtenderSeed)
}

func TestClientIdentityDocumentEquality(t *testing.T) {
	a := &clientIdentityDocument{Version: clientIdentityDocumentVersion, ClientKeySeed: testingSeed(1)}
	b := &clientIdentityDocument{Version: clientIdentityDocumentVersion, ClientKeySeed: testingSeed(1)}
	c := &clientIdentityDocument{Version: clientIdentityDocumentVersion, ClientKeySeed: testingSeed(2)}
	connect.AssertEqual(t, a.equal(b), true)
	connect.AssertEqual(t, a.equal(c), false)
	var none *clientIdentityDocument
	connect.AssertEqual(t, none.equal(nil), true)
	connect.AssertEqual(t, a.equal(nil), false)
	encoded, err := json.Marshal(a)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, strings.Contains(string(encoded), `"version":1`), true)
}
