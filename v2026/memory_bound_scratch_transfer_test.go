package sdk

// Scratch bounds of the transfer data path of the iOS packet tunnel: what one
// window client allocates per Pack and per frame, on its send side (frame,
// sequence and Pack build, contract, seal, resend, acknowledgement) and its
// receive side (decode, open, order and hold, acknowledgement, the tun
// write), and what it retains while many are in flight, at the 32/32 iOS
// policy (applyIosDeviceLocalSettings). The ledgers charge the bytes an owner
// holds on purpose; a budget that does not also count an operation's scratch,
// its goroutines and their stacks cannot keep the extension under its jetsam
// limit when a tunnel start's queued traffic floods in.
//
// Each test runs in a process of its own (runIsolatedLoadTest), so the
// allocation counters and the heap move only with the bubble's work. A
// per-operation test measures windows of the window client's own work (see
// memory_bound_scratch_transfer_helpers_test.go) and asserts that what one
// operation allocates fits what the ledger charges it (the cumulative
// reservations of the device's transfer root in the window), that it starts
// no goroutine, and that its pool buffers come back to the free lists: from
// the first window to the last the pools drop none for the collector, and
// they retain no more than their share of the limit (judgePools). An
// in-flight test holds n operations at a barrier and asserts that what they
// retain after a collection, heap and stacks, fits what the ledger holds for
// them plus a small allowance, and that their goroutines do not grow with n.
// The pool buffers the windows created and dropped are logged, and their top
// allocation sites when URNETWORK_TEST_SCRATCH_SITES is set.
//
// A test main fails is skipped with its measures on main ("UNBOUNDED on
// main"), the bar a fix must pass; the measures are of ten runs.

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// Operations measured per window, and windows per test.
const scratchTransferWindowOperationCount = 16
const scratchTransferWindowCount = 16

// A burst as the tun hands over at a tunnel start, and the frames of one
// coalesced Pack (a provider's socket-read batch).
const scratchTransferBurstCount = 64
const scratchTransferPackFrameCount = 8

// The in-flight rounds' operation counts.
var scratchTransferInFlightCounts = []int{64, 256, 1024}

// Logs the window client's queue and ledger limits.
func logScratchTransferSettings(t *testing.T, pair *scratchTransferPair) {
	t.Helper()
	send := pair.settings.SendBufferSettings
	receive := pair.settings.ReceiveBufferSettings
	stats := pair.memory.root.StatsWithDescendants(pair.memory.client)
	t.Logf("[scratch-transfer] settings send_sequence_buffer=%d ack_buffer=%d resend_min=%d resend_max=%d sequence_memory=%d "+
		"receive_sequence_buffer=%d receive_sequence_bytes=%d receive_queue_max=%d max_peer_sequences=%d ack_compress=%s "+
		"root_total=%d client_total=%d resend_budget=%d receive_budget=%d pack_budget=%d",
		send.SequenceBufferSize, send.AckBufferSize, send.ResendQueueMinByteCount, send.ResendQueueMaxByteCount, send.SequenceMemoryByteCount,
		receive.SequenceBufferSize, receive.SequenceBufferByteCount, receive.ReceiveQueueMaxByteCount,
		receive.MaxPeerSequenceCount, receive.AckCompressTimeout,
		stats[0].TotalByteCount, stats[1].TotalByteCount,
		send.ResendQueueBudget.TotalByteCount(), receive.ReceiveQueueBudget.TotalByteCount(), receive.PackQueueBudget.TotalByteCount())
}

// Runs a per-operation measurement in a process of its own, set up as the
// packet tunnel sets its process up, with every allocation profiled: an
// established pair in a bubble, whose windows body measures. Judged, and the
// top sites logged, after the bubble.
func runScratchTransferPerOperation(
	t *testing.T,
	operation string,
	body func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter),
) {
	t.Helper()
	runScratchTransferPerOperationJudging(t, operation, true, body)
}

