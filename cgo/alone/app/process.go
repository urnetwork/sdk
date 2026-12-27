package main

// process.go -- what holds for this whole process, read back from the sdk and the runtime once the app's start has set it
// (starts.go). The harness holds it against what the build has on a person's device (process_test.go), so that no journey is
// walked with another app's limits.

import (
	"runtime/debug"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

type processSettings struct {
	// as the start set it, and as it is now: Windows' and Linux's app lifts it while it runs ur's daemon (sdk/go_memory_limit.go)
	MemoryByteCount    int64 `json:"memory_byte_count"`
	MemoryByteCountNow int64 `json:"memory_byte_count_now"`
	// by which addresses it reaches our server
	IpFamilyPolicy int `json:"ip_family_policy"`
	// the country of the mobile network that the phone is in, "" where there is none or the app doesn't say it
	NetworkCountryCode string `json:"network_country_code"`
	ExtendersReadOnly  bool   `json:"extenders_read_only"`
}

func readProcessSettings() *processSettings {
	// a negative limit changes nothing and answers the one that holds
	memoryByteCount := debug.SetMemoryLimit(-1)
	return &processSettings{MemoryByteCount: memoryByteCount, MemoryByteCountNow: memoryByteCount, IpFamilyPolicy: sdk.GetControlIpFamilyPolicy(),
		NetworkCountryCode: connect.NetworkCountryCode(), ExtendersReadOnly: sdk.GetExtenderStoreReadOnly()}
}

// Everything as it holds now, beside the limit that the start had set.
func (self *app) processSettings() *processSettings {
	now := readProcessSettings()
	now.MemoryByteCount = self.atStart.MemoryByteCount
	return now
}
