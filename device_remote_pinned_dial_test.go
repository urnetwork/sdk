package sdk

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A DeviceRemote built with the defaults dials nothing until SetRpcServer
// pins its device's listener, and then dials only that listener, with mTLS.
// Before the fix it dialed the default loopback address in plaintext from
// construction, so whatever local process held that port first was sent the
// remote's sync and then its api calls with the jwt. Here a plaintext listener
// holds the default address the whole time and must never be dialed.
func TestDeviceRemoteWithDefaultsDialsOnlyItsPinnedServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// the impostor: holds the default address, counts and drops every dial
	impostor, err := net.Listen("tcp", resolveDeviceRpcDefaultAddress())
	connect.AssertEqual(t, err, nil)
	defer impostor.Close()
	var impostorDials atomic.Int64
	go func() {
		for {
			conn, err := impostor.Accept()
			if err != nil {
				return
			}
			impostorDials.Add(1)
			conn.Close()
		}
	}()

	networkSpace, _, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		panic(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	// the app's remote is built with the device's client jwt
	byJwt := testingClientJwtForIdentity(t, clientId.String(), connect.NewId().String())

	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	connect.AssertEqual(t, err, nil)
	hostPort := testing_freeHostPort()

	deviceLocalSettings := DefaultDeviceLocalSettings()
	deviceLocalSettings.Verbose = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		deviceLocalSettings,
		clientId,
	)
	if err != nil {
		panic(err)
	}
	defer deviceLocal.Close()
	connect.AssertEqual(t,
		deviceLocal.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort), nil)

	deviceRemote, err := NewDeviceRemoteWithDefaults(networkSpace, byJwt, instanceId)
	connect.AssertEqual(t, err, nil)
	defer deviceRemote.Close()

	// the root cause: no transport before the listener is pinned
	unpinned := func() deviceRpcDialer {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return deviceRemote.dialer
	}()
	connect.AssertEqual(t, unpinned == nil, true)

	connect.AssertEqual(t,
		deviceRemote.SetRpcServer(keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), hostPort), nil)
	pinned := func() deviceRpcDialer {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return deviceRemote.dialer
	}()
	websocketDialer, ok := pinned.(*WebsocketDeviceRpcDialer)
	connect.AssertEqual(t, ok, true)
	connect.AssertEqual(t, websocketDialer.useMtls, true)

	// the composed path: the remote syncs with its pinned device, and in all
	// that time it never dialed the default address
	connect.AssertEqual(t, deviceRemote.waitForSync(10*time.Second), true)
	connect.AssertEqual(t, impostorDials.Load(), int64(0))
}