// As runScratchTransferPerOperation; with judgeGoroutines false the
// goroutines the windows start are logged and not judged.
func runScratchTransferPerOperationJudging(
	t *testing.T,
	operation string,
	judgeGoroutines bool,
	body func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter),
) {
	t.Helper()
	if runIsolatedLoadTest(t) {
		return
	}
	scratchTransferSetIosProcess(t)
	scratchTransferEnableProfile()
	var meter *scratchTransferMeter
	synctest.Test(t, func(t *testing.T) {
		pair := newScratchTransferPair(t)
		pair.establish()
		logScratchTransferSettings(t, pair)
		meter = newScratchTransferMeter(pair)
		body(t, pair, meter)
		if errorCount := pair.deviceAckErrorCount.Load(); errorCount != 0 {
			t.Errorf("%d device sends ended with an error", errorCount)
		}
	})
	logScratchTransferTopSites(t, operation, meter)
	if judgeGoroutines {
		meter.cost.judge(t, operation)
	} else {
		meter.cost.judgeAllocation(t, operation)
	}
	meter.judgePools(t, operation)
}

// Windows of the device's sends: count frames each, to the bubble's
// quiescence after each send, or all at once for a burst. The provider's
// acknowledgements come between windows.
func scratchTransferSendWindows(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter, ack bool, count int, burst bool) {
	t.Helper()
	sentCount := pair.deviceAckCount.Load() + pair.deviceAckErrorCount.Load()
	window := func(measure bool) {
		frames := make([]*protocol.Frame, count)
		for i := range frames {
			frames[i] = pair.deviceFrame()
		}
		if measure {
			meter.begin()
		}
		for _, frame := range frames {
			if !pair.deviceSend(frame, ack, time.Second) {
				connect.MessagePoolReturn(frame.MessageBytes)
				t.Fatalf("send refused")
			}
			if !burst {
				synctest.Wait()
			}
		}
		synctest.Wait()
		if measure {
			meter.end(len(frames))
		}
		sentCount += int64(len(frames))
		pair.settleAcknowledged(sentCount)
	}
	for range 4 {
		window(false)
	}
	for range scratchTransferWindowCount {
		window(true)
	}
}

// The device's send of one tcp packet to its provider, on an established
// sealed sequence with its contract: the Pack build, the contract debit, the
// seal and the route write.
func TestMemoryBoundScratchTransferSendPackReliable(t *testing.T) {
	runScratchTransferPerOperation(t, "send pack reliable", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferSendWindows(t, pair, meter, true, scratchTransferWindowOperationCount, false)
	})
}

// The device's send of one udp packet, which the multi client channel sends
// without transfer acknowledgement: 0 B/op. It allocated 736 B/op while each
// send made a new SendPack (704 B) and left the sequence loop an accounting
// record of its own (connect Client.takeSendPack, noAckFastPathAccounting).
func TestMemoryBoundScratchTransferSendPackNoAck(t *testing.T) {
	runScratchTransferPerOperation(t, "send pack noack", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferSendWindows(t, pair, meter, false, scratchTransferWindowOperationCount, false)
	})
}

// A burst of 64 tcp packets handed to the device's client at once, as the
// tun hands over a tunnel start's queued traffic: per packet.
func TestMemoryBoundScratchTransferSendPackBurst(t *testing.T) {
	runScratchTransferPerOperation(t, "send pack burst", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferSendWindows(t, pair, meter, true, scratchTransferBurstCount, true)
	})
}

// The device's processing of its provider's acknowledgements: per Pack
// acknowledged. Each window's 16 sends reach the provider outside the window,
// and its acknowledgements reach the device inside it: 0 B/op. It allocated
// 29-88 B/op while each acknowledgement published the lane version map again
// (connect setLogicalLaneVersionWithLock).
func TestMemoryBoundScratchTransferAckReceive(t *testing.T) {
	runScratchTransferPerOperation(t, "ack receive", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		sentCount := pair.deviceAckCount.Load() + pair.deviceAckErrorCount.Load()
		ackMessageCount := 0
		window := func(measure bool) {
			for range scratchTransferWindowOperationCount {
				if frame := pair.deviceFrame(); !pair.deviceSend(frame, true, time.Second) {
					connect.MessagePoolReturn(frame.MessageBytes)
					t.Fatalf("send refused")
				}
				synctest.Wait()
			}
			pair.put(pair.peerIn, scratchTransferTakeWires(pair.deviceOut))
			synctest.Wait()
			time.Sleep(time.Millisecond)
			synctest.Wait()
			acks := scratchTransferTakeWires(pair.peerOut)
			if measure {
				ackMessageCount += len(acks)
				meter.begin()
			}
			pair.put(pair.deviceIn, acks)
			synctest.Wait()
			if measure {
				meter.end(scratchTransferWindowOperationCount)
			}
			sentCount += scratchTransferWindowOperationCount
			pair.settleAcknowledged(sentCount)
		}
		for range 4 {
			window(false)
		}
		for range scratchTransferWindowCount {
			window(true)
		}
		t.Logf("[scratch-transfer] ack receive ack_messages=%d", ackMessageCount)
	})
}

