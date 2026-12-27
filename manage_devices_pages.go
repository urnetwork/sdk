//go:build !ios_extension && !sidecar_page

package sdk

// manage_devices_pages.go -- the devices page of a network of any size: search,
// the filter, the counts and the pages (manage_devices_view_controller.go holds
// the page's other state).
//
// The server searches, orders and counts (GET /network/clients with
// `order=recent`): connected devices first, then by when they were last seen.
// The controller holds a window of the rows, never all of them. A list that is
// scrolled on past the window drops rows at the other end, and LoadBefore reads
// those again. This device is read by itself, so it is first wherever the
// window is.
//
// The hosted proxies come whole from their own list, and are searched, filtered
// and put in their place here.
//
// An answer for an earlier search or filter is dropped.

const (
	// Keep these untyped so gomobile exports them on every app platform.

	ManageDevicesFilterAll = "all"
	// the ones that take a slot now
	ManageDevicesFilterConnected = "connected"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// there are rows, or the list is not loaded
	ManageDevicesEmptyNone      = ""
	ManageDevicesEmptyNoDevices = "no_devices"
	// nothing matches the search
	ManageDevicesEmptyNoMatch = "no_match"
	// no search, and nothing is connected
	ManageDevicesEmptyNoneConnected = "none_connected"
)

// the next rows could not be loaded, and the rows before stay; LoadMore or
// LoadBefore tries again
const ManageDevicesErrorLoadMoreFailed = "load_more_failed"

// Searches the devices by name, description, system and model, and client id.
// The empty text is the whole list. The answer comes once the typing rests.
func (self *ManageDevicesViewController) SetSearch(search string) {}

// Shows a ManageDevicesFilter* list.
func (self *ManageDevicesViewController) SetFilter(filterId string) {}

// Loads the rows after the last one, where HasMore says that there are some.
func (self *ManageDevicesViewController) LoadMore() {}

// Loads the rows before the first one again, where HasBefore says that the
// window left them.
func (self *ManageDevicesViewController) LoadBefore() {}
