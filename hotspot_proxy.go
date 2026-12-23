//go:build !sidecar_page

package sdk

// hotspot_proxy.go -- the hotspot proxy (sdk/hotspot) as every app sees it:
// its status, and the device api that reaches it from the app's process.
//
// The proxy shares a device's tunnel with the devices on its hotspot or
// connection sharing (a laptop on a phone's wi-fi hotspot, a phone on a
// desktop's mobile hotspot or Internet Sharing) through an HTTP and a SOCKS5
// proxy on the hotspot address. It runs in the process that runs the device:
// the android app itself, and elsewhere the tunnel's process -- the apple
// packet tunnel extension, the windows service or the linux daemon -- whose
// device the app reaches through the device rpc. That process makes the proxy
// (hotspot.NewHotspotProxyWithDefaults or hotspot.StartHotspotProxy), which
// attaches itself to the device (DeviceLocal.SetHotspotProxy), and every
// Device then answers for it: GetHotspotProxyStatus, SetHotspotProxyEnabled,
// RegenerateHotspotProxyCredentials and AddHotspotProxyStatusChangeListener.
// The choice and the credentials are the space's local state
// (local_state_hotspot_proxy.go).

// The status error ids. Empty is no error.
const (
	// on, and there is no hotspot or connection sharing to listen on
	HotspotProxyErrorNoHotspot = "hotspot_proxy_error_no_hotspot"
	// on, and a hotspot address could not be listened on, e.g. its ports are
	// taken by another app
	HotspotProxyErrorListenFailed = "hotspot_proxy_error_listen_failed"
	// the proxy closed with its device; the next device has its own proxy
	HotspotProxyErrorClosed = "hotspot_proxy_error_closed"
	// on, and the process that runs the proxy cannot be reached: on apple the
	// vpn is off, so its packet tunnel extension is not running
	HotspotProxyErrorNotRunning = "hotspot_proxy_error_not_running"
)

// Called when the status changes. Read the status with the getter.
type HotspotProxyStatusChangeListener interface {
	HotspotProxyStatusChanged()
}

// One hotspot address the proxy listens on, with what a shared device needs
// to use it. The json names are the c abi's (sdk/cgo).
type HotspotProxyEndpoint struct {
	// the hotspot interface, e.g. wlan1, bridge100 or the name of a windows
	// adapter
	InterfaceName string `json:"interface_name"`
	// the address on that interface, e.g. 192.168.43.1
	Host      string `json:"host"`
	HttpPort  int    `json:"http_port"`
	SocksPort int    `json:"socks_port"`
	// the HTTP proxy with its credentials, http://user:password@host:port
	HttpProxyUrl string `json:"http_proxy_url"`
	// the SOCKS5 proxy with its credentials, resolving names through the
	// tunnel, socks5h://user:password@host:port
	SocksProxyUrl string `json:"socks_proxy_url"`
}

type HotspotProxyEndpointList struct {
	exportedList[*HotspotProxyEndpoint]
}

func NewHotspotProxyEndpointList() *HotspotProxyEndpointList {
	return &HotspotProxyEndpointList{
		exportedList: *newExportedList[*HotspotProxyEndpoint](),
	}
}

// What the proxy is doing. Each read is a new copy. The json names are the c
// abi's (sdk/cgo).
type HotspotProxyStatus struct {
	// the device runs a hotspot proxy: its process made one. False on a device
	// whose process has none, such as a device process older than the proxy,
	// which drops the setters.
	Available bool `json:"available"`
	// the owner turned the proxy on
	Enabled bool `json:"enabled"`
	// listening on at least one hotspot address
	Listening bool `json:"listening"`
	// one of the HotspotProxyError ids, empty for none
	ErrorId string `json:"error_id"`
	// the credentials, kept while the proxy is off; empty before the first
	// time it is turned on
	Username string `json:"username"`
	Password string `json:"password"`
	// the addresses listened on; empty while not listening
	Endpoints *HotspotProxyEndpointList `json:"endpoints"`
}

// A status with no proxy behind it: unavailable, off and listening nowhere.
func newUnavailableHotspotProxyStatus() *HotspotProxyStatus {
	return &HotspotProxyStatus{
		Endpoints: NewHotspotProxyEndpointList(),
	}
}

// A deep copy, endpoints included, so the copy shares nothing with the
// original. Nil endpoints become an empty list.
func copyHotspotProxyStatus(status *HotspotProxyStatus) *HotspotProxyStatus {
	if status == nil {
		return newUnavailableHotspotProxyStatus()
	}
	statusCopy := *status
	statusCopy.Endpoints = NewHotspotProxyEndpointList()
	if status.Endpoints != nil {
		for _, endpoint := range status.Endpoints.values {
			if endpoint == nil {
				continue
			}
			endpointCopy := *endpoint
			statusCopy.Endpoints.Add(&endpointCopy)
		}
	}
	return &statusCopy
}

// The status as it crosses the device rpc: gob carries no gomobile list, so
// the endpoints are a slice.
type HotspotProxyStatusRpc struct {
	Available bool
	Enabled   bool
	Listening bool
	ErrorId   string
	Username  string
	Password  string
	Endpoints []*HotspotProxyEndpoint
}

func newHotspotProxyStatusRpc(status *HotspotProxyStatus) *HotspotProxyStatusRpc {
	statusCopy := copyHotspotProxyStatus(status)
	return &HotspotProxyStatusRpc{
		Available: statusCopy.Available,
		Enabled:   statusCopy.Enabled,
		Listening: statusCopy.Listening,
		ErrorId:   statusCopy.ErrorId,
		Username:  statusCopy.Username,
		Password:  statusCopy.Password,
		Endpoints: statusCopy.Endpoints.getAll(),
	}
}

func (self *HotspotProxyStatusRpc) toHotspotProxyStatus() *HotspotProxyStatus {
	status := &HotspotProxyStatus{
		Available: self.Available,
		Enabled:   self.Enabled,
		Listening: self.Listening,
		ErrorId:   self.ErrorId,
		Username:  self.Username,
		Password:  self.Password,
		Endpoints: NewHotspotProxyEndpointList(),
	}
	for _, endpoint := range self.Endpoints {
		if endpoint == nil {
			continue
		}
		endpointCopy := *endpoint
		status.Endpoints.Add(&endpointCopy)
	}
	return status
}