// The device's retransmission of tcp Packs the path lost: per Pack resent.
// Each window's 16 sends are lost, and the clock steps in 5-ms steps until the
// device's resend timers have resent them. Only the steps from the one in
// which the previous window's first resend came are measured, so the clock's
// other timers in the wait before it stay out; a window whose first resend
// comes earlier than that is not measured.
func TestMemoryBoundScratchTransferResend(t *testing.T) {
	runScratchTransferPerOperation(t, "resend", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		sentCount := pair.deviceAckCount.Load() + pair.deviceAckErrorCount.Load()
		step := 5 * time.Millisecond
		// the step of the previous window's first resend
		firstResendStep := -1
		measuredCount := 0
		window := func(measure bool) {
			for range scratchTransferWindowOperationCount {
				if frame := pair.deviceFrame(); !pair.deviceSend(frame, true, time.Second) {
					connect.MessagePoolReturn(frame.MessageBytes)
					t.Fatalf("send refused")
				}
				synctest.Wait()
			}
			// lost on the path
			scratchTransferReturnWires(scratchTransferTakeWires(pair.deviceOut))
			measuring := false
			stepCount := 0
			firstStep := -1
			for range 2000 {
				if scratchTransferWindowOperationCount <= len(pair.deviceOut) {
					break
				}
				if measure && !measuring && 0 <= firstResendStep && firstResendStep <= stepCount+1 && len(pair.deviceOut) == 0 {
					meter.begin()
					measuring = true
				}
				time.Sleep(step)
				synctest.Wait()
				stepCount += 1
				if firstStep < 0 && 0 < len(pair.deviceOut) {
					firstStep = stepCount
				}
			}
			resentCount := len(pair.deviceOut)
			if measuring {
				meter.end(resentCount)
				measuredCount += 1
			}
			if resentCount == 0 {
				t.Fatalf("nothing resent")
			}
			firstResendStep = firstStep
			sentCount += scratchTransferWindowOperationCount
			pair.settleAcknowledged(sentCount)
		}
		for range 4 {
			window(false)
		}
		for range scratchTransferWindowCount {
			window(true)
		}
		t.Logf("[scratch-transfer] resend measured_windows=%d first_resend_after=%s", measuredCount, time.Duration(firstResendStep)*step)
		if measuredCount < scratchTransferWindowCount/2 {
			t.Fatalf("%d of %d resend windows measured", measuredCount, scratchTransferWindowCount)
		}
	})
}

// The provider's Packs of count frames each to the device, written and taken
// from its route: the device's input for a receive window.
func (self *scratchTransferPair) peerPacks(packCount int, frameCount int) [][]byte {
	self.t.Helper()
	for range packCount {
		frames := make([]*protocol.Frame, frameCount)
		for i := range frames {
			frames[i] = self.peerFrame()
		}
		if frameCount == 1 {
			if !self.peerSend(frames[0], true) {
				self.t.Fatalf("provider send refused")
			}
		} else if !self.peer.SendMultiWithTimeout(frames, self.device.ClientId(), self.peerAckCallback, time.Second) {
			self.t.Fatalf("provider send refused")
		}
		synctest.Wait()
	}
	return scratchTransferTakeWires(self.peerOut)
}

