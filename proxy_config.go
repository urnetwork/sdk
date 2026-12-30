//go:build !sidecar_page

package sdk

import "time"

// Proxy wire models are shared with auth APIs on every platform. The hosted
// proxy lifecycle itself is a Go-embedder API in proxy_device.go.

func DefaultProxyConfig() *ProxyConfig {
	return &ProxyConfig{
		EnableHttp: true,
	}
}

// `model.ProxyConfig`: the proxy device request on /network/auth-client
type ProxyConfig struct {
	LockCallerIp bool     `json:"lock_caller_ip"`
	LockIpList   []string `json:"lock_ip_list"`

	// EnableSocks, EnableHttp and HttpRequireAuth are not read by the
	// server: the SOCKS and WireGuard legs are gated by the network's plan
	// (pro.yml features), and HTTP is always on. They are kept for the wasm
	// projection (js/main.go) that still sets them.
	EnableSocks     bool `json:"enable_socks"`
	EnableHttp      bool `json:"enable_http"`
	HttpRequireAuth bool `json:"http_require_auth"`
	// HttpsRequireAuth asks for proxy authentication on the HTTPS leg
	HttpsRequireAuth bool `json:"https_require_auth"`
	// EnableWg asks for a WireGuard leg (issued only when the plan allows it)
	EnableWg bool `json:"enable_wg"`
	// WgPresharedKey, with EnableWg, asks for a WireGuard config with a shared
	// secret. The create is refused when none can be set
	// (AuthNetworkClientError.WgPresharedKeyUnavailable), and the config is
	// shown only in its answer.
	WgPresharedKey bool `json:"wg_preshared_key,omitempty"`

	// EnableOpenVpn asks for an OpenVPN leg (UR Pro): the proxy is created
	// with an OpenVPN profile, shown only in the create's answer
	// (ProxyConfigResult.OpenVpnProfile). A proxy carries WireGuard or
	// OpenVPN, not both: with EnableWg the create is refused. Without Pro the
	// create is refused with AuthNetworkClientError.UpgradeRequired, and when
	// no proxy host serves OpenVPN with
	// AuthNetworkClientError.OpenVpnUnavailable; neither spends the proxy cap
	// or the creation rate. Sent only when set, so an older server is sent
	// what it was sent before.
	EnableOpenVpn bool `json:"enable_openvpn,omitempty"`
	// OpenVpnTransport, with EnableOpenVpn, is the one transport the profile
	// carries (OpenVpnTransport*): "udp", the server's default when empty, or
	// "tcp", for networks that block UDP
	OpenVpnTransport string `json:"openvpn_transport,omitempty"`

	// UniqueExit pins the proxy to one exit whose egress IP no other active
	// unique-exit proxy of the network uses (server
	// HOSTED-PROXY-UNIQUE-EXIT.md §2). Pro only; the create counts against the
	// network's hosted proxy cap and creation rate like any proxy. The
	// initial device state's location, if any, limits where the exit is drawn.
	UniqueExit bool `json:"unique_exit,omitempty"`
	// What happens when a unique exit fails (ProxyUniqueExitReplace*): "auto"
	// (the server's default when empty) assigns a new unique exit after a
	// short grace; "manual" keeps the proxy on its exit until the customer
	// rotates it, and doesn't block traffic; "strict" is manual that also
	// stops traffic. A strict proxy checks through its own tunnel that its
	// exit still answers from the address it was pinned to, every 15 to 20 s
	// while it carries traffic and once a minute after 10 minutes without.
	// Once a check finds the exit failing or on another address, the proxy
	// refuses new connections and ends open ones, until the reason clears and
	// a check finds the pinned address again, or until the proxy is rotated.
	// A new strict exit carries nothing until its first check
	// (ProxyExitStatePending).
	UniqueExitReplace string `json:"unique_exit_replace,omitempty"`

	// "residential" (ProxyExitClassResidential) limits every exit the proxy
	// picks to providers whose exit address and connection address the
	// platform classifies as a consumer ISP (home broadband or mobile), with
	// or without UniqueExit. Pro only. There is no fallback: without supply
	// the create is refused (AuthNetworkClientError.NoResidentialSupply, or
	// NoUniqueSupply with UniqueExit). Empty allows any exit.
	ExitClass string `json:"exit_class,omitempty"`
	// With UniqueExit only: the exit is drawn from any of up to 64 country,
	// region or city location ids, such as a set of US states, in place of
	// the initial device state's location, which is still required.
	ExitLocationIds *IdList `json:"exit_location_ids,omitempty"`

	InitialDeviceState *ProxyDeviceState `json:"initial_device_state"`
}

// The values of ProxyConfig.UniqueExitReplace and ProxyExit.ReplaceMode.
const (
	ProxyUniqueExitReplaceAuto   = "auto"
	ProxyUniqueExitReplaceManual = "manual"
	ProxyUniqueExitReplaceStrict = "strict"
)

// The values of ProxyConfig.ExitClass and ProxyExit.ExitClass.
const (
	ProxyExitClassResidential = "residential"
)

// The values of ProxyConfig.OpenVpnTransport,
// CreateProxyOpenVpnProfileArgs.Transport and OpenVpnProfile.Transport.
const (
	OpenVpnTransportUdp = "udp"
	OpenVpnTransportTcp = "tcp"
)

