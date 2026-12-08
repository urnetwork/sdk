//go:build !ios_extension && !js

package sdk

// The connection region picker's order. Each app sorted its rows itself:
// android by a plain compare, apple by its locale's compare, windows by a wide
// string compare, each with Other / Undisclosed first, and linux kept the
// sdk's code order with Other last (owner 2026-12-08: "Fix now, through the
// SDK"). The order is the sdk's now; the names stay the app's.

import (
	"testing"

	"github.com/urnetwork/connect"
)

func testingStringList(values ...string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

func testingStrings(list *StringList) []string {
	var values []string
	for i := 0; i < list.Len(); i += 1 {
		values = append(values, list.Get(i))
	}
	return values
}

// Other / Undisclosed comes first, then the regions by name in the app's
// language, collated for it: German sorts Ö with O, which a byte compare of
// the names gets wrong, and Swedish after Z, which a collation that ignores
// the language gets wrong.
func TestConnectionRegionOrderIsOtherThenByLocalizedName(t *testing.T) {
	codes := testingStringList("us", "se", "at", "de")
	german := testingStringList("Vereinigte Staaten", "Schweden", "Österreich", "Deutschland")
	connect.AssertEqual(t, testingStrings(ConnectionRegionOrder(codes, german, "de")),
		[]string{"", "de", "at", "se", "us"})
	swedish := testingStringList("USA", "Sverige", "Österrike", "Tyskland")
	connect.AssertEqual(t, testingStrings(ConnectionRegionOrder(codes, swedish, "sv")),
		[]string{"", "se", "de", "us", "at"})
}

// Codes are lower cased, blanks and repeats dropped; a missing name sorts as
// its code, a tie by code; an unknown language collates as the root.
func TestConnectionRegionOrderCleansItsInput(t *testing.T) {
	codes := testingStringList("FR", "", "fr", "it", "es")
	names := testingStringList("Same", "Blank", "Repeat", "Same")
	connect.AssertEqual(t, testingStrings(ConnectionRegionOrder(codes, names, "not a tag")),
		[]string{"", "es", "fr", "it"})
	connect.AssertEqual(t, testingStrings(ConnectionRegionOrder(nil, nil, "")), []string{""})
}
