//go:build !ios_extension

package sdk

import (
	"fmt"
	"strings"
	"testing"
)

// A page's rows are the ones beside the row asked from, in both directions, also
// when that row has gone.
func TestSidecarPageAt(t *testing.T) {
	type row struct{ place int }
	places := []int{0, 10, 20, 30, 40}
	page := func(request sidecarPageRequest[row]) string {
		page := sidecarPageAt(len(places), &request, func(i int, from *row) int { return places[i] - from.place }, func(i int) *row { return &row{places[i]} })
		shown := []string{}
		for _, each := range page.rows {
			shown = append(shown, fmt.Sprint(each.place))
		}
		if page.totalCount != 5 {
			t.Fatalf("%d in all", page.totalCount)
		}
		return fmt.Sprintf("%s %t", strings.Join(shown, ","), page.more)
	}
	for i, each := range []struct {
		request sidecarPageRequest[row]
		want    string
	}{
		{sidecarPageRequest[row]{older: true, rowCount: 2}, "0,10 true"},
		{sidecarPageRequest[row]{older: false, rowCount: 2}, "30,40 true"},
		{sidecarPageRequest[row]{from: &row{10}, older: true, rowCount: 2}, "20,30 true"},
		{sidecarPageRequest[row]{from: &row{10}, older: true, inclusive: true, rowCount: 4}, "10,20,30,40 false"},
		{sidecarPageRequest[row]{from: &row{15}, older: true, rowCount: 9}, "20,30,40 false"},
		{sidecarPageRequest[row]{from: &row{30}, rowCount: 2}, "10,20 true"},
		{sidecarPageRequest[row]{from: &row{30}, inclusive: true, rowCount: 9}, "0,10,20,30 false"},
		{sidecarPageRequest[row]{from: &row{35}, inclusive: true, rowCount: 1}, "30 true"},
		{sidecarPageRequest[row]{from: &row{0}, rowCount: 3}, " false"},
	} {
		if got := page(each.request); got != each.want {
			t.Fatalf("%d is %s, want %s", i, got, each.want)
		}
	}
}
