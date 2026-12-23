//go:build !ios_extension

package sdk

// sidecar_size_tier.go -- the form a list takes for how much it holds
// (DESIGN-UI, "Size-adaptive display").

// How much a list holds, counting what the person may see before any search or
// filter. Keep these untyped so gomobile exports them on every app platform.
const (
	// up to 12: all of them, the same on every device
	SidecarSizeSmall = "small"
	// 13 to 100: in groups, what needs attention first. A narrow window opens
	// the first group and folds the others under their counts
	SidecarSizeMedium = "medium"
	// 101 or more: totals, filters, search, and rows as the person scrolls
	SidecarSizeLarge = "large"
)

const (
	sidecarSizeSmallCount  = 12
	sidecarSizeMediumCount = 100
)

func sidecarSizeOf(count int) string {
	switch {
	case count <= sidecarSizeSmallCount:
		return SidecarSizeSmall
	case count <= sidecarSizeMediumCount:
		return SidecarSizeMedium
	}
	return SidecarSizeLarge
}
