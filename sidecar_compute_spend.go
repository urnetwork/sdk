//go:build !ios_extension

package sdk

// sidecar_compute_spend.go -- where the network's credits went (DESIGN-UI T7,
// DESIGN-COMPUTE §9.13): the totals by service, model and agent over the recent
// UTC days or since the first charge. Amounts are net of refunds.

import (
	"cmp"
	"math/bits"
	"slices"
)

// The services of the spend view (SidecarComputeServiceRow.Service). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarComputeServiceInference   = "inference"
	SidecarComputeServiceEnclaves    = "enclaves"
	SidecarComputeServiceSearch      = "web_search"
	SidecarComputeServiceAdjustments = "adjustments"
	SidecarComputeServiceOther       = "other"
)

// Which spend is shown (SetWindow).
const (
	// the days the answer holds
	SidecarComputeWindowRecent = "recent"
	// since the network's first charge
	SidecarComputeWindowAll = "all"
)

// One figure: settled charges less refunds, how many there were, and their
// units.
type sidecarComputeFigures struct {
	amountNanoUsd   int64
	refundedNanoUsd int64
	count           int64
	searches        int64
	inputTokens     int64
	cachedTokens    int64
	// tokens written to a cache, the longer kept ones among them
	cacheWriteTokens int64
}

func (self sidecarComputeFigures) plus(other sidecarComputeFigures) sidecarComputeFigures {
	return sidecarComputeFigures{
		amountNanoUsd:    self.amountNanoUsd + other.amountNanoUsd,
		refundedNanoUsd:  self.refundedNanoUsd + other.refundedNanoUsd,
		count:            self.count + other.count,
		searches:         self.searches + other.searches,
		inputTokens:      self.inputTokens + other.inputTokens,
		cachedTokens:     self.cachedTokens + other.cachedTokens,
		cacheWriteTokens: self.cacheWriteTokens + other.cacheWriteTokens,
	}
}

func sumSidecarComputeFigures(figures []sidecarComputeFigures) sidecarComputeFigures {
	sum := sidecarComputeFigures{}
	for _, figure := range figures {
		sum = sum.plus(figure)
	}
	return sum
}

// The share of the input that came from a cache, in basis points, rounded down
// so it never says more than was; -1 when it can't be said.
func (self sidecarComputeFigures) cachedBasisPoints() int64 {
	if self.inputTokens <= 0 || self.cachedTokens < 0 || self.inputTokens < self.cachedTokens || self.cacheWriteTokens < 0 {
		return -1
	}
	high, low := bits.Mul64(uint64(self.cachedTokens), 10_000)
	points, _ := bits.Div64(high, low, uint64(self.inputTokens))
	return int64(points)
}

// One kind of charge, with its rows by the dimension that was read.
type sidecarComputeSpendLine struct {
	service string
	total   sidecarComputeFigures
	// one for each day of the answer
	days []sidecarComputeFigures
	rows []sidecarComputeSpendRow
}

type sidecarComputeSpendRow struct {
	// the id the row is of, "" for charges that name none
	key string
	// as this device names it, "" when it can't
	name string
	// nil for a row that has only its recent days, as an agent's
	total *sidecarComputeFigures
	days  []sidecarComputeFigures
}

type sidecarComputeSpend struct {
	// UTC days, YYYY-MM-DD, the oldest first, the last today so far
	days              []string
	windowStartMillis int64
	windowEndMillis   int64
	// "" before any charge
	firstChargeDay string
	// what waiting for a cheaper offer saved in the days, 0 for nothing to say
	savedNanoUsd int64
	lines        []sidecarComputeSpendLine
}

func (self *sidecarComputeSpendLine) figures(window string) sidecarComputeFigures {
	if window == SidecarComputeWindowAll {
		return self.total
	}
	return sumSidecarComputeFigures(self.days)
}

// Every service together.
func (self *sidecarComputeSpend) figures(window string) sidecarComputeFigures {
	sum := sidecarComputeFigures{}
	for i := range self.lines {
		sum = sum.plus(self.lines[i].figures(window))
	}
	return sum
}

