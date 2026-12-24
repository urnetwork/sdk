//go:build !ios_extension

package sdk

// One close-to-line rule and one Earnings tile for every app (owner,
// 2026-12-08: "Fix now, through the SDK"; apple LEADERTOP.md §12, server
// LEADERTOP.md Q13, Q16, Q17). Before, Linux showed the claim prompt's "close
// to the line" warning only for the borderline label, so never while every row
// read "estimate"; Android warned on a claimed tile only for that label and
// Apple never; and Apple put a row with both the claim prompt and fleets on the
// claim flow where the others showed its fleets.

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestSnTopCloseToLine(t *testing.T) {
	cases := []struct {
		label  string
		margin float64
		want   bool
	}{
		{label: SnTopLabelBorderline, margin: 0.05, want: true},
		// inside by M but not measurable often enough: the server says
		// borderline, and so is it
		{label: SnTopLabelBorderline, margin: 0.4, want: true},
		// while labels read "estimate", within M either way
		{label: SnTopLabelEstimate, margin: 0.19, want: true},
		{label: SnTopLabelEstimate, margin: -0.19, want: true},
		{label: SnTopLabelEstimate, margin: 0.2, want: false},
		{label: SnTopLabelEstimate, margin: -0.2, want: false},
		{label: SnTopLabelEstimate, margin: -0.6, want: false},
		{label: SnTopLabelEstimate, margin: math.NaN(), want: false},
		// a label this sdk does not know reads as an estimate
		{label: "", margin: 0.1, want: true},
		{label: "a label a newer server adds", margin: -0.1, want: true},
		{label: SnTopLabelLikely, margin: 0.1, want: false},
		{label: SnTopLabelUnlikely, margin: -0.1, want: false},
		{label: SnTopLabelNotMeasurable, margin: 0, want: false},
	}
	for _, c := range cases {
		if got := SnTopCloseToLine(c.label, c.margin); got != c.want {
			t.Errorf("SnTopCloseToLine(%q, %v) = %v, want %v", c.label, c.margin, got, c.want)
		}
	}
}

// A row decodes with the rule's answer, so every app reads one field: an
// estimate row close to the line, the board's state until fleets bind, says so.
func TestSnTopRowDecodesCloseToLine(t *testing.T) {
	var close SnTopRow
	if err := json.Unmarshal([]byte(`{"position": 190, "label": "estimate", "margin": -0.05, "claim_prompt": true}`), &close); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, close.CloseToLine, true)
	var far SnTopRow
	if err := json.Unmarshal([]byte(`{"position": 10, "label": "estimate", "margin": 0.6, "claim_prompt": true}`), &far); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, far.CloseToLine, false)
}

func testingSnTopMe(position int, claimPrompt bool, fleets int, label string, margin float64) *SnTopMe {
	row := &SnTopRow{
		Position:    position,
		Label:       label,
		Margin:      margin,
		ClaimPrompt: claimPrompt,
		CloseToLine: SnTopCloseToLine(label, margin),
		Fleets:      NewSnTopFleetList(),
	}
	for i := 0; i < fleets; i++ {
		row.Fleets.Add(&SnTopFleet{Uid: int64(81 + i)})
	}
	return &SnTopMe{Row: row}
}

func TestSnTopTile(t *testing.T) {
	open := &SnTopSnapshot{Id: "snapshot-7", BindingOpen: true}
	closed := &SnTopSnapshot{Id: "snapshot-7", BindingOpen: false}
	cases := []struct {
		name     string
		me       *SnTopMe
		snapshot *SnTopSnapshot
		want     SnTopTile
	}{
		{name: "prompted, binding open: the claim flow", me: testingSnTopMe(150, true, 0, SnTopLabelEstimate, 0.5), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindClaim, Action: SnTopTileActionClaim}},
		{name: "prompted, binding closed: claiming opens soon", me: testingSnTopMe(150, true, 0, SnTopLabelEstimate, 0.5), snapshot: closed,
			want: SnTopTile{Kind: SnTopTileKindClaim, Action: SnTopTileActionClaimingSoon}},
		// the server's flag decides: fleets listed beside the prompt are not active any more
		{name: "prompted with fleets: the claim flow", me: testingSnTopMe(150, true, 1, SnTopLabelEstimate, 0.5), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindClaim, Action: SnTopTileActionClaim}},
		{name: "claimed, binding open: sign", me: testingSnTopMe(120, false, 2, SnTopLabelEstimate, 0.6), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindClaimed, Action: SnTopTileActionSign}},
		{name: "claimed, binding closed: nothing to do", me: testingSnTopMe(120, false, 1, SnTopLabelEstimate, 0.6), snapshot: closed,
			want: SnTopTile{Kind: SnTopTileKindClaimed, Action: SnTopTileActionNone}},
		{name: "neither prompted nor claimed: no tile", me: testingSnTopMe(150, false, 0, SnTopLabelEstimate, 0.5), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone}},
		{name: "not ranked: no tile, claimed or not", me: testingSnTopMe(0, false, 1, SnTopLabelNotMeasurable, 0), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone}},
		{name: "a board with no snapshot yet: no tile", me: testingSnTopMe(150, true, 0, SnTopLabelEstimate, 0.5), snapshot: &SnTopSnapshot{BindingOpen: true},
			want: SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone}},
		{name: "no snapshot: no tile", me: testingSnTopMe(150, true, 0, SnTopLabelEstimate, 0.5), snapshot: nil,
			want: SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone}},
		{name: "no standing: no tile", me: nil, snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone}},
		// close to the line, by the one rule, on either kind
		{name: "prompted, close to the line", me: testingSnTopMe(190, true, 0, SnTopLabelEstimate, 0.04), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindClaim, Action: SnTopTileActionClaim, CloseToLine: true}},
		{name: "claimed, close to the line", me: testingSnTopMe(205, false, 1, SnTopLabelBorderline, -0.04), snapshot: closed,
			want: SnTopTile{Kind: SnTopTileKindClaimed, Action: SnTopTileActionNone, CloseToLine: true, DemotionWarning: true}},
		{name: "claimed, far below the line", me: testingSnTopMe(320, false, 2, SnTopLabelEstimate, -0.6), snapshot: open,
			want: SnTopTile{Kind: SnTopTileKindClaimed, Action: SnTopTileActionSign, DemotionWarning: true}},
	}
	for _, c := range cases {
		if got := snTopTileFor(c.me, c.snapshot); *got != c.want {
			t.Errorf("%s: tile = %+v, want %+v", c.name, *got, c.want)
		}
	}
}

