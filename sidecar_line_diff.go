//go:build !ios_extension

package sdk

// sidecar_line_diff.go -- what changed between two texts, line by line, for a
// review that shows a change before it is agreed to (DESIGN-UI T15, T51).

import (
	"slices"
	"strings"
)

// What a line of a change is (SidecarDiffLine.Kind). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarDiffSame    = "same"
	SidecarDiffAdded   = "added"
	SidecarDiffRemoved = "removed"
	// so many lines that are the same, not shown
	SidecarDiffFold = "fold"
)

const (
	// how many lines that did not change are shown on each side of one that did
	sidecarDiffContextCount = 3
	// the most pairs of lines compared, about a tenth of a second on a phone. A
	// change larger than that is shown as the text before, then the text after
	sidecarDiffCellCount = 4_000_000
)

// Immutable.
type SidecarDiffLine struct {
	Kind string `json:"kind"`
	// untrusted, without its line end; "" for a fold
	Text string `json:"text"`
	// of a fold
	Count int `json:"count"`
}

type SidecarDiffLineList struct {
	exportedList[*SidecarDiffLine]
}

func NewSidecarDiffLineList() *SidecarDiffLineList {
	return &SidecarDiffLineList{
		exportedList: *newExportedList[*SidecarDiffLine](),
	}
}

func sidecarLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// The lines from before to after, in order, with the runs that are the same in
// both folded away from what changed. None when they are the same.
func newSidecarLineDiff(before string, after string) *SidecarDiffLineList {
	list := NewSidecarDiffLineList()
	if before == after {
		return list
	}
	a, b := sidecarLines(before), sidecarLines(after)
	head := 0
	for head < min(len(a), len(b)) && a[head] == b[head] {
		head += 1
	}
	endsApart := slices.Equal(a, b)
	if endsApart {
		// they differ in the last line end alone
		head -= 1
	}
	tail := 0
	for !endsApart && tail < min(len(a), len(b))-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail += 1
	}
	lines := []*SidecarDiffLine{}
	add := func(kind string, texts []string) {
		for _, text := range texts {
			lines = append(lines, &SidecarDiffLine{Kind: kind, Text: text})
		}
	}
	add(SidecarDiffSame, a[:head])
	middleA, middleB := a[head:len(a)-tail], b[head:len(b)-tail]
	if endsApart || len(middleA) == 0 || len(middleB) == 0 || sidecarDiffCellCount/len(middleB) < len(middleA) {
		add(SidecarDiffRemoved, middleA)
		add(SidecarDiffAdded, middleB)
	} else {
		// the longest run of lines in both, from the end
		width := len(middleB) + 1
		counts := make([]int32, (len(middleA)+1)*width)
		for i := len(middleA) - 1; 0 <= i; i -= 1 {
			for j := len(middleB) - 1; 0 <= j; j -= 1 {
				if middleA[i] == middleB[j] {
					counts[i*width+j] = counts[(i+1)*width+j+1] + 1
				} else {
					counts[i*width+j] = max(counts[(i+1)*width+j], counts[i*width+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(middleA) && j < len(middleB) {
			switch {
			case middleA[i] == middleB[j]:
				add(SidecarDiffSame, middleA[i:i+1])
				i += 1
				j += 1
			case counts[i*width+j+1] <= counts[(i+1)*width+j]:
				add(SidecarDiffRemoved, middleA[i:i+1])
				i += 1
			default:
				add(SidecarDiffAdded, middleB[j:j+1])
				j += 1
			}
		}
		add(SidecarDiffRemoved, middleA[i:])
		add(SidecarDiffAdded, middleB[j:])
	}
	add(SidecarDiffSame, a[len(a)-tail:])

	for start := 0; start < len(lines); {
		if lines[start].Kind != SidecarDiffSame {
			list.Add(lines[start])
			start += 1
			continue
		}
		end := start
		for end < len(lines) && lines[end].Kind == SidecarDiffSame {
			end += 1
		}
		first, last := start+sidecarDiffContextCount, end-sidecarDiffContextCount
		if start == 0 {
			first = 0
		}
		if end == len(lines) {
			last = end
		}
		// a fold of one line takes the line's own place
		if last-first < 2 {
			first, last = end, end
		}
		list.addAll(lines[start:first]...)
		if first < last {
			list.Add(&SidecarDiffLine{Kind: SidecarDiffFold, Count: last - first})
		}
		list.addAll(lines[last:end]...)
		start = end
	}
	return list
}
