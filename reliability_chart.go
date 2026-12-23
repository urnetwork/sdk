//go:build !sidecar_page

package sdk

// reliability_chart.go -- how a reliability window (GET /network/reliability,
// ReliabilityWindow) draws, decided here once for every app.
//
// When the whole network's provider count falls fast, the scorer sets those
// minutes aside for everyone, so they count against no one. A bucket in which
// no network had data is excused (ReliabilityWindow.Excused). It is not this
// network's outage, so no series draws a point in it: every series breaks
// there, a subtle band fills the gap, and the legend explains the band
// ("Network-wide event, not counted"). Before the flag, such a bucket came
// back as zero and every provider's chart dipped at the same moments, which
// read as outages.
//
// The server fills an excused bucket's values from a neighbouring bucket, so
// an app that predates the flag draws a flat line through it. An older server
// sends no flags and its set-aside buckets as zeros; with no flags nothing is
// excused and the chart draws as it always did. The average is the server's
// (MeanReliabilityWeight, which leaves excused buckets out), never one the
// chart computes.

// A stretch of consecutive buckets of a chart, by the chart's bucket index.
type ReliabilityChartRun struct {
	// the first bucket of the stretch
	StartIndex int `json:"start_index"`
	// the bucket after the last
	EndIndex int `json:"end_index"`
}

type ReliabilityChartRunList struct {
	exportedList[*ReliabilityChartRun]
}

func NewReliabilityChartRunList() *ReliabilityChartRunList {
	return &ReliabilityChartRunList{
		exportedList: *newExportedList[*ReliabilityChartRun](),
	}
}

// How the buckets of a reliability window draw. The chart's bucket i is the
// window's bucket StartIndex + i in each of the window's lists: reliability
// weights, client counts and total client counts.
//
// The draw runs and the excused runs together cover each bucket of the chart
// once, in order. Each draw run is one line in every series, and a run of one
// bucket is a dot. Each excused run is a gap in every series, under a band in
// the hairline colour that spans the gap: from the last drawn bucket before
// the run to the first drawn bucket after it, within the chart. A bar chart
// draws the band in the excused bars' place. The average line does not break.
type ReliabilityChart struct {
	// the window's bucket the chart starts at
	StartIndex int `json:"start_index"`
	// the buckets on the x axis, excused ones included
	BucketCount int `json:"bucket_count"`
	// the stretches every series draws
	DrawRuns *ReliabilityChartRunList `json:"draw_runs"`
	// the stretches of excused buckets
	ExcusedRuns *ReliabilityChartRunList `json:"excused_runs"`
	// per bucket of the chart, true when excused. A hover or tap on an excused
	// bucket shows the band's explanation instead of values
	Excused *BoolList `json:"excused"`
	// whether the legend explains the band: only when a bucket is excused
	ShowExcusedLegend bool `json:"show_excused_legend"`
}

// ReliabilityChartOf is how all of `window` draws. None (nil) draws nothing.
func ReliabilityChartOf(window *ReliabilityWindow) *ReliabilityChart {
	return ReliabilityChartOfLast(window, 0)
}

// ReliabilityChartOfLast is how the newest `bucketCount` buckets of `window`
// draw, for a chart that shows only the latest stretch. A count that is not
// positive, or not less than the window's, draws the whole window.
//
// The window's lists come from the server with one length. When they do not,
// the chart has the longest one's buckets, and a series draws only the buckets
// its list has.
func ReliabilityChartOfLast(window *ReliabilityWindow, bucketCount int) *ReliabilityChart {
	chart := &ReliabilityChart{
		DrawRuns:    NewReliabilityChartRunList(),
		ExcusedRuns: NewReliabilityChartRunList(),
		Excused:     NewBoolList(),
	}
	if window == nil {
		return chart
	}

	windowBucketCount := 0
	if window.ReliabilityWeights != nil {
		windowBucketCount = max(windowBucketCount, len(window.ReliabilityWeights.values))
	}
	if window.ClientCounts != nil {
		windowBucketCount = max(windowBucketCount, len(window.ClientCounts.values))
	}
	if window.TotalClientCounts != nil {
		windowBucketCount = max(windowBucketCount, len(window.TotalClientCounts.values))
	}
	var windowExcused []bool
	if window.Excused != nil {
		windowExcused = window.Excused.values
	}

	if 0 < bucketCount && bucketCount < windowBucketCount {
		chart.StartIndex = windowBucketCount - bucketCount
	}
	chart.BucketCount = windowBucketCount - chart.StartIndex

	for i := range chart.BucketCount {
		windowIndex := chart.StartIndex + i
		// a flag the window does not carry, all of them from an older server,
		// is false
		excused := windowIndex < len(windowExcused) && windowExcused[windowIndex]
		chart.Excused.Add(excused)

		runs := chart.DrawRuns
		if excused {
			runs = chart.ExcusedRuns
		}
		if 0 < i && chart.Excused.values[i-1] == excused {
			runs.values[len(runs.values)-1].EndIndex = i + 1
		} else {
			runs.Add(&ReliabilityChartRun{
				StartIndex: i,
				EndIndex:   i + 1,
			})
		}
	}
	chart.ShowExcusedLegend = 0 < len(chart.ExcusedRuns.values)
	return chart
}
