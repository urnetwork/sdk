//go:build !ios_extension && !js

package sdk

import (
	"slices"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// ConnectionRegionOrder returns the connection region picker's codes in the
// order every app shows them: Other / Undisclosed ("") first, then the regions
// by their names in the app's language, collated for that language, a tie by
// code. `codes` are the regions (IngressCountryCodes), lower cased, blanks and
// repeats dropped; `names` their names in the app's language, paired by index,
// and a missing or empty name sorts as its code. `languageTag` is the app's
// language (BCP 47, "pt-BR"); an empty or unknown one collates as the root
// language. The names stay the app's: only the order is the sdk's. Not in the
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

	tag, err := language.Parse(strings.TrimSpace(languageTag))
	if err != nil {
		tag = language.Und
	}
	collator := collate.New(tag)
	slices.SortStableFunc(regions, func(a region, b region) int {
		if c := collator.CompareString(a.name, b.name); c != 0 {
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
