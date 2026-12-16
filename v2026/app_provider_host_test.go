//go:build !js && !ios_extension

package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The app's network space as the app hands it over (NetworkSpace.ToJson).
func testingAppProviderSpaceJson(t *testing.T) string {
	t.Helper()
	spaceJson, err := json.Marshal(&ExportNetworkSpace{
		Key: &NetworkSpaceKey{HostName: "test", EnvName: "test"},
		Values: &NetworkSpaceValues{
			Bundled:                  true,
			NetExposeServerIps:       true,
			NetExposeServerHostNames: true,
		},
	})
	connect.AssertEqual(t, err, nil)
	return string(spaceJson)
}

func testingAppProviderSpaceHost(t *testing.T) *appProviderSpaceHost {
	t.Helper()
	host := &appProviderSpaceHost{
		storagePath:           t.TempDir(),
		deviceDescription:     "test",
		deviceSpec:            "test",
		appVersion:            "0.0.0",
		memoryTargetByteCount: 32 * 1024 * 1024,
		log:                   connect.DefaultLogger(),
	}
	t.Cleanup(host.close)
	return host
}

func testingAppProviderSpaceIdentity(t *testing.T) appProviderIdentity {
	clientId := connect.NewId()
	return appProviderIdentity{
		networkSpaceJson: testingAppProviderSpaceJson(t),
		byClientJwt:      testingByJwt(clientId),
		instanceId:       NewId().String(),
		clientId:         clientId.String(),
	}
}

func testingStopAppProviderDevice(device appProviderDevice) {
	device.close()
	<-device.done()
}

// The app's device provides and nothing else: no tunnel, no destination, and
// the identity it makes is kept for the next start and for the tunnel.
func TestAppProviderSpaceHostBuildsAProviderOnlyDevice(t *testing.T) {
	host := testingAppProviderSpaceHost(t)
	identity := testingAppProviderSpaceIdentity(t)

	device, err := host.startDevice(identity, appProviderRpc{}, true)
	connect.AssertEqual(t, err, nil)
	deviceLocal := device.(*appProviderLocalDevice).device
	connect.AssertEqual(t, deviceLocal.GetTunnelStarted(), false)
	connect.AssertEqual(t, deviceLocal.GetConnectEnabled(), false)
	connect.AssertEqual(t, deviceLocal.GetProvidePaused(), true)
	document, err := device.clientIdentity()
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(document.ClientKeySeed), 32)
	connect.AssertEqual(t, document.NetworkId, testingByJwtNetworkId)
	testingStopAppProviderDevice(device)

	stored, err := host.storedClientIdentity(identity)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, stored.ClientKeySeed, document.ClientKeySeed)

	next, err := host.startDevice(identity, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, next.(*appProviderLocalDevice).device.GetClientKeySeed(), document.ClientKeySeed)
	testingStopAppProviderDevice(next)
}

// A destination saved through the app's device is dropped at its next start,
// not restored as a consumer.
func TestAppProviderSpaceHostDropsASavedDestination(t *testing.T) {
	host := testingAppProviderSpaceHost(t)
	identity := testingAppProviderSpaceIdentity(t)
	device, err := host.startDevice(identity, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	testingStopAppProviderDevice(device)

	_, localState, err := host.space(identity)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, localState.SetConnectLocation(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}), nil)
	connect.AssertEqual(t, localState.GetConnectLocation() != nil, true)

	next, err := host.startDevice(identity, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	defer testingStopAppProviderDevice(next)
	nextLocal := next.(*appProviderLocalDevice).device
	connect.AssertEqual(t, nextLocal.GetConnectEnabled(), false)
	connect.AssertEqual(t, nextLocal.GetConnectLocation() == nil, true)
	connect.AssertEqual(t, localState.GetConnectLocation() == nil, true)
}

// The identity the tunnel hands over is what the app's next device presents.
func TestAppProviderSpaceHostAdoptsAHandedOverIdentity(t *testing.T) {
	host := testingAppProviderSpaceHost(t)
	identity := testingAppProviderSpaceIdentity(t)
	document := &clientIdentityDocument{
		Version:       clientIdentityDocumentVersion,
		NetworkId:     testingByJwtNetworkId,
		ClientKeySeed: testingSeed(21),
	}
	connect.AssertEqual(t, host.adoptClientIdentity(identity, document), nil)

	device, err := host.startDevice(identity, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	defer testingStopAppProviderDevice(device)
	connect.AssertEqual(t, device.(*appProviderLocalDevice).device.GetClientKeySeed(), testingSeed(21))
}

// A sign-out wipes the provider's storage of the client: the next client
// starts on its own identity.
func TestAppProviderSpaceHostSignOutWipesTheIdentity(t *testing.T) {
	host := testingAppProviderSpaceHost(t)
	identity := testingAppProviderSpaceIdentity(t)
	device, err := host.startDevice(identity, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	testingStopAppProviderDevice(device)

	connect.AssertEqual(t, host.signOut(identity), nil)
	stored, err := host.storedClientIdentity(identity)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, stored == nil, true)
}

// Another instance of the same network resets the stored auth, as the tunnel
// does, and keeps the network's identity; another network's starts fresh.
func TestAppProviderSpaceHostResetsStaleAuthLikeTheTunnel(t *testing.T) {
	host := testingAppProviderSpaceHost(t)
	first := testingAppProviderSpaceIdentity(t)
	device, err := host.startDevice(first, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	firstSeed := device.(*appProviderLocalDevice).device.GetClientKeySeed()
	testingStopAppProviderDevice(device)

	sameNetwork := testingAppProviderSpaceIdentity(t)
	device, err = host.startDevice(sameNetwork, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, device.(*appProviderLocalDevice).device.GetClientKeySeed(), firstSeed)
	testingStopAppProviderDevice(device)

	otherClientId := connect.NewId()
	otherNetwork := appProviderIdentity{
		networkSpaceJson: testingAppProviderSpaceJson(t),
		byClientJwt:      testingByJwtForNetwork(otherClientId, connect.NewId()),
		instanceId:       NewId().String(),
		clientId:         otherClientId.String(),
	}
	device, err = host.startDevice(otherNetwork, appProviderRpc{}, false)
	connect.AssertEqual(t, err, nil)
	defer testingStopAppProviderDevice(device)
	connect.AssertNotEqual(t, device.(*appProviderLocalDevice).device.GetClientKeySeed(), firstSeed)
}
