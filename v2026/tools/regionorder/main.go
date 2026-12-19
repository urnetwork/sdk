// Writes the sdk's connection region order table
// (connection_region_order_table.go): for each language the apps ship, the
// connection regions in the order of their names in that language. The names
// are CLDR's (golang.org/x/text/language/display) and the order is CLDR's
// collation for the language (golang.org/x/text/collate). This tool, in a
// module of its own, is the only code that links collate: linked into the
// libraries, its root table cost each of them about 1.45 MiB (sdk ca8cdbc1).
//
// The sdk's go:generate (connection_region_order.go) runs it:
//
//	go run ./tools/ingresscodes | go -C tools/regionorder run . \
//		-store ../../../localizations/gen/store.mjs -out ../../connection_region_order_table.go
//
// Run it again when a region or a shipped language changes: the sdk's tests
// fail until the table covers both.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

func main() {
	store := flag.String("store", "", "the localizations store's gen/store.mjs, whose LOCALES are the shipped languages")
	codesPath := flag.String("codes", "-", "the regions, one code a line (tools/ingresscodes); - reads stdin")
	out := flag.String("out", "", "the table to write")
	flag.Parse()
	if *store == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}

	source, err := os.ReadFile(*store)
	if err != nil {
		fail(err)
	}
	locales, err := storeLocales(string(source))
	if err != nil {
		fail(err)
	}
	codes, err := readCodes(*codesPath)
	if err != nil {
		fail(err)
	}

	orders := map[string][]string{}
	for _, locale := range locales {
		order, err := regionOrder(locale, codes)
		if err != nil {
			fail(err)
		}
		orders[strings.ToLower(locale)] = order
	}
	// a base language the store ships only with a region (none today) is
	// read as its first such locale
	for _, locale := range locales {
		base, _, found := strings.Cut(strings.ToLower(locale), "-")
		if _, ok := orders[base]; found && !ok {
			orders[base] = orders[strings.ToLower(locale)]
		}
	}

	table, err := render(orders)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(*out, table, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "regionorder:", err)
	os.Exit(1)
}

var localesPattern = regexp.MustCompile(`(?s)export const LOCALES = \[(.*?)\];`)
var quotedPattern = regexp.MustCompile(`"([^"]+)"`)

// storeLocales reads the store's LOCALES (gen/store.mjs), its shipped
// languages as BCP 47 tags ("zh" is Simplified Chinese).
func storeLocales(source string) ([]string, error) {
	match := localesPattern.FindStringSubmatch(source)
	if match == nil {
		return nil, fmt.Errorf("the store names no LOCALES")
	}
	var locales []string
	for _, quoted := range quotedPattern.FindAllStringSubmatch(match[1], -1) {
		locales = append(locales, quoted[1])
	}
	if len(locales) == 0 {
		return nil, fmt.Errorf("the store's LOCALES are empty")
	}
	return locales, nil
}

func readCodes(path string) ([]string, error) {
	var reader io.Reader = os.Stdin
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}
	var codes []string
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		code := strings.ToLower(strings.TrimSpace(scanner.Text()))
		if code != "" && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(codes) == 0 {
		return nil, fmt.Errorf("no regions to order")
	}
	return codes, nil
}

// regionOrder orders the codes by their CLDR names in the locale's language,
// collated for it, a tie by code. A locale CLDR cannot name a region in is an
// error: the table would order it by English names without saying so.
func regionOrder(locale string, codes []string) ([]string, error) {
	tag, err := language.Parse(locale)
	if err != nil {
		return nil, fmt.Errorf("locale %s: %w", locale, err)
	}
	namer := display.Regions(tag)
	if namer == nil {
		return nil, fmt.Errorf("locale %s: CLDR names no regions in it", locale)
	}
	names := map[string]string{}
	for _, code := range codes {
		region, err := language.ParseRegion(code)
		if err != nil {
			return nil, fmt.Errorf("region %s: %w", code, err)
		}
		name := namer.Name(region)
		if name == "" {
			return nil, fmt.Errorf("locale %s: CLDR has no name for %s", locale, code)
		}
		names[code] = name
	}
	collator := collate.New(tag)
	order := slices.Clone(codes)
	slices.SortStableFunc(order, func(a string, b string) int {
		if c := collator.CompareString(names[a], names[b]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return order, nil
}

func render(orders map[string][]string) ([]byte, error) {
	languages := make([]string, 0, len(orders))
	for lang := range orders {
		languages = append(languages, lang)
	}
	slices.Sort(languages)

	var b bytes.Buffer
	b.WriteString("// Code generated by tools/regionorder; DO NOT EDIT.\n\n")
	b.WriteString("//go:build !ios_extension && !js\n\n")
	b.WriteString("package sdk\n\n")
	b.WriteString("// connectionRegionOrders is, for each language the apps ship (the\n")
	b.WriteString("// localizations store's LOCALES, lower cased), the connection regions\n")
	b.WriteString("// (IngressCountryCodes) in the order of their CLDR names in that language,\n")
	b.WriteString("// collated for it. ConnectionRegionOrder reads it.\n")
	b.WriteString("var connectionRegionOrders = map[string][]string{\n")
	for _, lang := range languages {
		quoted := make([]string, 0, len(orders[lang]))
		for _, code := range orders[lang] {
			quoted = append(quoted, fmt.Sprintf("%q", code))
		}
		fmt.Fprintf(&b, "\t%q: {%s},\n", lang, strings.Join(quoted, ", "))
	}
	b.WriteString("}\n")
	return format.Source(b.Bytes())
}
