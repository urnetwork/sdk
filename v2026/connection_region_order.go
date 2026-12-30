//go:build !ios_extension && !js

package sdk

import (
	"cmp"
	"slices"
	"strings"
)

//go:generate sh -c "go run ./tools/ingresscodes | go -C tools/regionorder run . -locales ../../testdata/localizations-locales-pin.txt -out ../../connection_region_order_table.go"

// ConnectionRegionOrder returns the connection region picker's codes in the
// order every app shows them: Other / Undisclosed ("") first, then the regions
// in the order of their names in the app's language, collated for it, from
// the generated table (connectionRegionOrders, tools/regionorder); the table
// holds CLDR's order of CLDR's names, so a library links no collation tables
// (about 1.45 MiB each, sdk ca8cdbc1). `codes` are the regions
// (IngressCountryCodes), lower cased, blanks and repeats dropped; a code the
// table does not order goes after the others, by `names`, their names in the
// app's language paired by index, compared plainly, a tie by code (a missing
// or empty name reads as its code). `languageTag` is the app's language (BCP
// 47, "pt-BR"): the table's order for the whole tag, else for the tag without
// its script ("zh-Hant-HK" reads zh-HK), else for its base language, else
// English's. The names stay the app's: only the order is the sdk's. Not in the
// web build, which resolves no names itself and has no picker.
func ConnectionRegionOrder(codes *StringList, names *StringList, languageTag string) *StringList {
	type region struct {
		code string
		name string
	}
	var regions []region
	if codes != nil {
		for i := 0; i < codes.Len(); i += 1 {
			code := strings.ToLower(strings.TrimSpace(codes.Get(i)))
			if code == "" || slices.ContainsFunc(regions, func(r region) bool { return r.code == code }) {
				continue
			}
			name := ""
			if names != nil && i < names.Len() {
				name = strings.TrimSpace(names.Get(i))
			}
			if name == "" {
				name = code
			}
			regions = append(regions, region{code: code, name: name})
		}
	}

	rank := map[string]int{}
	for i, code := range connectionRegionTableOrder(languageTag) {
		rank[code] = i
	}
	slices.SortStableFunc(regions, func(a region, b region) int {
		aRank, aOrdered := rank[a.code]
		bRank, bOrdered := rank[b.code]
		switch {
		case aOrdered && bOrdered:
			return cmp.Compare(aRank, bRank)
		case aOrdered:
			return -1
		case bOrdered:
			return 1
		}
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.code, b.code)
	})

	order := NewStringList()
	order.Add("")
	for _, r := range regions {
		order.Add(r.code)
	}
	return order
}

// connectionRegionTableOrder is the table's order for a language tag: the
// whole tag, the tag without its script subtag, its base language, English.
func connectionRegionTableOrder(languageTag string) []string {
	tag := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(languageTag), "_", "-"))
	subtags := strings.Split(tag, "-")
	candidates := []string{tag}
	if 3 <= len(subtags) && len(subtags[1]) == 4 {
		candidates = append(candidates, strings.Join(append([]string{subtags[0]}, subtags[2:]...), "-"))
	}
	candidates = append(candidates, subtags[0], "en")
	for _, candidate := range candidates {
		if order, ok := connectionRegionOrders[candidate]; ok {
			return order
		}
	}
	return nil
}
