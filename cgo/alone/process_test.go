//go:build sidecar_alone

package alone

// process_test.go -- what holds for a whole process: how much memory it may use, by which addresses it reaches our server, and
// the country that it says it is in. Each app of a journey has a process of its own, as on a person's device, and before the
// first thing that a person does there the process says what holds in it. A phone's journey in a process with a computer's
// limits would prove nothing for the phone, so it ends there.
//
// ur and ur.io's page aren't here: a journey runs ur itself and the page's own build, which set all this by themselves.

import (
	"encoding/json"
	"math"
)

const mib = 1024 * 1024

// The sdk's IpFamilyPolicyAuto: either family, whichever answers.
const anyIpFamily = 0

type ownProcess struct {
	memoryByteCount    int64
	networkCountryCode string
	extendersReadOnly  bool
	// it runs ur's daemon in its process, and lifts the limit meanwhile (sdk/go_memory_limit.go)
	runsDaemon bool
}

// By the build. starts_test.go reads the same values out of the apps' code.
var ownProcesses = map[string]ownProcess{
	"ios":          {memoryByteCount: 48 * mib, extendersReadOnly: true},
	"android":      {memoryByteCount: 64 * mib, networkCountryCode: "us"},
	"android-play": {memoryByteCount: 64 * mib, networkCountryCode: "us"},
	"mac":          {memoryByteCount: 192 * mib, extendersReadOnly: true},
	"mac-store":    {memoryByteCount: 192 * mib, extendersReadOnly: true},
	"windows":      {memoryByteCount: 64 * mib, runsDaemon: true},
	"linux":        {memoryByteCount: 64 * mib, runsDaemon: true},
}

// Ends the journey where the app's process isn't what its build has on a person's device. Once for each process.
func (self *App) requireOwnProcess() {
	self.t.Helper()
	want, ok := ownProcesses[self.kind]
	if !ok || !self.process().isAsked.CompareAndSwap(false, true) {
		return
	}
	answer, err := self.process().send(&request{Op: "process"})
	if err != nil {
		self.t.Fatalf("%s doesn't start: %v", self.kind, err)
	}
	holds := struct {
		MemoryByteCount    int64  `json:"memory_byte_count"`
		MemoryByteCountNow int64  `json:"memory_byte_count_now"`
		IpFamilyPolicy     int    `json:"ip_family_policy"`
		NetworkCountryCode string `json:"network_country_code"`
		ExtendersReadOnly  bool   `json:"extenders_read_only"`
	}{}
	if err := json.Unmarshal(answer, &holds); err != nil {
		self.t.Fatalf("%s's process answers %s: %v", self.kind, answer, err)
	}
	limited := holds.MemoryByteCountNow == want.memoryByteCount || want.runsDaemon && holds.MemoryByteCountNow == math.MaxInt64
	if holds.MemoryByteCount != want.memoryByteCount || !limited || holds.IpFamilyPolicy != anyIpFamily ||
		holds.NetworkCountryCode != want.networkCountryCode || holds.ExtendersReadOnly != want.extendersReadOnly {
		self.t.Fatalf("%s runs in a process that isn't its own: %s, not %+v", self.kind, answer, want)
	}
}
