//go:build !ios_extension && !sidecar_page

package sdk

// A location search finds a country by the name the app shows for it.
//
// Every app names a country in its own language, from the platform's name for
// the country code: android's and apple's Locale, windows' GeographicRegion,
// linux's iso-codes and the browser's Intl.DisplayNames. The server's location
// index holds its own English names. A search sent to the server alone so
// found nothing for a name the list showed, such as 香港 for Hong Kong in
// Chinese. The app tells the sdk its lookup once (SetCountryNamer), and the
// searches match the countries by the names it returns, beside the server's
// own match:
//   - the location list's search adds the countries of the browse list, the
//     empty query's answer, whose shown name matches the query
//     (LocationsViewController);
//   - the blocked locations screen matches its candidates by the shown name as
//     well as the server's (BlockedLocationsViewController).
//
// A country whose shown name is the server's own is left to the server's
// match, so a search in English answers as before.

import (
	"strings"
	"sync/atomic"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The app's name for a country in the language its location list shows: the
// lookup its list names a country with, so a search matches what the list
// shows. CountryName gets the code as the location carries it, in any case,
// and returns "" for a code it does not name. It is called from the sdk's
// goroutines, with no sdk lock held.
type CountryNamer interface {
	CountryName(countryCode string) string
}

type countryNamerHolder struct {
	namer CountryNamer
}

var processCountryNamerHolder atomic.Pointer[countryNamerHolder]

// SetCountryNamer tells the sdk the app's names for countries, which every
// location search of this process matches beside the server's names. It is
// process-wide, like the app's language: set it once at startup, and again
// when the app's language changes. Nil drops it.
func SetCountryNamer(namer CountryNamer) {
	if namer == nil {
		processCountryNamerHolder.Store(nil)
		return
	}
	processCountryNamerHolder.Store(&countryNamerHolder{
		namer: namer,
	})
}

// The process's country namer (SetCountryNamer), or nil.
func processCountryNamer() CountryNamer {
	if holder := processCountryNamerHolder.Load(); holder != nil {
		return holder.namer
	}
	return nil
}

// The name the app shows for a country location, folded (foldShownName), or
// "" when it shows the server's name: the location is not a country, its code
// is not two letters (the apps then show the server's name too), the app names
// no such code, or its name folds to the server's.
func shownCountryName(namer CountryNamer, location *LocationResult) string {
	if namer == nil || location == nil || location.LocationType != LocationTypeCountry || len(location.CountryCode) != 2 {
		return ""
	}
	shownName := foldShownName(namer.CountryName(location.CountryCode))
	if shownName == "" || shownName == foldShownName(location.Name) {
		return ""
	}
	return shownName
}

// A name or a query as a search compares them: compatibility forms unfolded
// (a full-width letter is its letter), marks dropped (turkiye finds Türkiye),
// and in lower case.
func foldShownName(name string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(strings.TrimSpace(name)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// How a folded name matches a folded query, ranked as the server ranks its
// matches: 0 when a word of the name starts with the query, 1 when the name
// holds it elsewhere (as in a name written without spaces, which Chinese and
// Japanese names are), and false when it does not hold it.
func shownNameMatchDistance(name string, query string) (int, bool) {
	if query == "" {
		return 0, false
	}
	wordStart := true
	for i, r := range name {
		inWord := unicode.IsLetter(r) || unicode.IsNumber(r)
		if inWord && wordStart && strings.HasPrefix(name[i:], query) {
			return 0, true
		}
		wordStart = !inWord
	}
	if strings.Contains(name, query) {
		return 1, true
	}
	return 0, false
}

// The search answer with the countries of the browse list whose shown name
// matches the query. A country the answer lacks joins it with its browse row
// at the shown name's distance; one the answer has keeps its row, at the
// closer of the two distances. Neither the answer nor the browse list changes:
// a row that changes is a copy. Calls the namer, so it runs with no lock held.
func withShownNameCountries(result *FindLocationsResult, browse *FindLocationsResult, query string, namer CountryNamer) *FindLocationsResult {
	foldedQuery := foldShownName(query)
	if result == nil || browse == nil || browse.Locations == nil || namer == nil || foldedQuery == "" {
		return result
	}

	shownDistances := map[[16]byte]int{}
	var shownLocations []*LocationResult
	for i := 0; i < browse.Locations.Len(); i += 1 {
		location := browse.Locations.Get(i)
		if location == nil || location.LocationId == nil {
			continue
		}
		shownName := shownCountryName(namer, location)
		if shownName == "" {
			continue
		}
		distance, ok := shownNameMatchDistance(shownName, foldedQuery)
		if !ok {
			continue
		}
		if _, ok := shownDistances[location.LocationId.id]; !ok {
			shownLocations = append(shownLocations, location)
		}
		shownDistances[location.LocationId.id] = distance
	}
	if len(shownLocations) == 0 {
		return result
	}

	locations := NewLocationResultList()
	answered := map[[16]byte]bool{}
	if result.Locations != nil {
		for i := 0; i < result.Locations.Len(); i += 1 {
			location := result.Locations.Get(i)
			if location != nil && location.LocationId != nil {
				answered[location.LocationId.id] = true
				if distance, ok := shownDistances[location.LocationId.id]; ok && distance < location.MatchDistance {
					closer := *location
					closer.MatchDistance = distance
					location = &closer
				}
			}
			locations.Add(location)
		}
	}
	for _, location := range shownLocations {
		if answered[location.LocationId.id] {
			continue
		}
		shown := *location
		shown.MatchDistance = shownDistances[location.LocationId.id]
		locations.Add(&shown)
	}

	merged := *result
	merged.Locations = locations
	return &merged
}
