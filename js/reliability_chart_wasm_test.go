//go:build js

// The account host's reliabilityChartOf as a page calls it, with the
// reliability_window of a getNetworkReliability answer: an excused bucket (a
// network-wide event that counts against no one) is a gap, not a point
// (sdk reliability_chart.go). Nothing leaves the machine.
package main

import (
	"syscall/js"
	"testing"
)

func TestAccountHostReliabilityChartOfDrawsAnExcusedBucketAsAGap(t *testing.T) {
	// loopback urls: a request the test did not mean to send fails there
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	defer awaitApiPromise(t, host.Call("close"))
	if host.Get("reliabilityChartOf").Type() != js.TypeFunction {
		t.Fatal("the account host has no reliabilityChartOf")
	}
	window := js.Global().Get("JSON").Call("parse", `{
		"mean_reliability_weight": 0.88,
		"reliability_weights": [0.9, 0, 0.9, 0.8],
		"client_counts": [3, 0, 3, 2],
		"total_client_counts": [4, 0, 4, 3],
		"excused": [false, true, false, false]
	}`)
	text := func(v js.Value) string {
		return js.Global().Get("JSON").Call("stringify", v).String()
	}

	chart := host.Call("reliabilityChartOf", window)
	if got, expected := text(chart), `{"start_index":0,"bucket_count":4,"draw_runs":[{"start_index":0,"end_index":1},{"start_index":2,"end_index":4}],"excused_runs":[{"start_index":1,"end_index":2}],"excused":[false,true,false,false],"show_excused_legend":true}`; got != expected {
		t.Fatalf("the chart is %s, not %s", got, expected)
	}

	newest := host.Call("reliabilityChartOf", window, 2)
	if got, expected := text(newest), `{"start_index":2,"bucket_count":2,"draw_runs":[{"start_index":0,"end_index":2}],"excused_runs":[],"excused":[false,false],"show_excused_legend":false}`; got != expected {
		t.Fatalf("the newest 2 buckets are %s, not %s", got, expected)
	}

	if got, expected := text(host.Call("reliabilityChartOf", js.Null())), `{"start_index":0,"bucket_count":0,"draw_runs":[],"excused_runs":[],"excused":[],"show_excused_legend":false}`; got != expected {
		t.Fatalf("no window is %s, not %s", got, expected)
	}
}
