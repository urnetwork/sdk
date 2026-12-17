package main

// The packages the mobile bindings bind, so this module's requirements carry
// everything they build. The hotspot proxy is bound for android and for the
// apple packet tunnel extension.
import (
	_ "github.com/urnetwork/sdk/v2026"
	_ "github.com/urnetwork/sdk/v2026/hotspot"
)
