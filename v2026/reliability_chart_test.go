package sdk

// reliability_chart_test.go -- an excused bucket of a reliability window (a
// network-wide event that counts against no one) is never drawn as a point
// (reliability_chart.go).

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// The window of a GET /network/reliability answer, read as the api reads it.
func reliabilityWindowOfAnswer(t *testing.T, answer string) *ReliabilityWindow {
	t.Helper()
	result := &GetNetworkReliabilityResult{}
	if err := json.Unmarshal([]byte(answer), result); err != nil {
		t.Fatal(err)
	}
	if result.ReliabilityWindow == nil {
		t.Fatal("no window")
	}
	return result.ReliabilityWindow
}

// One point a chart draws: the series, the window's bucket and its value.
type reliabilityChartPoint struct {
	series      string
	windowIndex int
	value       float64
}

// The points each series draws, walking the chart's draw runs the way every
// app does.
func reliabilityChartPoints(window *ReliabilityWindow, chart *ReliabilityChart) []reliabilityChartPoint {
	points := []reliabilityChartPoint{}
	for _, run := range chart.DrawRuns.values {
		for i := run.StartIndex; i < run.EndIndex; i += 1 {
			windowIndex := chart.StartIndex + i
			if windowIndex < len(window.ReliabilityWeights.values) {
				points = append(points, reliabilityChartPoint{series: "reliability_weights", windowIndex: windowIndex, value: window.ReliabilityWeights.values[windowIndex]})
			}
			if windowIndex < len(window.ClientCounts.values) {
				points = append(points, reliabilityChartPoint{series: "client_counts", windowIndex: windowIndex, value: float64(window.ClientCounts.values[windowIndex])})
			}
			if windowIndex < len(window.TotalClientCounts.values) {
				points = append(points, reliabilityChartPoint{series: "total_client_counts", windowIndex: windowIndex, value: float64(window.TotalClientCounts.values[windowIndex])})
			}
		}
	}
	return points
}

// The runs as "start-end", for comparing.
func reliabilityChartRunsText(runs *ReliabilityChartRunList) []string {
	texts := []string{}
	for _, run := range runs.values {
		texts = append(texts, fmt.Sprintf("%d-%d", run.StartIndex, run.EndIndex))
	}
	return texts
}

// The root cause (provider charts, 2026-12-14): a bucket the scorer set aside
// for the whole network came back as zero, and the chart drew it, so every
// provider's chart dipped at the same moments and read as outages. A fully
// excused bucket yields no point in any series: not the zero an older server
// sent, and no other value.
func TestReliabilityChartExcusedBucketYieldsNoPoint(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"mean_reliability_weight": 0.88,
		"bucket_duration_seconds": 900,
		"reliability_weights": [0.9, 0.85, 0, 0, 0.9],
		"client_counts": [3, 3, 0, 0, 3],
		"total_client_counts": [4, 4, 0, 0, 4],
		"excused": [false, false, true, true, false]
	}}`)
	chart := ReliabilityChartOf(window)

	points := reliabilityChartPoints(window, chart)
	if len(points) == 0 {
		t.Fatal("the chart draws nothing")
	}
	for _, point := range points {
		if window.Excused.Get(point.windowIndex) {
			t.Errorf("%s draws a point at excused bucket %d (%v)", point.series, point.windowIndex, point.value)
		}
		if point.value == 0 {
			t.Errorf("%s draws a zero point at bucket %d", point.series, point.windowIndex)
		}
	}
	if texts := reliabilityChartRunsText(chart.ExcusedRuns); !slices.Equal(texts, []string{"2-4"}) {
		t.Errorf("the band covers %v, not 2-4", texts)
	}
	if !chart.ShowExcusedLegend {
		t.Error("the legend does not explain the band")
	}
	// the average is the server's
	if window.MeanReliabilityWeight != 0.88 {
		t.Errorf("the average is %v, not the server's 0.88", window.MeanReliabilityWeight)
	}
}

// The server fills an excused bucket from the bucket before it, so that apps
// without the flag draw a flat line. The chart still draws a gap there: the
// fill is not a measurement of the network.
func TestReliabilityChartDrawsAFilledBucketAsAGap(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0.9, 0.85, 0.85, 0.9],
		"client_counts": [3, 2, 2, 3],
		"total_client_counts": [4, 3, 3, 4],
		"excused": [false, false, true, false]
	}}`)
	chart := ReliabilityChartOf(window)
	for _, point := range reliabilityChartPoints(window, chart) {
		if point.windowIndex == 2 {
			t.Errorf("%s draws the fill of excused bucket 2 (%v)", point.series, point.value)
		}
	}
	if texts := reliabilityChartRunsText(chart.DrawRuns); !slices.Equal(texts, []string{"0-2", "3-4"}) {
		t.Errorf("the lines run %v, not 0-2 and 3-4", texts)
	}
}

