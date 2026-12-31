package idtext

// The places that may read an id's text by hand, by file and function or
// variable, each with why. None of them reads what an app or a person gives as an
// id.
var idTextAllowlist = map[string]string{
	"acquisition.go:networkAcquisitionUuidPattern":                "drops a campaign word that looks like an id; reads none",
	"crash_reports.go:crashReportBinaryUuid":                      "a build's id from a compiler, kept in the upper case that symbol files use",
	"diagnostics_redact.go:redactUUIDPattern":                     "hides ids in a report's text; reads none",
	"dns_presets.go:newBuiltInDnsPresetCatalog":                   "a DNS service's own name for a device, no id of ours",
	"local_state_client_startup.go:selectStartupClientJwt":        "our own state file, whose instance is written in the one text",
	"local_state_kept_purchases.go:valid":                         "names of our own files: another spelling is not a file we wrote, and none leaves the folder",
	"peer_client_key_pin_store.go:load":                           "keys of a map that we stored: a second spelling would pin a second key",
	"peer_client_key_pin_store_bounded.go:decodeWithLock":         "keys of a map that we stored: a second spelling would pin a second key",
	"plan_account.go:planAccountGuestNamePattern":                 "a guest network's name, with and without the dashes; reads no id",
	"sidecar_harness_management.go:bindManagedAgent":              "the daemon's own text of an agent, under which its view is kept",
	"sidecar_harness_management.go:openPermitted":                 "the daemon's own text of a view that it opened",
	"sidecar_session_thread_event.go:sidecarThreadRefusalPattern": "a sentence that our own core wrote",
}
