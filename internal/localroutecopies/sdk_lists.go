// Package localroutecopies holds the apps' copies of the sdk's one list of
// local destinations (tunnel_local_routes.go) to the lists the sdk exports,
// GetTunnelExcludedRoutesIpv4/Ipv6 and GetTunnelCaptureRoutesIpv4/Ipv6, in the
// sdk's order. Apple reads the list from the sdk at run time and keeps copies
// only as test fixtures. Android reads it at run time too, and compiles a copy
// for its Always-on guard, which runs before first unlock, where the sdk
// cannot load. Windows and Linux compile a copy into the app.
//
// tools/localroutescopy runs it from each app's build and from the nightly
// (build/all/run.sh), against that app's checkout, so an app's change fails
// that app's build and never the sdk's suite (owner 2026-12-21).
//
// The sdk's lists are read from its source, not from package sdk, so the tool
// builds from the standard library alone: the excluded lists are the
// tunnelExcludedRoutesIpv4/Ipv6 composite literals of netip.MustParsePrefix
// calls in tunnel_local_routes.go, and the capture lists their complements,
// computed as tunnelCaptureRoutes there computes them. The sdk's
// tunnel_local_routes_copies_test.go holds what this reads to the exported
// getters, so the two cannot drift apart.
//
// Standard library only.
package localroutecopies

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/netip"
	"path/filepath"
	"strconv"
)

// The sdk source that holds the lists, in the sdk checkout's root.
const SdkSourceName = "tunnel_local_routes.go"

// The sdk's four lists, each as "address/length" prefixes in the sdk's order,
// the order its getters export.
type SdkLists struct {
	ExcludedIpv4 []string
	ExcludedIpv6 []string
	CaptureIpv4  []string
	CaptureIpv6  []string
}

// The lists of the sdk checkout in the directory. An error when its source
// cannot be read, holds no list of the name, or holds a list element other
// than netip.MustParsePrefix of a valid prefix's literal, since a list read
// past what it holds would be a list the sdk does not export.
func ReadSdkLists(sdkDirectory string) (*SdkLists, error) {
	path := filepath.Join(sdkDirectory, SdkSourceName)
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("the sdk's lists: %w", err)
	}
	readList := func(name string) ([]netip.Prefix, error) {
		var list *ast.CompositeLit
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.VAR {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, identifier := range value.Names {
					if identifier.Name != name {
						continue
					}
					if len(value.Values) != len(value.Names) {
						return nil, fmt.Errorf("%s: %s is not a list literal", fileSet.Position(identifier.Pos()), name)
					}
					composite, ok := value.Values[i].(*ast.CompositeLit)
					if !ok {
						return nil, fmt.Errorf("%s: %s is not a list literal", fileSet.Position(identifier.Pos()), name)
					}
					list = composite
				}
			}
		}
		if list == nil {
			return nil, fmt.Errorf("%s has no var %s", path, name)
		}
		prefixes := []netip.Prefix{}
		for _, element := range list.Elts {
			notAPrefix := fmt.Errorf("%s: an element of %s that is not netip.MustParsePrefix of a prefix literal", fileSet.Position(element.Pos()), name)
			call, ok := element.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return nil, notAPrefix
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "MustParsePrefix" {
				return nil, notAPrefix
			}
			if packageName, ok := selector.X.(*ast.Ident); !ok || packageName.Name != "netip" {
				return nil, notAPrefix
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return nil, notAPrefix
			}
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				return nil, notAPrefix
			}
			prefix, err := netip.ParsePrefix(text)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", fileSet.Position(element.Pos()), name, err)
			}
			prefixes = append(prefixes, prefix)
		}
		return prefixes, nil
	}

	excludedIpv4, err := readList("tunnelExcludedRoutesIpv4")
	if err != nil {
		return nil, err
	}
	excludedIpv6, err := readList("tunnelExcludedRoutesIpv6")
	if err != nil {
		return nil, err
	}
	texts := func(prefixes []netip.Prefix) []string {
		routes := []string{}
		for _, prefix := range prefixes {
			routes = append(routes, prefix.String())
		}
		return routes
	}
	return &SdkLists{
		ExcludedIpv4: texts(excludedIpv4),
		ExcludedIpv6: texts(excludedIpv6),
		CaptureIpv4:  texts(captureRoutes(netip.MustParsePrefix("0.0.0.0/0"), excludedIpv4)),
		CaptureIpv6:  texts(captureRoutes(netip.MustParsePrefix("::/0"), excludedIpv6)),
	}, nil
}

// Everything in `all` except the excluded prefixes, as the fewest aligned
// prefixes, in address order: the sdk's tunnelCaptureRoutes, which package
// sdk cannot share with its own subpackage. A prefix that overlaps no
// exclusion is kept whole, one an exclusion covers is dropped, and one that
// strictly contains an exclusion is split into its two halves.
func captureRoutes(all netip.Prefix, excludedPrefixes []netip.Prefix) []netip.Prefix {
	capturePrefixes := []netip.Prefix{}
	var split func(prefix netip.Prefix)
	split = func(prefix netip.Prefix) {
		containsExclusion := false
		for _, excludedPrefix := range excludedPrefixes {
			if excludedPrefix.Bits() <= prefix.Bits() && excludedPrefix.Contains(prefix.Addr()) {
				// covered by the exclusion
				return
			}
			if prefix.Bits() < excludedPrefix.Bits() && prefix.Contains(excludedPrefix.Addr()) {
				containsExclusion = true
			}
		}
		if !containsExclusion {
			capturePrefixes = append(capturePrefixes, prefix)
			return
		}
		// the high half sets the first bit past the prefix
		highBytes := prefix.Addr().AsSlice()
		highBytes[prefix.Bits()/8] |= 0x80 >> (prefix.Bits() % 8)
		highAddr, _ := netip.AddrFromSlice(highBytes)
		split(netip.PrefixFrom(prefix.Addr(), prefix.Bits()+1))
		split(netip.PrefixFrom(highAddr, prefix.Bits()+1))
	}
	split(all.Masked())
	return capturePrefixes
}
