package main

/*
#include <stdint.h>
*/
import "C"

import (
	"github.com/urnetwork/sdk/v2026"
	"github.com/urnetwork/sdk/v2026/hotspot"
)

// the hotspot proxy of a desktop device process (sdk/hotspot): the windows
// service and the linux daemon start it for the device they run, and the apps
// reach it through the device api (urnet_device_*_hotspot_proxy_*).
// keep the declaration in gen/gen.go manualHeaderSection in sync.

// Starts the device's hotspot proxy, which finds the system's hotspot while
// its owner has it on and lives as long as the device: closing the device
// closes it. Call right after the device is made, before its rpc server, so a
// remote's queued choice finds it. A second call replaces the first proxy.
//
//export urnet_device_local_start_hotspot_proxy
func urnet_device_local_start_hotspot_proxy(self C.uint64_t) {
	defer cgoGuard("urnet_device_local_start_hotspot_proxy")
	self_, ok := resolveHandle[*sdk.DeviceLocal](uint64(self), "urnet_device_local_start_hotspot_proxy")
	if !ok || self_ == nil {
		return
	}
	hotspot.StartHotspotProxy(self_)
}
