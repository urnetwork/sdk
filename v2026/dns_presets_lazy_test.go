package sdk

import (
	"regexp"
	"runtime"
	"sync"
	"testing"
)

// Every pattern of a catalog, by the preset that has it.
func dnsPresetCatalogPatterns(catalog *dnsPresetCatalog) map[string][]*dnsPresetPattern {
	presetPatterns := map[string][]*dnsPresetPattern{}
	for _, preset := range catalog.presets {
		if personal := preset.personalId; personal != nil {
			if personal.dotHostnamePattern != nil {
				presetPatterns[preset.presetId] = append(presetPatterns[preset.presetId], personal.dotHostnamePattern)
			}
			presetPatterns[preset.presetId] = append(presetPatterns[preset.presetId], personal.idPatterns...)
		}
	}
	return presetPatterns
}

// The patterns of catalog compiled so far. Read by one goroutine, after the
// work that may compile them.
func dnsPresetCatalogCompiledPatterns(catalog *dnsPresetCatalog) map[string]int {
	presetCompiled := map[string]int{}
	for presetId, patterns := range dnsPresetCatalogPatterns(catalog) {
		for _, pattern := range patterns {
			if pattern.compiled != nil {
				presetCompiled[presetId] += 1
			}
		}
	}
	return presetCompiled
}

// The ios packet tunnel extension builds the catalog when it resolves the
// stored selection. Building it compiled every personal preset's patterns,
// about 48 KiB the extension kept and never matched. Now the build and a
// resolve of a preset without a personal id compile nothing, and a personal
// preset's resolve compiles only its own patterns.
func TestDnsPresetCatalogCompilesPatternsOnFirstUse(t *testing.T) {
	catalog := newBuiltInDnsPresetCatalog()
	if len(dnsPresetCatalogPatterns(catalog)) == 0 {
		t.Fatal("the catalog has no personal preset patterns")
	}
	if compiled := dnsPresetCatalogCompiledPatterns(catalog); len(compiled) != 0 {
		t.Fatalf("building the catalog compiled %v", compiled)
	}

	dnsPresetCatalogOverride.Store(catalog)
	t.Cleanup(func() {
		dnsPresetCatalogOverride.Store(nil)
	})
	if selection := resolveDnsResolverSelection("cloudflare", ""); selection.preset == nil || selection.unavailable {
		t.Fatal("the cloudflare preset does not resolve")
	}
	if compiled := dnsPresetCatalogCompiledPatterns(catalog); len(compiled) != 0 {
		t.Fatalf("resolving a preset without a personal id compiled %v", compiled)
	}

	personal := catalog.preset("nextdns-personal")
	if personal == nil || personal.personalId == nil {
		t.Fatal("the catalog has no nextdns personal preset")
	}
	selection := resolveDnsResolverSelection(personal.presetId, personal.personalId.example)
	if selection.preset != personal || selection.unavailable {
		t.Fatalf("the nextdns personal preset with its example id does not resolve: %+v", selection)
	}
	compiled := dnsPresetCatalogCompiledPatterns(catalog)
	if len(compiled) != 1 || compiled[personal.presetId] == 0 {
		t.Fatalf("resolving the nextdns personal preset compiled %v, want only its own patterns", compiled)
	}
}

// Each lazy pattern is the literal the catalog compiled at build: the same
// source, and the same answers for each personal preset's example, its DoT
// hostname and ids it must refuse.
func TestDnsPresetLazyPatternsAreTheBuildPatterns(t *testing.T) {
	catalog := newBuiltInDnsPresetCatalog()
	for presetId, patterns := range dnsPresetCatalogPatterns(catalog) {
		for _, pattern := range patterns {
			eager := regexp.MustCompile(pattern.String())
			lazy := pattern.compiledRegexp()
			if lazy.String() != eager.String() || lazy.NumSubexp() != eager.NumSubexp() {
				t.Errorf("preset %s pattern %q compiled as %q", presetId, pattern.String(), lazy.String())
			}
		}
	}
	for _, preset := range catalog.presets {
		personal := preset.personalId
		if personal == nil {
			continue
		}
		inputs := []string{
			personal.example,
			personal.normalizeCase(personal.example),
			personal.example + "-",
			"-" + personal.example,
			"",
			"zz",
		}
		for _, input := range inputs {
			eagerValid := false
			for _, pattern := range personal.idPatterns {
				if regexp.MustCompile(pattern.String()).MatchString(input) {
					eagerValid = true
				}
			}
			lazyValid := false
			for _, pattern := range personal.idPatterns {
				if pattern.compiledRegexp().MatchString(input) {
					lazyValid = true
				}
			}
			if eagerValid != lazyValid {
				t.Errorf("preset %s id %q matches %t lazily, %t at build", preset.presetId, input, lazyValid, eagerValid)
			}
		}
		if personal.dotHostnamePattern != nil {
			eager := regexp.MustCompile(personal.dotHostnamePattern.String())
			id, ok := personal.idFromDotHostname(personal.example + ".example")
			eagerGroups := eager.FindStringSubmatch(personal.example + ".example")
			if ok != (len(eagerGroups) == 2 && eagerGroups[1] != "") || (ok && id != eagerGroups[1]) {
				t.Errorf("preset %s reads a DoT hostname differently lazily", preset.presetId)
			}
		}
		if !personal.idValid(personal.normalizeCase(personal.example)) {
			t.Errorf("preset %s refuses its own example %q", preset.presetId, personal.example)
		}
	}
}

// Callers that use a pattern first at once all get the one compilation.
func TestDnsPresetPatternConcurrentFirstUse(t *testing.T) {
	pattern := newDnsPresetPattern(`^[0-9a-f]{6}$`)
	const callerCount = 16
	compiled := make([]*regexp.Regexp, callerCount)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			compiled[i] = pattern.compiledRegexp()
			if !compiled[i].MatchString("abc123") || compiled[i].MatchString("abc12") {
				t.Errorf("caller %d got a pattern that answers wrong", i)
			}
		}()
	}
	close(start)
	wg.Wait()
	for i := range compiled {
		if compiled[i] != compiled[0] {
			t.Fatalf("caller %d got another compilation", i)
		}
	}
}

// What the catalog keeps: built lazily, and with every pattern compiled, as
// the build did before. Logged for the record; heap deltas are not exact.
func TestDnsPresetCatalogRetainedBytes(t *testing.T) {
	heapAlloc := func() uint64 {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before := heapAlloc()
	catalog := newBuiltInDnsPresetCatalog()
	lazy := heapAlloc()
	for _, patterns := range dnsPresetCatalogPatterns(catalog) {
		for _, pattern := range patterns {
			pattern.compiledRegexp()
		}
	}
	compiled := heapAlloc()
	runtime.KeepAlive(catalog)
	t.Logf(
		"catalog retained %d bytes lazily, %d with every pattern compiled (%d for the patterns)",
		int64(lazy)-int64(before),
		int64(compiled)-int64(before),
		int64(compiled)-int64(lazy),
	)
}
