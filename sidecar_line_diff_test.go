//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

func testDiff(before string, after string) string {
	lines := []string{}
	for _, line := range newSidecarLineDiff(before, after).getAll() {
		switch line.Kind {
		case SidecarDiffFold:
			lines = append(lines, fmt.Sprintf("@%d", line.Count))
		case SidecarDiffAdded:
			lines = append(lines, "+"+line.Text)
		case SidecarDiffRemoved:
			lines = append(lines, "-"+line.Text)
		default:
			lines = append(lines, "="+line.Text)
		}
	}
	return strings.Join(lines, " ")
}

func TestDiffShowsWhatChangedAndFoldsTheRest(t *testing.T) {
	for _, one := range []struct {
		before string
		after  string
		shown  string
	}{
		{"a\nb\n", "a\nb\n", ""},
		{"", "a\nb\n", "+a +b"},
		{"a\nb\n", "", "-a -b"},
		{"a\nb\nc\n", "a\nx\nc\n", "=a -b +x =c"},
		{"a\nb\nc\nd", "b\nc\ne\nd", "-a =b =c +e =d"},
		{"1\n2\n3\n4\n5\nx\n6\n7\n8\n9\n10", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10", "@2 =3 =4 =5 -x =6 =7 =8 @2"},
		// one line is not worth folding
		{"1\n2\n3\n4\nx", "1\n2\n3\n4\ny", "=1 =2 =3 =4 -x +y"},
		// a change of the last line end alone is still a change
		{"a", "a\n", "-a +a"},
	} {
		connect.AssertEqual(t, one.shown, testDiff(one.before, one.after))
	}
}

// Taking the added lines away gives the text before, and the removed ones the
// text after, for any two texts; a pair too large to compare is told whole.
func TestDiffKeepsEveryLineOfBothTexts(t *testing.T) {
	text := func(factor int, count int) string {
		lines := []string{}
		seed := 1
		for range count {
			seed = (seed*factor + 3) % 1009
			lines = append(lines, fmt.Sprint(seed%11))
		}
		return strings.Join(lines, "\n") + "\n"
	}
	for _, count := range []int{1, 20, 200, 3000} {
		before, after := text(7, count), text(11, count+count/3)
		kept := map[string][]string{}
		for _, line := range newSidecarLineDiff(before, after).getAll() {
			if line.Kind == SidecarDiffFold {
				t.Fatalf("%d lines: a fold in lines that all differ in place", count)
			}
			if line.Kind != SidecarDiffAdded {
				kept["before"] = append(kept["before"], line.Text)
			}
			if line.Kind != SidecarDiffRemoved {
				kept["after"] = append(kept["after"], line.Text)
			}
		}
		if strings.Join(kept["before"], "\n")+"\n" != before || strings.Join(kept["after"], "\n")+"\n" != after {
			t.Fatalf("%d lines: a line was lost", count)
		}
	}
}
