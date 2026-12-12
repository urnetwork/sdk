//go:build (js && wasm && sidecar_page) || (sidecar_tls_group_chrome && (darwin || linux) && !ios && !android)

package main

// The fake apis' urls in a page, which leg_page_chrome_test.go names in the program's environment for
// TestPageWorkerReadsTheGroupInAPage (leg_page_js_test.go): each answers with the group the browser's own TLS
// negotiated with it.
const (
	testPageTlsGroupPageCurrentEnv = "SIDECAR_TLS_GROUP_PAGE_CURRENT"
	testPageTlsGroupPageOlderEnv   = "SIDECAR_TLS_GROUP_PAGE_OLDER"
	testPageTlsGroupPageHiddenEnv  = "SIDECAR_TLS_GROUP_PAGE_HIDDEN"
)
