//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_compute_spend_source.go -- the core's answer of what was spent
// (sidecar_compute_spend.go), for the balance's page of an app and for ur.io's.

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
)

func sidecarComputeMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// The service a charge kind counts to.
func sidecarComputeServiceOf(service string, kind sidecar.ComputeChargeKind) string {
	switch service {
	case SidecarComputeServiceInference, SidecarComputeServiceEnclaves, SidecarComputeServiceSearch, SidecarComputeServiceAdjustments:
		return service
	}
	return sidecarComputeKindService(int(kind))
}

func sidecarComputeFiguresOf(figures *sidecar.ComputeSpendFigures) sidecarComputeFigures {
	if figures == nil {
		return sidecarComputeFigures{}
	}
	return sidecarComputeFigures{
		amountNanoUsd: figures.AmountNanoUsd, refundedNanoUsd: figures.RefundedNanoUsd, count: figures.Count, searches: figures.Units.Searches,
		inputTokens: figures.Units.InputTokens, cachedTokens: figures.Units.CachedTokens, cacheWriteTokens: figures.Units.CacheWriteTokens,
	}
}

// The name as this device shows it, "" for one it does not know.
func sidecarComputeNameOf(name *sidecar.ComputeDisplayName) string {
	if name == nil || name.Trust == sidecar.ComputeNameUnknown {
		return ""
	}
	return sidecarShownText(name.Text)
}

func sidecarComputeSpendOf(word string, err error) (*sidecarComputeSpend, error) {
	reply := &struct {
		sidecar.ComputeSpendView
		SavedByWaitingNanoUsd json.RawMessage `json:"saved_by_waiting_nano_usd"`
	}{}
	if err := sidecarComputeReadJson(word, err, reply); err != nil {
		return nil, err
	}
	spend := &sidecarComputeSpend{
		days: reply.Days, windowStartMillis: sidecarComputeMillis(reply.WindowStart), windowEndMillis: sidecarComputeMillis(reply.WindowEnd),
		firstChargeDay: reply.FirstChargeDay, savedNanoUsd: sidecarComputeSavedOf(&reply.ComputeSpendView, string(reply.SavedByWaitingNanoUsd)),
	}
	// one figure for each day, whatever the answer left out
	daysOf := func(figures []*sidecar.ComputeSpendFigures) []sidecarComputeFigures {
		days := make([]sidecarComputeFigures, len(spend.days))
		for i := range min(len(days), len(figures)) {
			days[i] = sidecarComputeFiguresOf(figures[i])
		}
		return days
	}
	for _, line := range reply.Lines {
		if line == nil {
			continue
		}
		read := sidecarComputeSpendLine{
			service: sidecarComputeServiceOf(string(line.Service), line.Kind), total: sidecarComputeFiguresOf(line.Total), days: daysOf(line.Days),
		}
		for _, row := range line.Rows {
			if row == nil || row.Row == nil {
				continue
			}
			next := sidecarComputeSpendRow{name: sidecarComputeNameOf(row.Name), days: daysOf(row.Row.Days)}
			switch {
			case row.Row.CatalogId != nil:
				next.key = *row.Row.CatalogId
			case row.Row.AgentId != nil:
				next.key = row.Row.AgentId.String()
			case row.Row.MemberId != nil:
				next.key = row.Row.MemberId.String()
			case row.Row.EnclaveId != nil:
				next.key = row.Row.EnclaveId.String()
			}
			if row.Row.Total != nil {
				total := sidecarComputeFiguresOf(row.Row.Total)
				next.total = &total
			}
			read.rows = append(read.rows, next)
		}
		spend.lines = append(spend.lines, read)
	}
	return spend, nil
}

// What waiting saved, as this device computed it after settlement. A view that
// is not whole, or in which something was refunded, says nothing.
func sidecarComputeSavedOf(view *sidecar.ComputeSpendView, word string) int64 {
	saved, err := strconv.ParseInt(word, 10, 64)
	if err != nil || saved <= 0 || len(view.Days) == 0 {
		return 0
	}
	var charged *sidecar.ComputeSpendViewLine
	for _, line := range view.Lines {
		if line != nil && line.Kind == 1 {
			if charged != nil {
				return 0
			}
			charged = line
		}
	}
	if charged == nil || len(charged.Days) != len(view.Days) || charged.Total == nil || charged.Total.RefundedNanoUsd != 0 {
		return 0
	}
	charges := false
	for _, day := range charged.Days {
		if day == nil || day.RefundedNanoUsd != 0 {
			return 0
		}
		charges = charges || 0 < day.Count && 0 < day.AmountNanoUsd
	}
	if !charges {
		return 0
	}
	return saved
}