// Windows of the device's receive of count Packs of frameCount frames from
// its provider: the decode, the open, the order, the tun write and the
// acknowledgement, which the window steps the clock to. Per Pack written (the
// provider may split a coalesced Pack). The Packs are written outside the
// window; inOrder false delivers the first last, so the rest are held behind
// it. A Pack the device refuses (its zero-wait handoff full) is counted, and
// recovered between windows. An idle window of the same clock step after
// each, once all is delivered and acknowledged, is the control: what the
// clock's other timers cost in the step is taken out.
func scratchTransferReceiveWindows(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter, count int, frameCount int, inOrder bool) {
	t.Helper()
	idle := newScratchTransferMeter(pair)
	ackCompress := pair.settings.ReceiveBufferSettings.AckCompressTimeout
	frameTotal := 0
	refusedTotal := int64(0)
	window := func(measure bool) {
		receivedCount := pair.deviceReceiveCount.Load()
		expectedCount := receivedCount + int64(count*frameCount)
		wires := pair.peerPacks(count, frameCount)
		if len(wires) < count {
			t.Fatalf("provider wrote %d wires for %d Packs", len(wires), count)
		}
		if measure {
			meter.begin()
		}
		if inOrder {
			pair.put(pair.deviceIn, wires)
		} else {
			pair.put(pair.deviceIn, wires[1:])
			synctest.Wait()
			pair.put(pair.deviceIn, wires[:1])
		}
		synctest.Wait()
		time.Sleep(ackCompress + time.Millisecond)
		synctest.Wait()
		if measure {
			meter.end(len(wires))
			frameTotal += count * frameCount
			refusedTotal += expectedCount - pair.deviceReceiveCount.Load()
		}
		for range 400 {
			if expectedCount <= pair.deviceReceiveCount.Load() {
				break
			}
			pair.settle(10*time.Millisecond, 1)
		}
		if got := pair.deviceReceiveCount.Load() - receivedCount; got != int64(count*frameCount) {
			t.Fatalf("device delivered %d of %d frames", got, count*frameCount)
		}
		pair.settle(10*time.Millisecond, 4)
		if measure {
			idle.begin()
			synctest.Wait()
			time.Sleep(ackCompress + time.Millisecond)
			synctest.Wait()
			idle.end(len(wires))
			pair.settle(10*time.Millisecond, 1)
		}
	}
	for range 4 {
		window(false)
	}
	for range scratchTransferWindowCount {
		window(true)
	}
	t.Logf("[scratch-transfer] receive idle control %s", idle.cost)
	meter.subtract(idle)
	t.Logf("[scratch-transfer] receive frames=%d per_frame_bytes=%d frames_refused_in_window=%d",
		frameTotal, meter.cost.allocByteCount/uint64(max(1, frameTotal)), refusedTotal)
}

// The device's receive of one provider Pack of one ip packet, in order.
func TestMemoryBoundScratchTransferReceivePackInOrder(t *testing.T) {
	runScratchTransferPerOperation(t, "receive pack in order", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferReceiveWindows(t, pair, meter, scratchTransferWindowOperationCount, 1, true)
	})
}

// A burst of 64 provider Packs reaching the device at once, as a tunnel
// start's answers do: per Pack. Before the pools were sized from the budget
// the 2-KiB class kept 96 buffers at 32/32, and each window dropped the burst's
// roots past them: 418-744 B/op. The goroutines the windows' clock step starts
// are judged by TestMemoryBoundScratchTransferReceivePackTimerGoroutines.
func TestMemoryBoundScratchTransferReceivePackBurst(t *testing.T) {
	runScratchTransferPerOperationJudging(t, "receive pack burst", false, func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferReceiveWindows(t, pair, meter, scratchTransferBurstCount, 1, true)
	})
}

// The device's receive of a provider Pack that coalesces 8 ip packets of a
// flow (the provider's return egress, SendMultiWithTimeout): per Pack. Before
// the pools were sized from the budget the 12-KiB class kept no free list at
// 32/32, so each Pack dropped its wire and its opened root: 14.3-15.3 KB/op.
// The goroutines the windows' clock step starts are judged by
// TestMemoryBoundScratchTransferReceivePackTimerGoroutines.
func TestMemoryBoundScratchTransferReceivePackMultiFrame(t *testing.T) {
	runScratchTransferPerOperationJudging(t, "receive pack multi frame", false, func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferReceiveWindows(t, pair, meter, scratchTransferWindowOperationCount, scratchTransferPackFrameCount, true)
	})
}

// The goroutines of the burst and multi frame receive windows, judged as
// every per-operation test judges them: none. The windows' clock step fires
// the sequences' deadline timers; while those were time.AfterFunc timers each
// fire ran in a goroutine of its own, 1-2 in a quarter to a third of the runs
// on a host at load 23. They now wake the sequence's own loop on their channel
// (connect 151d1b4e, sequenceDeadlineTimer).
func TestMemoryBoundScratchTransferReceivePackTimerGoroutines(t *testing.T) {
	for _, frameCount := range []int{1, scratchTransferPackFrameCount} {
		count := scratchTransferBurstCount
		if frameCount != 1 {
			count = scratchTransferWindowOperationCount
		}
		t.Run(fmt.Sprintf("frames=%d", frameCount), func(t *testing.T) {
			runScratchTransferPerOperation(t, "receive pack timer goroutines", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
				scratchTransferReceiveWindows(t, pair, meter, count, frameCount, true)
			})
		})
	}
}

