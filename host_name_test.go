package sdk

import (
	"slices"
	"strings"
	"testing"
)

// Alert 224: a rule made from activity holds the exact hosts seen, and the
// matcher matches them only by those names. Shown as "*.<parent>", they read
// as a wildcard that would also take new subdomains. Exact hosts must show as
// themselves, whatever else is in the set.
func TestCollapseHostNamesShowsExactHostsExactly(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{
			[]string{"split.example", "a.split.example", "b.split.example"},
			[]string{"a.split.example", "b.split.example", "split.example"},
		},
		{
			[]string{"media.split.example", "x.media.split.example"},
			[]string{"media.split.example", "x.media.split.example"},
		},
		{
			[]string{"split.example", "a.split.example", "c.a.split.example"},
			[]string{"a.split.example", "c.a.split.example", "split.example"},
		},
		{
			[]string{"a.split.example", "b.split.example"},
			[]string{"a.split.example", "b.split.example"},
		},
	}
	for _, c := range cases {
		got := CollapseHostNames(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("CollapseHostNames(%v)\n  = %v\n  want %v", c.in, got, c.want)
		}
		for _, name := range got {
			if strings.HasPrefix(name, "*") && !slices.Contains(c.in, name) {
				t.Errorf("CollapseHostNames(%v) shows %q, a wildcard the set doesn't hold", c.in, name)
			}
		}
	}
}

// A wildcard the user typed is shown as typed, next to any exact hosts.
func TestCollapseHostNamesKeepsTypedWildcards(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{
			[]string{"*.split.example"},
			[]string{"*.split.example"},
		},
		{
			[]string{"**.split.example", "*.other.example"},
			[]string{"**.split.example", "*.other.example"},
		},
		{
			[]string{"*.split.example", "split.example", "v5.split.example"},
			[]string{"*.split.example", "split.example", "v5.split.example"},
		},
	}
	for _, c := range cases {
		got := CollapseHostNames(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("CollapseHostNames(%v)\n  = %v\n  want %v", c.in, got, c.want)
		}
	}
}

func TestCollapseHostNamesNormalizes(t *testing.T) {
	got := CollapseHostNames([]string{"Split.example.", "split.example", " A.Split.example ", "", "a.split.example"})
	want := []string{"a.split.example", "split.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("CollapseHostNames = %v, want %v", got, want)
	}
}

// The rule editor opened from activity offers "*.<base>" as an explicit
// choice: once per base, never for an address, a range, a wildcard, a single
// label or a bare public suffix, and not for a base a wildcard already covers.
func TestHostWildcardChoices(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{
			[]string{"v5-rotating.split.example", "p9.split.example", "split.example"},
			[]string{"*.split.example"},
		},
		{
			[]string{"a.b.split.example", "cdn.other.co.uk", "192.0.2.7", "2001:db8::7", "198.51.100.0/24"},
			[]string{"*.other.co.uk", "*.split.example"},
		},
		{
			[]string{"*.split.example", "v5.split.example", "**.other.example", "x.other.example"},
			[]string{},
		},
		{
			[]string{"localhost", "co.uk", "", "*.x.example"},
			[]string{},
		},
		{
			[]string{"V5.Split.Example."},
			[]string{"*.split.example"},
		},
	}
	for _, c := range cases {
		got := HostWildcardChoices(c.in)
		if !slices.Equal(got, c.want) {
			t.Errorf("HostWildcardChoices(%v)\n  = %v\n  want %v", c.in, got, c.want)
		}
	}
}

func TestHostWildcardChoicesList(t *testing.T) {
	hosts := NewStringList()
	hosts.Add("v5.split.example")
	hosts.Add("192.0.2.7")
	got := HostWildcardChoicesList(hosts).getAll()
	if !slices.Equal(got, []string{"*.split.example"}) {
		t.Fatalf("HostWildcardChoicesList = %v", got)
	}
	if HostWildcardChoicesList(nil).Len() != 0 {
		t.Fatal("HostWildcardChoicesList(nil) should be empty")
	}
}

func TestHostBaseName(t *testing.T) {
	cases := map[string]string{
		"example.com":         "example.com",
		"www.example.com":     "example.com",
		"cdn.a.example.com":   "example.com",
		"example.co.uk":       "example.co.uk",
		"www.example.co.uk":   "example.co.uk",
		"cdn.a.example.co.uk": "example.co.uk",
		"co.uk":               "co.uk",
		"uk":                  "uk",
		"example.com.au":      "example.com.au",
		"a.b.example.gob.mx":  "example.gob.mx",
		"a.example.co.jp":     "example.co.jp",
		// case-insensitive suffix match, original case preserved
		"www.Example.CO.UK": "Example.CO.UK",
		// trailing dot
		"www.example.com.": "example.com",
		"localhost":        "localhost",
	}
	for host, expected := range cases {
		if baseName := HostBaseName(host); baseName != expected {
			t.Fatalf("HostBaseName(%q) = %q, expected %q", host, baseName, expected)
		}
	}
}