// A bucket only this network missed is its own outage: it is not excused, and
// its zero is drawn.
func TestReliabilityChartDrawsTheNetworksOwnOutage(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0.9, 0, 0.9],
		"client_counts": [3, 0, 3],
		"total_client_counts": [4, 0, 4],
		"excused": [false, false, false]
	}}`)
	chart := ReliabilityChartOf(window)
	zeros := 0
	for _, point := range reliabilityChartPoints(window, chart) {
		if point.windowIndex == 1 && point.value == 0 {
			zeros += 1
		}
	}
	if zeros != 3 {
		t.Errorf("the outage draws %d zero points, not one in each of the 3 series", zeros)
	}
	if chart.ShowExcusedLegend || chart.ExcusedRuns.Len() != 0 {
		t.Error("an outage of the network alone is shown as excused")
	}
}

// An older server sends no flags: nothing is excused, and every bucket draws
// as before, its zeros included.
func TestReliabilityChartWithoutFlagsExcusesNothing(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"mean_reliability_weight": 0.6,
		"reliability_weights": [0.9, 0, 0.9],
		"client_counts": [3, 0, 3],
		"total_client_counts": [4, 0, 4]
	}}`)
	if window.Excused != nil {
		t.Fatalf("an answer without flags reads as flags %v", window.Excused.getAll())
	}
	chart := ReliabilityChartOf(window)
	if chart.BucketCount != 3 {
		t.Fatalf("%d buckets, not 3", chart.BucketCount)
	}
	if texts := reliabilityChartRunsText(chart.DrawRuns); !slices.Equal(texts, []string{"0-3"}) {
		t.Errorf("the lines run %v, not 0-3", texts)
	}
	if chart.ExcusedRuns.Len() != 0 || chart.ShowExcusedLegend {
		t.Error("an answer without flags has an excused bucket")
	}
	if excused := chart.Excused.getAll(); !slices.Equal(excused, []bool{false, false, false}) {
		t.Errorf("the buckets' flags are %v", excused)
	}
	if points := reliabilityChartPoints(window, chart); len(points) != 9 {
		t.Errorf("%d points, not every bucket of the 3 series", len(points))
	}
}

// A flag the answer does not carry is false.
func TestReliabilityChartMissingFlagsAreFalse(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0.9, 0.9, 0.9],
		"client_counts": [3, 3, 3],
		"total_client_counts": [4, 4, 4],
		"excused": [true]
	}}`)
	chart := ReliabilityChartOf(window)
	if excused := chart.Excused.getAll(); !slices.Equal(excused, []bool{true, false, false}) {
		t.Errorf("the buckets' flags are %v", excused)
	}
	if texts := reliabilityChartRunsText(chart.DrawRuns); !slices.Equal(texts, []string{"1-3"}) {
		t.Errorf("the lines run %v, not 1-3", texts)
	}
}

// The draw runs and the excused runs cover each bucket once, in order, an
// excused stretch at either end included.
func TestReliabilityChartRunsCoverEachBucketOnce(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0.5, 0.5, 0.9, 0.8, 0.8, 0.8, 0.7, 0.7],
		"client_counts": [1, 1, 3, 2, 2, 2, 2, 2],
		"total_client_counts": [1, 1, 4, 3, 3, 3, 3, 3],
		"excused": [true, true, false, false, true, true, false, true]
	}}`)
	chart := ReliabilityChartOf(window)
	if texts := reliabilityChartRunsText(chart.DrawRuns); !slices.Equal(texts, []string{"2-4", "6-7"}) {
		t.Errorf("the lines run %v, not 2-4 and 6-7", texts)
	}
	if texts := reliabilityChartRunsText(chart.ExcusedRuns); !slices.Equal(texts, []string{"0-2", "4-6", "7-8"}) {
		t.Errorf("the bands cover %v, not 0-2, 4-6 and 7-8", texts)
	}
	covered := make([]int, chart.BucketCount)
	for _, runs := range []*ReliabilityChartRunList{chart.DrawRuns, chart.ExcusedRuns} {
		for _, run := range runs.values {
			for i := run.StartIndex; i < run.EndIndex; i += 1 {
				covered[i] += 1
			}
		}
	}
	for i, count := range covered {
		if count != 1 {
			t.Errorf("bucket %d is in %d runs", i, count)
		}
	}
}