// The device's receive of 16 provider Packs whose first arrives last: 15 are
// held behind the gap and delivered when it fills. Per Pack.
func TestMemoryBoundScratchTransferReceivePackOutOfOrder(t *testing.T) {
	runScratchTransferPerOperation(t, "receive pack out of order", func(t *testing.T, pair *scratchTransferPair, meter *scratchTransferMeter) {
		scratchTransferReceiveWindows(t, pair, meter, scratchTransferWindowOperationCount, 1, false)
	})
}

// Runs in-flight rounds in a process of their own: for each n, an established
// pair in a fresh bubble; load prepares the input, calls baseline, holds n
// operations at their barrier and returns how many the path admitted and the
// bytes live at the baseline that the held operations took over (the
// provider's wires); then the measure at the barrier.
//
// The first count runs twice, and its first round is not judged: a fresh
// process grows its Ps' stack caches as they first need each stack size, by up
// to two 32-KiB spans more than the round's goroutines hold, and builds what it
// builds once, about 13 KB of heap. Read as the first round's own, that put 9
// runs in 100 of the sends behind a stalled route past the allowance, all in
// that round and all by the spans.
//
// A later round can still take two such spans, about one in 100 with other
// processes busy. A judged round past the allowance is measured again, twice at
// most, and the least is judged: what the operations hold is in every
// measurement, and the runtime's spans are not.
func runScratchTransferInFlight(
	t *testing.T,
	operation string,
	goroutineBound int,
	load func(t *testing.T, pair *scratchTransferPair, n int, baseline func()) (admitted int, takenOver int64),
) {
	t.Helper()
	if runIsolatedLoadTest(t) {
		return
	}
	scratchTransferSetIosProcess(t)
	rounds := []scratchTransferInFlight{}
	warmUpCount := scratchTransferInFlightCounts[0]
	measure := func(n int, logSettings bool) scratchTransferInFlight {
		round := scratchTransferInFlight{operationCount: n}
		synctest.Test(t, func(t *testing.T) {
			pair := newScratchTransferPair(t)
			pair.establish()
			if logSettings {
				logScratchTransferSettings(t, pair)
			}
			var takenOver int64
			round.admittedCount, takenOver = load(t, pair, n, func() {
				round.before = pair.retained()
			})
			round.held = pair.retained()
			// bytes live at the baseline that the held operations took over
			round.held.heapByteCount += takenOver
		})
		return round
	}
	rounds = append(rounds, measure(warmUpCount, true))
	for _, n := range scratchTransferInFlightCounts {
		round := measure(n, false)
		for range 2 {
			if round.unchargedByteCount() <= scratchTransferRetainedAllowanceByteCount {
				break
			}
			t.Logf("[scratch-transfer] %s measured again after %s", operation, round)
			if again := measure(n, false); again.unchargedByteCount() < round.unchargedByteCount() {
				round = again
			}
		}
		rounds = append(rounds, round)
	}
	t.Logf("[scratch-transfer] %s warm-up %s", operation, rounds[0])
	judgeScratchTransferInFlight(t, operation, goroutineBound, rounds[1:])
}

// The device sends n tcp packets while its provider's acknowledgements are
// lost: each send waits for no room (a refusal is the tun's to retry), and
// every Pack the device writes is lost. The device holds what it admitted for
// resend. What it retains must fit its ledger charges, and it starts no
// goroutine for them.
func TestMemoryBoundScratchTransferSendInFlightUnacked(t *testing.T) {
	runScratchTransferInFlight(t, "send unacked", 0, func(t *testing.T, pair *scratchTransferPair, n int, baseline func()) (int, int64) {
		baseline()
		admitted := 0
		for range n {
			frame := pair.deviceFrame()
			if pair.deviceSend(frame, true, 0) {
				admitted += 1
			} else {
				connect.MessagePoolReturn(frame.MessageBytes)
			}
			synctest.Wait()
			scratchTransferReturnWires(scratchTransferTakeWires(pair.deviceOut))
		}
		return admitted, 0
	})
}