// The values of ProxyExit.State.
const (
	ProxyExitStateAssigned  = "assigned"
	ProxyExitStateReplacing = "replacing"
	ProxyExitStateNoSupply  = "no_supply"
	// a strict proxy's new exit, after a create or a rotate, that is not
	// confirmed yet; the proxy carries nothing on it until it is
	ProxyExitStatePending = "pending"
)

// The values of ProxyExit.StateReason, set with "replacing" or "no_supply". A
// strict proxy reports the failure itself, never "manual".
const (
	ProxyExitStateReasonOffline     = "offline"
	ProxyExitStateReasonUnreachable = "unreachable"
	ProxyExitStateReasonVerdict     = "verdict"
	ProxyExitStateReasonCollision   = "collision"
	ProxyExitStateReasonCap         = "cap"
	ProxyExitStateReasonManual      = "manual"
	ProxyExitStateReasonNoSupply    = "no_supply"
	// the exit no longer counts as the proxy's ExitClass
	ProxyExitStateReasonExitClass = "exit_class"
	// a strict proxy's exit answered from another address than the one it
	// was pinned to
	ProxyExitStateReasonIpChanged = "ip_changed"
)

// `model.ProxyExit`: the current exit of a unique-exit proxy, reported in
// `proxy_config_result.exit` and beside `proxy_client` in the /network/proxies
// listing. The exit's IP is never sent; ExitId is an opaque id that stays the
// same while the proxy keeps one exit and changes when it is replaced or
// rotated, and is absent while the proxy has no exit.
type ProxyExit struct {
	ExitId      *Id    `json:"exit_id,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	ExitSince   *Time  `json:"exit_since,omitempty"`
	// "assigned", "replacing" or "no_supply", and for a strict proxy also
	// "pending" (ProxyExitState*)
	State string `json:"state"`
	// StateReason says why, with "replacing" or "no_supply"
	// (ProxyExitStateReason*)
	StateReason string `json:"state_reason,omitempty"`
	// the proxy's ProxyConfig.UniqueExitReplace: "auto", "manual" or
	// "strict"
	ReplaceMode string `json:"replace_mode"`
	// the proxy's ProxyConfig.ExitClass, absent for a proxy without one
	ExitClass string `json:"exit_class,omitempty"`
}

// `model.ExtendedProxyDeviceState`. The server's
// `dns_resolver_settings` (connect.DnsResolverSettings) is not modeled here.
type ProxyDeviceState struct {
	Location *ConnectLocation `json:"location"`
	// StrictLocation keeps the proxy in its location for good. Unset, as in
	// every proxy before the field, a city or region without a provider
	// available for the proxy is answered from its region, then its country.
	StrictLocation     bool                `json:"strict_location,omitempty"`
	PerformanceProfile *PerformanceProfile `json:"performance_profile"`
	// CountryCode is the lowercase iso 3166-1 alpha-2 country the proxy
	// device should appear in
	CountryCode string `json:"country_code,omitempty"`
}

// `model.ProxyConfigResult`: `keepalive_seconds` plus the fields of
// `model.ProxyClient` flattened beside it (compare ProxyClient).
// ExpirationTime, HttpProxyAuth and SocksProxyAuth are never sent by the
// server; they are kept for the wasm projection (js/main.go).
type ProxyConfigResult struct {
	ExpirationTime   time.Time `json:"expiration_time"`
	KeepaliveSeconds int       `json:"keepalive_seconds"`
	ChangeId         int64     `json:"change_id,omitempty"`
	CreateTime       *Time     `json:"create_time,omitempty"`
	ProxyId          *Id       `json:"proxy_id,omitempty"`
	ClientId         *Id       `json:"client_id,omitempty"`
	InstanceId       *Id       `json:"instance_id,omitempty"`
	HttpProxyUrl     string    `json:"http_proxy_url,omitempty"`
	HttpsProxyUrl    string    `json:"https_proxy_url,omitempty"`
	SocksProxyUrl    string    `json:"socks_proxy_url,omitempty"`
	// ApiBaseUrl and ApiPort address the proxy's device api
	ApiBaseUrl string `json:"api_base_url,omitempty"`
	ProxyHost  string `json:"proxy_host,omitempty"`
	Block      string `json:"block,omitempty"`
	// the wire name is `socks_proxy_port` (an earlier tag, `sock_proxy_port`,
	// never matched the server)
	SocksProxyPort int    `json:"socks_proxy_port,omitempty"`
	HttpProxyPort  int    `json:"http_proxy_port,omitempty"`
	HttpsProxyPort int    `json:"https_proxy_port,omitempty"`
	ApiPort        int    `json:"api_port,omitempty"`
	AuthToken      string `json:"auth_token,omitempty"`
	// WgConfig is the WireGuard leg, nil when the plan does not include it
	WgConfig *WgConfig `json:"wg_config,omitempty"`
	// OpenVpnProfile is the OpenVPN leg of a proxy created with
	// ProxyConfig.EnableOpenVpn, its profile with every field; nil otherwise.
	// Only this answer holds it: save it now.
	OpenVpnProfile *OpenVpnProfile `json:"openvpn_profile,omitempty"`
	// Exit is the proxy's current exit when it was created with
	// ProxyConfig.UniqueExit, nil otherwise
	Exit *ProxyExit `json:"exit,omitempty"`

	HttpProxyAuth  *ProxyAuthResult `json:"http_proxy_auth"`
	SocksProxyAuth *ProxyAuthResult `json:"socks_proxy_auth"`
}

type ProxyAuthResult struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
