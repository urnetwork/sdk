//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Each screen's controller starts, stops and closes as every other: an action
// named as one of these would hide it from the bindings.
var _ = []ViewController{
	(*SidecarShellViewController)(nil),
}

// Does again until the window, which grows by a page each time it is read again,
// holds as many rows as it may. What crosses after that is the change alone.
func testWindowGrown(count func() int, again func()) {
	for held := -1; held != count(); {
		held = count()
		again()
	}
}