// A claimed tile warns that its spot is at risk close to the line, by the one
// rule, and M or more below it, whatever the label (owner, 2026-12-08: "Show
// the warning"); a claim tile never does, wherever it stands.
func TestSnTopTileDemotionWarning(t *testing.T) {
	open := &SnTopSnapshot{Id: "snapshot-7", BindingOpen: true}
	cases := []struct {
		name string
		me   *SnTopMe
		want bool
	}{
		{name: "claimed, an estimate inside M of the line", me: testingSnTopMe(190, false, 1, SnTopLabelEstimate, 0.19), want: true},
		{name: "claimed, an estimate M above the line", me: testingSnTopMe(150, false, 1, SnTopLabelEstimate, 0.2), want: false},
		{name: "claimed, likely", me: testingSnTopMe(40, false, 1, SnTopLabelLikely, 0.6), want: false},
		{name: "claimed, borderline", me: testingSnTopMe(198, false, 1, SnTopLabelBorderline, 0.1), want: true},
		{name: "claimed, M below the line", me: testingSnTopMe(260, false, 1, SnTopLabelUnlikely, -0.2), want: true},
		{name: "claimed, unlikely, far below", me: testingSnTopMe(900, false, 1, SnTopLabelUnlikely, -0.7), want: true},
		{name: "claimed, not measurable, far below", me: testingSnTopMe(900, false, 1, SnTopLabelNotMeasurable, -0.5), want: true},
		{name: "claimed, not measurable, near the line", me: testingSnTopMe(210, false, 1, SnTopLabelNotMeasurable, -0.05), want: false},
		{name: "prompted, close to the line", me: testingSnTopMe(195, true, 0, SnTopLabelBorderline, 0.05), want: false},
		{name: "prompted with fleets, far below", me: testingSnTopMe(300, true, 1, SnTopLabelEstimate, -0.5), want: false},
		{name: "neither prompted nor claimed, far below", me: testingSnTopMe(300, false, 0, SnTopLabelEstimate, -0.5), want: false},
	}
	for _, c := range cases {
		if got := snTopTileFor(c.me, open).DemotionWarning; got != c.want {
			t.Errorf("%s: demotion warning = %v, want %v", c.name, got, c.want)
		}
	}
}

// The caller's detail decodes with its tile, from the row as decoded.
func TestSnTopMeResultDecodesItsTile(t *testing.T) {
	var result SnTopMeResult
	if err := json.Unmarshal([]byte(`{
		"snapshot": {"id": "snapshot-7", "binding_open": true},
		"me": {"row": {"position": 180, "label": "estimate", "margin": 0.1, "claim_prompt": true}}
	}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Tile == nil {
		t.Fatal("tile = nil")
	}
	connect.AssertEqual(t, *result.Tile, SnTopTile{Kind: SnTopTileKindClaim, Action: SnTopTileActionClaim, CloseToLine: true})

	var claimed SnTopMeResult
	if err := json.Unmarshal([]byte(`{
		"snapshot": {"id": "snapshot-7", "binding_open": false},
		"me": {"row": {"position": 240, "label": "unlikely", "margin": -0.3, "fleets": [{"uid": 81}]}}
	}`), &claimed); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, *claimed.Tile, SnTopTile{Kind: SnTopTileKindClaimed, Action: SnTopTileActionNone, DemotionWarning: true})

	var failed SnTopMeResult
	if err := json.Unmarshal([]byte(`{"error": {"message": "unavailable"}}`), &failed); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, *failed.Tile, SnTopTile{Kind: SnTopTileKindNone, Action: SnTopTileActionNone})
}
