//go:build !sidecar_page

package sdk

// The rpc queues in the device's memory. The device process and its apps talk
// over the device rpc, whose sessions queue frames in each direction
// (device_rpc_transport.go). The device owns one budget for each direction,
// made with it from its memory target, which every rpc server it starts and
// every session of them share, and counts what they hold in its memory
// (DeviceLocal.MemoryUsed).
//
// At the bound nothing is lost. To the app, a writer waits for the queue to
// drain: the reports the device makes meanwhile coalesce, each kind keeping
// its last value (DeviceLocalRpc.enqueueReverse), and the answers to the app's
// calls wait in their turn. An app that takes nothing for MuxWriteTimeout, or
// is silent past its keepalive, ends its session, and its next one starts from
// a sync of every value. From the app, a client keeps at most eight calls in
// flight (deviceRpcMuxConn.maxCallsInFlight), far below the bound; only a peer
// that ignores that reaches it, and loses its session.

// One device's queue budgets. Safe for concurrent use.
type deviceRpcQueueMemory struct {
	sendBytes    *deviceRpcByteBudget
	receiveBytes *deviceRpcByteBudget
}

// The budgets of a device of memoryTargetByteCount, nil without a target, when
// each session has only its own bound.
func newDeviceRpcQueueMemory(memoryTargetByteCount ByteCount) *deviceRpcQueueMemory {
	if memoryTargetByteCount <= 0 {
		return nil
	}
	maxByteCount := deviceRpcQueueByteCount(memoryTargetByteCount)
	return &deviceRpcQueueMemory{
		sendBytes:    newDeviceRpcByteBudget(maxByteCount),
		receiveBytes: newDeviceRpcByteBudget(maxByteCount),
	}
}

// What both directions hold now, the sum of the most each held at once, and
// the sum of their bounds; zeros without budgets.
func (self *deviceRpcQueueMemory) stats() (usedByteCount int64, peakByteCount int64, budgetByteCount int64) {
	if self == nil {
		return 0, 0, 0
	}
	for _, budget := range []*deviceRpcByteBudget{self.sendBytes, self.receiveBytes} {
		used, peak, maxBytes := budget.stats()
		usedByteCount += used
		peakByteCount += peak
		budgetByteCount += maxBytes
	}
	return
}