// Every bucket excused: no line, one band.
func TestReliabilityChartAllExcusedDrawsOnlyTheBand(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0, 0],
		"client_counts": [0, 0],
		"total_client_counts": [0, 0],
		"excused": [true, true]
	}}`)
	chart := ReliabilityChartOf(window)
	if points := reliabilityChartPoints(window, chart); len(points) != 0 {
		t.Errorf("the chart draws %v", points)
	}
	if texts := reliabilityChartRunsText(chart.ExcusedRuns); !slices.Equal(texts, []string{"0-2"}) {
		t.Errorf("the band covers %v, not 0-2", texts)
	}
}

// A chart of the newest buckets starts at them, its runs and flags its own;
// a bucket excused before them is not in it and needs no legend.
func TestReliabilityChartOfLastStartsAtTheNewestBuckets(t *testing.T) {
	window := reliabilityWindowOfAnswer(t, `{"reliability_window":{
		"reliability_weights": [0.9, 0.9, 0.9, 0.8, 0.8, 0.7],
		"client_counts": [3, 3, 3, 2, 2, 2],
		"total_client_counts": [4, 4, 4, 3, 3, 3],
		"excused": [false, true, false, false, true, false]
	}}`)

	chart := ReliabilityChartOfLast(window, 3)
	if chart.StartIndex != 3 || chart.BucketCount != 3 {
		t.Fatalf("the chart starts at %d with %d buckets, not at 3 with 3", chart.StartIndex, chart.BucketCount)
	}
	if excused := chart.Excused.getAll(); !slices.Equal(excused, []bool{false, true, false}) {
		t.Errorf("the buckets' flags are %v", excused)
	}
	if texts := reliabilityChartRunsText(chart.DrawRuns); !slices.Equal(texts, []string{"0-1", "2-3"}) {
		t.Errorf("the lines run %v, not 0-1 and 2-3", texts)
	}
	for _, point := range reliabilityChartPoints(window, chart) {
		if point.windowIndex == 4 {
			t.Errorf("%s draws a point at excused bucket 4", point.series)
		}
	}

	newest := ReliabilityChartOfLast(window, 1)
	if newest.ShowExcusedLegend || newest.ExcusedRuns.Len() != 0 {
		t.Error("the newest bucket has the band of an excused bucket before it")
	}

	for _, bucketCount := range []int{0, -1, 6, 7} {
		whole := ReliabilityChartOfLast(window, bucketCount)
		if whole.StartIndex != 0 || whole.BucketCount != 6 {
			t.Errorf("the newest %d buckets start at %d with %d buckets, not the whole window", bucketCount, whole.StartIndex, whole.BucketCount)
		}
	}
}

// No window draws nothing, and the chart's lists are empty, never null, for
// the bindings that read it as json (the c++ wrapper, the web).
func TestReliabilityChartOfNothing(t *testing.T) {
	chart := ReliabilityChartOf(nil)
	if chart.BucketCount != 0 || chart.DrawRuns.Len() != 0 || chart.ExcusedRuns.Len() != 0 || chart.Excused.Len() != 0 || chart.ShowExcusedLegend {
		t.Fatalf("no window draws %+v", chart)
	}
	content, err := json.Marshal(chart)
	if err != nil {
		t.Fatal(err)
	}
	expected := `{"start_index":0,"bucket_count":0,"draw_runs":[],"excused_runs":[],"excused":[],"show_excused_legend":false}`
	if string(content) != expected {
		t.Errorf("the chart reads %s, not %s", content, expected)
	}
}