// What each day cost, every service together.
func (self *sidecarComputeSpend) dayAmounts() []int64 {
	amounts := make([]int64, len(self.days))
	for _, line := range self.lines {
		for i := range min(len(amounts), len(line.days)) {
			amounts[i] += line.days[i].amountNanoUsd
		}
	}
	return amounts
}

func (self *sidecarComputeSpend) linesOf(service string) []sidecarComputeSpendLine {
	lines := []sidecarComputeSpendLine{}
	for _, line := range self.lines {
		if line.service == service {
			lines = append(lines, line)
		}
	}
	return lines
}

type sidecarComputeServiceSum struct {
	service string
	figures sidecarComputeFigures
	// the models that cost something, for inference
	modelCount int
}

// Enclaves, inference and web search always, in this order, and the others where
// something was charged or refunded.
func (self *sidecarComputeSpend) services(window string) []sidecarComputeServiceSum {
	always := []string{SidecarComputeServiceEnclaves, SidecarComputeServiceInference, SidecarComputeServiceSearch}
	sums := []sidecarComputeServiceSum{}
	for i, service := range append(always, SidecarComputeServiceAdjustments, SidecarComputeServiceOther) {
		sum := sidecarComputeServiceSum{service: service}
		lines := self.linesOf(service)
		for i := range lines {
			sum.figures = sum.figures.plus(lines[i].figures(window))
		}
		if len(always) <= i && sum.figures.amountNanoUsd == 0 && sum.figures.refundedNanoUsd == 0 {
			continue
		}
		if service == SidecarComputeServiceInference {
			for _, row := range sidecarComputeBreakdown(lines, window) {
				if row.figures.amountNanoUsd != 0 {
					sum.modelCount += 1
				}
			}
		}
		sums = append(sums, sum)
	}
	return sums
}

type sidecarComputeBreakdownRow struct {
	key     string
	name    string
	figures sidecarComputeFigures
}

// The rows by id, added up over the lines, the dearest first. A row that names
// no id counts in the totals only. One with no total counts its recent days in
// either window.
func sidecarComputeBreakdown(lines []sidecarComputeSpendLine, window string) []sidecarComputeBreakdownRow {
	rows := []sidecarComputeBreakdownRow{}
	indexes := map[string]int{}
	for _, line := range lines {
		for _, row := range line.rows {
			if row.key == "" {
				continue
			}
			figures := sumSidecarComputeFigures(row.days)
			if window == SidecarComputeWindowAll && row.total != nil {
				figures = *row.total
			}
			index, held := indexes[row.key]
			if !held {
				index = len(rows)
				indexes[row.key] = index
				rows = append(rows, sidecarComputeBreakdownRow{key: row.key})
			}
			if rows[index].name == "" {
				rows[index].name = row.name
			}
			rows[index].figures = rows[index].figures.plus(figures)
		}
	}
	rows = slices.DeleteFunc(rows, func(row sidecarComputeBreakdownRow) bool {
		return row.figures.amountNanoUsd == 0 && row.figures.refundedNanoUsd == 0 && row.figures.count == 0
	})
	slices.SortStableFunc(rows, func(a sidecarComputeBreakdownRow, b sidecarComputeBreakdownRow) int {
		return cmp.Compare(b.figures.amountNanoUsd, a.figures.amountNanoUsd)
	})
	return rows
}

// Whether a row has only its recent days, so that "since the first charge" says
// it of them alone.
func (self *sidecarComputeSpend) recentOnly() bool {
	return slices.ContainsFunc(self.lines, func(line sidecarComputeSpendLine) bool {
		return slices.ContainsFunc(line.rows, func(row sidecarComputeSpendRow) bool { return row.key != "" && row.total == nil })
	})
}

// The service a charge's kind counts to (§14.2).
func sidecarComputeKindService(kind int) string {
	switch kind {
	case 1:
		return SidecarComputeServiceInference
	case 2, 3, 4:
		return SidecarComputeServiceEnclaves
	case 5:
		return SidecarComputeServiceAdjustments
	case 6:
		return SidecarComputeServiceSearch
	}
	return SidecarComputeServiceOther
}

