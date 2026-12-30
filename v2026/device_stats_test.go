package sdk

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func TestDeviceStats(t *testing.T) {
	// create stats
	// open, wait, close
	// open
	// send data
	// receive data
	// wait
	// close
	// close
	// open
	// close

	// test connect count, max connect time, net data

	deviceStats := newDeviceStats()

	connect.AssertEqual(t, deviceStats.GetConnectCount(), 0)
	connect.AssertEqual(t, deviceStats.GetNetConnectDurationSeconds(), 0)
	connect.AssertEqual(t, deviceStats.GetMaxConnectDurationSeconds(), 0)
	connect.AssertEqual(t, deviceStats.GetNetRemoteSendByteCount(), ByteCount(0))
	connect.AssertEqual(t, deviceStats.GetNetRemoteReceiveByteCount(), ByteCount(0))
	connect.AssertEqual(t, deviceStats.GetUserSuccess(), false)

	deviceStats.UpdateConnect(true)
	connectTime1 := time.Now()
	select {
	case <-time.After(1 * time.Second):
	}

	connect.AssertEqual(t, deviceStats.GetConnectCount(), 0)
	connect.AssertEqual(t, deviceStats.GetNetConnectDurationSeconds(), 0)
	connect.AssertEqual(t, deviceStats.GetMaxConnectDurationSeconds(), 0)

	deviceStats.UpdateRemoteSend(ByteCount(1024))
	deviceStats.UpdateRemoteReceive(ByteCount(1024 * 1024))

	deviceStats.UpdateConnect(true)
	connectTime2 := time.Now()

	connect.AssertEqual(t, deviceStats.GetConnectCount(), 1)
	connect.AssertEqual(t, deviceStats.GetNetConnectDurationSeconds(), int(connectTime2.Sub(connectTime1)/time.Second))
	connect.AssertEqual(t, deviceStats.GetMaxConnectDurationSeconds(), int(connectTime2.Sub(connectTime1)/time.Second))
	connect.AssertEqual(t, deviceStats.GetNetRemoteSendByteCount(), ByteCount(1024))
	connect.AssertEqual(t, deviceStats.GetNetRemoteReceiveByteCount(), ByteCount(1024*1024))

	select {
	case <-time.After(2 * time.Second):
	}

	deviceStats.UpdateRemoteSend(ByteCount(2 * 1024))
	deviceStats.UpdateRemoteReceive(ByteCount(2 * 1024 * 1024))

	deviceStats.UpdateConnect(false)
	connectTime3 := time.Now()

	connect.AssertEqual(t, deviceStats.GetConnectCount(), 2)
	connect.AssertEqual(t, deviceStats.GetNetConnectDurationSeconds(), int((connectTime2.Sub(connectTime1)+connectTime3.Sub(connectTime2))/time.Second))
	connect.AssertEqual(t, deviceStats.GetMaxConnectDurationSeconds(), int(connectTime3.Sub(connectTime2)/time.Second))
	connect.AssertEqual(t, deviceStats.GetNetRemoteSendByteCount(), ByteCount(1024)+ByteCount(2*1024))
	connect.AssertEqual(t, deviceStats.GetNetRemoteReceiveByteCount(), ByteCount(1024*1024)+ByteCount(2*1024*1024))

}

// A remote answers the device's counters, and its rpc session stays up.
func TestDeviceRemoteStats(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	settings := defaultDeviceRpcSettings()
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		testDeviceLocalSettingsRpc(),
		clientId,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceLocal.Close()

	// 3 connections of 3 minutes in all, the longest 2 minutes, and enough data
	// for GetUserSuccess
	func() {
		stats := deviceLocal.GetStats()
		stats.stateLock.Lock()
		defer stats.stateLock.Unlock()
		stats.connectCount = 3
		stats.netConnectDuration = 3 * time.Minute
		stats.maxConnectDuration = 2 * time.Minute
		stats.netRemoteSendByteCount = 1024
		stats.netRemoteReceiveByteCount = 65 * 1024 * 1024
	}()

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		settings,
		clientId,
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceRemote.Close()
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(10 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	service := deviceRemote.getService()

	stats := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetStats)
	if stats == nil {
		t.Fatal("the remote has no stats")
	}
	connect.AssertEqual(t, stats.GetConnectCount(), 3)
	connect.AssertEqual(t, stats.GetNetConnectDurationSeconds(), 180)
	connect.AssertEqual(t, stats.GetMaxConnectDurationSeconds(), 120)
	connect.AssertEqual(t, stats.GetNetRemoteSendByteCount(), ByteCount(1024))
	connect.AssertEqual(t, stats.GetNetRemoteReceiveByteCount(), ByteCount(65*1024*1024))
	connect.AssertEqual(t, stats.GetUserSuccess(), true)
	if service == nil || deviceRemote.getService() != service {
		t.Error("the read ended the rpc session")
	}

	// a remote without a service has none
	if stats := (&DeviceRemote{settings: settings}).GetStats(); stats != nil {
		t.Errorf("a remote without a service answers %v", stats)
	}
}

// The mirror carries every counter: a field that is added to DeviceStats and
// not to it is noticed here.
func TestDeviceStatsRpcCarriesEveryField(t *testing.T) {
	rpc := &DeviceStatsRpc{}
	value := reflect.ValueOf(rpc).Elem()
	for i := range value.NumField() {
		switch field := value.Field(i); field.Interface().(type) {
		case bool:
			field.SetBool(true)
		case time.Time:
			field.Set(reflect.ValueOf(time.Unix(int64(i+1), 0)))
		default:
			field.SetInt(int64(i + 1))
		}
	}
	connect.AssertEqual(t, *newDeviceStatsRpc(rpc.toDeviceStats()), *rpc)
	// all but its lock
	connect.AssertEqual(t, value.NumField(), reflect.TypeFor[DeviceStats]().NumField()-1)
}
