// The ios network extension's library without its gomobile bindings: the
// packages its binding binds (build_apple), linked into a program that only
// runs their package inits. TestIosExtensionInitAllocationBudget builds it
// with the extension's tags and reads its init trace.
package main

import (
	_ "github.com/urnetwork/sdk/v2026"
	_ "github.com/urnetwork/sdk/v2026/hotspot"
)

func main() {}