// The device sends n udp packets while its carrier's write queue is full (a
// stalled carrier, the route's channel full): each send waits for no room, and
// what the device takes in waits in its sequence before the write. NoAck
// traffic holds no resend item, so nothing of it is reserved; each Pack is
// counted from its admission until its write returns (connect
// SendPack.countQueued). What it retains must fit that count, and it starts no
// goroutine for it. 21 Packs count 58.8 KB and retain 24-104 KB, the writer's
// stack included; they counted nothing before.
func TestMemoryBoundScratchTransferSendInFlightNoAckRouteBlocked(t *testing.T) {
	runScratchTransferInFlight(t, "send noack route blocked", 0, func(t *testing.T, pair *scratchTransferPair, n int, baseline func()) (int, int64) {
		// the carrier's queue is full
		for len(pair.deviceOut) < cap(pair.deviceOut) {
			pair.deviceOut <- nil
		}
		baseline()
		admitted := 0
		for range n {
			frame := pair.deviceFrame()
			if pair.deviceSend(frame, false, 0) {
				admitted += 1
			} else {
				connect.MessagePoolReturn(frame.MessageBytes)
			}
			synctest.Wait()
		}
		return admitted, 0
	})
}

// n provider Packs reach the device while its tun write is held, as the
// tun's synchronous handoff holds it when the tun is full: the receive worker
// waits in the write and the rest queue or are refused. The device's
// acknowledgements are lost, so the provider holds its state as it was. What
// the device retains must fit its ledger charges, and it starts no goroutine
// for them.
func TestMemoryBoundScratchTransferReceiveInFlightAtTun(t *testing.T) {
	runScratchTransferInFlight(t, "receive held at tun", 0, func(t *testing.T, pair *scratchTransferPair, n int, baseline func()) (int, int64) {
		wires := pair.peerPacksUpTo(n)
		hold := make(chan struct{})
		pair.tunHold.Store(&hold)
		baseline()
		takenOver := scratchTransferWireRootByteCount(wires)
		pair.put(pair.deviceIn, wires)
		synctest.Wait()
		scratchTransferReturnWires(scratchTransferTakeWires(pair.deviceOut))
		admitted := len(wires)
		t.Cleanup(func() {
			if pair.tunHold.CompareAndSwap(&hold, nil) {
				close(hold)
			}
		})
		return admitted, takenOver
	})
}

// n provider Packs reach the device without the first, so the rest wait
// behind its gap. What the device holds must fit its ledger charges, and it
// starts no goroutine for them. Each held Pack is charged its roots and its
// owner; its place in the receive queue and its selective acknowledgement are
// counted (connect transferQueue.countIndexWithLock,
// sequenceAckWindow.countAcksWithLock). Uncounted, they put 255 held Packs 80
// KB past their charge whenever the message pool had no root to reuse, about
// one run in 200; reuse hid them in the rest.
func TestMemoryBoundScratchTransferReceiveInFlightBehindGap(t *testing.T) {
	runScratchTransferInFlight(t, "receive held behind gap", 0, func(t *testing.T, pair *scratchTransferPair, n int, baseline func()) (int, int64) {
		wires := pair.peerPacksUpTo(n)
		// the first is lost on the path
		scratchTransferReturnWires(wires[:1])
		wires = wires[1:]
		baseline()
		takenOver := scratchTransferWireRootByteCount(wires)
		pair.put(pair.deviceIn, wires)
		synctest.Wait()
		scratchTransferReturnWires(scratchTransferTakeWires(pair.deviceOut))
		return len(wires), takenOver
	})
}

// Up to n provider Packs to the device, as many as the provider writes
// before an acknowledgement: the wires its route took.
func (self *scratchTransferPair) peerPacksUpTo(n int) [][]byte {
	self.t.Helper()
	for range n {
		frame := self.peerFrame()
		ok, _ := self.peer.SendWithTimeoutDetailed(frame, self.device.ClientId(), self.peerAckCallback, 0)
		if !ok {
			connect.MessagePoolReturn(frame.MessageBytes)
		}
		synctest.Wait()
	}
	wires := scratchTransferTakeWires(self.peerOut)
	if len(wires) < 2 {
		self.t.Fatalf("provider wrote %d wires", len(wires))
	}
	return wires
}

// The pool roots of wires live at a baseline.
func scratchTransferWireRootByteCount(wires [][]byte) int64 {
	var byteCount int64
	for _, wire := range wires {
		byteCount += int64(connect.MessagePoolRootByteCount(wire))
	}
	return byteCount
}