// -- as a page shows it

// A bar of the chart.
type SidecarComputeSpendDay struct {
	// UTC, YYYY-MM-DD
	Day           string `json:"day"`
	AmountNanoUsd int64  `json:"amount_nano_usd"`
}

type SidecarComputeSpendDayList struct {
	exportedList[*SidecarComputeSpendDay]
}

func NewSidecarComputeSpendDayList() *SidecarComputeSpendDayList {
	return &SidecarComputeSpendDayList{exportedList: *newExportedList[*SidecarComputeSpendDay]()}
}

type SidecarComputeServiceRow struct {
	// SidecarComputeService*
	Service         string `json:"service"`
	AmountNanoUsd   int64  `json:"amount_nano_usd"`
	RefundedNanoUsd int64  `json:"refunded_nano_usd"`
	ModelCount      int    `json:"model_count"`
	SearchCount     int64  `json:"search_count"`
}

type SidecarComputeServiceRowList struct {
	exportedList[*SidecarComputeServiceRow]
}

func NewSidecarComputeServiceRowList() *SidecarComputeServiceRowList {
	return &SidecarComputeServiceRowList{exportedList: *newExportedList[*SidecarComputeServiceRow]()}
}

// A model's or an agent's spend.
type SidecarComputeSpendRow struct {
	Key string `json:"key"`
	// As this device names it, "" when it can't.
	Name            string `json:"name"`
	AmountNanoUsd   int64  `json:"amount_nano_usd"`
	RefundedNanoUsd int64  `json:"refunded_nano_usd"`
	// The share of input from a cache in basis points, -1 for nothing to say,
	// and the tokens written to one.
	CachedBasisPoints int64 `json:"cached_basis_points"`
	CacheWriteTokens  int64 `json:"cache_write_tokens"`
}

type SidecarComputeSpendRowList struct {
	exportedList[*SidecarComputeSpendRow]
}

func NewSidecarComputeSpendRowList() *SidecarComputeSpendRowList {
	return &SidecarComputeSpendRowList{exportedList: *newExportedList[*SidecarComputeSpendRow]()}
}

// Adds the bars, the services and the models of a window to a page's lists.
func (self *sidecarComputeSpend) addTo(
	days *SidecarComputeSpendDayList,
	services *SidecarComputeServiceRowList,
	models *SidecarComputeSpendRowList,
	window string,
) {
	for i, amountNanoUsd := range self.dayAmounts() {
		days.Add(&SidecarComputeSpendDay{Day: self.days[i], AmountNanoUsd: amountNanoUsd})
	}
	for _, sum := range self.services(window) {
		services.Add(&SidecarComputeServiceRow{
			Service: sum.service, AmountNanoUsd: sum.figures.amountNanoUsd, RefundedNanoUsd: sum.figures.refundedNanoUsd,
			ModelCount: sum.modelCount, SearchCount: sum.figures.searches,
		})
	}
	models.addRows(self.linesOf(SidecarComputeServiceInference), window)
	models.nameModels()
}

// Names each model as every screen does. Two that would read the same, one
// model at two sellers, keep the catalog's names, which tell them apart.
func (self *SidecarComputeSpendRowList) nameModels() {
	rows := self.getAll()
	counts := map[string]int{}
	for _, row := range rows {
		counts[sidecarModelNameOf("", sidecarShownText(row.Name))] += 1
	}
	for _, row := range rows {
		if name := sidecarModelNameOf("", sidecarShownText(row.Name)); counts[name] == 1 {
			row.Name = name
		}
	}
}

func (self *SidecarComputeSpendRowList) addRows(lines []sidecarComputeSpendLine, window string) {
	for _, row := range sidecarComputeBreakdown(lines, window) {
		self.Add(&SidecarComputeSpendRow{
			Key: row.key, Name: row.name, AmountNanoUsd: row.figures.amountNanoUsd, RefundedNanoUsd: row.figures.refundedNanoUsd,
			CachedBasisPoints: row.figures.cachedBasisPoints(), CacheWriteTokens: row.figures.cacheWriteTokens,
		})
	}
}
