//go:build !ios_extension

package sdk

import (
	"context"
	"testing"
)

// What each speed check row and the button draw is the sdk's to decide
// (CODESTYLE, SDK): the apps draw the fields and derive nothing.

// Every combination of a row's state, whether it is in the test, whether a test
// runs and whether it is slow draws the one indicator, ring progress and tone the
// apps drew: the ring at the latency's then the speed's progress, the spinner
// for a row of the running test with a value to come, the dash for a row not in
// it, else none; the warning tone for no answer and for a slow row done, faint
// for a row never tested, else normal.
func TestProviderSpeedRowDrawingForEveryState(t *testing.T) {
	cases := []struct {
		what      string
		running   bool
		row       ProviderSpeedResult
		indicator string
		progress  float64
		tone      string
	}{
		{what: "waiting, nothing measured", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting, nothing measured", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting, nothing measured", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting, nothing measured", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting, nothing measured", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting, nothing measured", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting, nothing measured", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting, nothing measured", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "waiting with its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "waiting with its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateWaiting, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "a state this build does not know", running: true, row: ProviderSpeedResult{State: "queued", InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "a state this build does not know", running: true, row: ProviderSpeedResult{State: "queued", InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorSpinner, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "a state this build does not know", running: true, row: ProviderSpeedResult{State: "queued", InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "a state this build does not know", running: true, row: ProviderSpeedResult{State: "queued", InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorDash, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "a state this build does not know", running: false, row: ProviderSpeedResult{State: "queued", InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "a state this build does not know", running: false, row: ProviderSpeedResult{State: "queued", InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "a state this build does not know", running: false, row: ProviderSpeedResult{State: "queued", InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "a state this build does not know", running: false, row: ProviderSpeedResult{State: "queued", InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneFaint},
		{what: "testing its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its latency", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingLatency, LatencyProgress: 0.4, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.4, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "testing its speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateTestingSpeed, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 0.7, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorRing, progress: 0.7, tone: ProviderSpeedToneNormal},
		{what: "done with a speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with a speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with a speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with a speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with a speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with a speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with a speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with a speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, HasSpeed: true, SpeedBytesPerSecond: 5_000_000, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with no speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with no speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with no speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with no speed", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with no speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with no speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "done with no speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "done with no speed", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 30, LatencyProgress: 1, SpeedProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneNormal},
		{what: "no answer", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: true, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: true, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: true, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: false, Slow: true}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
		{what: "no answer", running: false, row: ProviderSpeedResult{State: ProviderSpeedStateNoAnswer, LatencyProgress: 1, InTest: false, Slow: false}, indicator: ProviderSpeedIndicatorNone, progress: 0, tone: ProviderSpeedToneWarning},
	}
	for _, drawingCase := range cases {
		row := drawingCase.row
		indicator, progress, tone := providerSpeedRowDrawing(&row, drawingCase.running)
		if indicator != drawingCase.indicator || progress != drawingCase.progress || tone != drawingCase.tone {
			t.Errorf("%s, running %t, in the test %t, slow %t: drew %s %.2f %s, want %s %.2f %s",
				drawingCase.what, drawingCase.running, row.InTest, row.Slow,
				indicator, progress, tone, drawingCase.indicator, drawingCase.progress, drawingCase.tone)
		}
	}
}

// The rows of a running test draw as the test goes, through GetResults: a row
// being measured draws the ring at its progress, a row waiting in the test the
// spinner, a row that joined the dash on a faint line; once every row of the
// test has a result, the row that answered draws nothing on a normal line, the
// one with no answer nothing on a warning line, and the joiner nothing on a
// faint line, never tested.
func TestProviderSpeedCheckDrawsEachRowAsTheTestGoes(t *testing.T) {
	a, b, joiner := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b)
	measuring := testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)
	measuring.TestLatencyProgress = 0.4
	device.steps = [][]*Exit{{
		measuring,
		testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0),
	}}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	drawn := func(providerId *Id) *ProviderSpeedResult {
		return testingSpeedRow(vc, providerId)
	}
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "a's latency", func() bool {
		return testingSpeedRowIs(vc, a, ProviderSpeedStateTestingLatency)
	})
	if row := drawn(a); row.Indicator != ProviderSpeedIndicatorRing || row.IndicatorProgress != 0.4 || row.Tone != ProviderSpeedToneNormal {
		t.Fatalf("a measuring: %+v", row)
	}
	if row := drawn(b); row.Indicator != ProviderSpeedIndicatorSpinner || row.Tone != ProviderSpeedToneNormal {
		t.Fatalf("b waiting in the test: %+v", row)
	}

	device.setLocations(a, b, joiner)
	testingSpeedCheckUntil(t, listener, "the joiner's row", func() bool {
		return drawn(joiner) != nil
	})
	if row := drawn(joiner); row.Indicator != ProviderSpeedIndicatorDash || row.Tone != ProviderSpeedToneFaint {
		t.Fatalf("the joiner: %+v", row)
	}

	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	if row := drawn(a); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneNormal {
		t.Fatalf("a done: %+v", row)
	}
	if row := drawn(b); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneWarning {
		t.Fatalf("b with no answer: %+v", row)
	}
	if row := drawn(joiner); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneFaint {
		t.Fatalf("the joiner after the test: %+v", row)
	}
}

// The button reads what the speed check can do: disabled while not connected
// and with no provider yet, test with providers, stop while a test runs, test
// again the moment every row of the test has a result, and disabled once the
// device disconnects.
func TestProviderSpeedCheckButtonFollowsTheTest(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice()
	device.connected = false
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()
	if button := vc.GetButton(); button != ProviderSpeedButtonDisabled {
		t.Fatalf("not connected: %s", button)
	}

	device.setConnected(true)
	testingSpeedCheckUntil(t, listener, "the connection", vc.GetConnected)
	if button := vc.GetButton(); button != ProviderSpeedButtonDisabled {
		t.Fatalf("connected with no provider: %s", button)
	}

	device.setConnected(true, a)
	testingSpeedCheckUntil(t, listener, "a's row", func() bool {
		return testingSpeedRow(vc, a) != nil
	})
	if button := vc.GetButton(); button != ProviderSpeedButtonTest {
		t.Fatalf("connected with a provider: %s", button)
	}

	vc.TestConnectedProviders()
	if button := vc.GetButton(); button != ProviderSpeedButtonStop {
		t.Fatalf("a test runs: %s", button)
	}
	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	if button := vc.GetButton(); button != ProviderSpeedButtonTest {
		t.Fatalf("every row has a result: %s", button)
	}

	device.setConnected(false)
	testingSpeedCheckUntil(t, listener, "the disconnect", func() bool {
		return !vc.GetConnected()
	})
	if button := vc.GetButton(); button != ProviderSpeedButtonDisabled {
		t.Fatalf("disconnected: %s", button)
	}
}
