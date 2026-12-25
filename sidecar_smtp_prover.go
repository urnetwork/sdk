//go:build !ios_extension && !js

package sdk

import (
	"runtime"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/smtpproof"
	"github.com/urnetwork/sidecar/zk/vole"
)

// What proves the member's mail to addresses outside URnetwork on this device (sidecar's DESIGN.md 14.9; owner decision
// 1214). It has no key files to fetch, and the core times it at idle only once mail is on here. It works inside the app's
// own process: the network extension never links it.
func newSidecarSmtpProver(hostClass *sidecarHostClass) sidecar.SmtpProver {
	return smtpproof.NewProverF2(smtpproof.DefaultProverSettings(), hostClass.proofSettings(runtime.NumCPU()))
}

// The class's threads and memory for a proof on a device of cpuCount processors, one of which stays free for the app.
func (self *sidecarHostClass) proofSettings(cpuCount int) *vole.ProveSettings {
	settings := vole.DefaultProveSettings()
	settings.Workers = max(1, min(self.proofWorkerMaxCount, cpuCount-1))
	settings.RowMemoryMaxByteCount = self.proofRowMemoryByteCount
	return settings
}
