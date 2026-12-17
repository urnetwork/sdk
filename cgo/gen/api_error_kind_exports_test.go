package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The sdk's error classifier crosses the c abi with an error parameter that
// takes an error's text back (cgo errors.go): the header declares the error
// as a const char*, the export resolves the text to the Go error the abi
// handed out (goError), every callback hands its error out through cError,
// which keeps it for that, never as its bare text, and the c++ wrapper takes
// the optional error a callback was handed. The checked-in files are a fresh
// run's (TestGeneratedArtifactsMatchCurrentSDKSurface).
func TestApiErrorKindForTakesTheErrorTheAbiHandedOut(t *testing.T) {
	header := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.h")
	for _, declaration := range []string{
		"char* urnet_api_error_kind_for(const char* err_param);",
		"int64_t urnet_api_error_retry_after_millis_for(const char* err_param);",
	} {
		if !strings.Contains(header, declaration) {
			t.Errorf("urnetwork_sdk.h does not declare %s", declaration)
		}
	}

	exports := testingGeneratedFile(t, "..", "exports_gen.go")
	for _, call := range []string{
		"sdk.ApiErrorKindFor(goError(errParam))",
		"sdk.ApiErrorRetryAfterMillisFor(goError(errParam))",
	} {
		if !strings.Contains(exports, call) {
			t.Errorf("exports_gen.go does not call %s", call)
		}
	}
	if bare := regexp.MustCompile(`cString\(\w+\.Error\(\)\)`).FindAllString(exports, -1); len(bare) != 0 {
		t.Errorf("%d callbacks hand out an error as its bare text, which an error parameter cannot resolve, as %s", len(bare), bare[0])
	}
	if !regexp.MustCompile(`\w+_ = cError\(\w+\)`).MatchString(exports) {
		t.Error("no callback hands out its error through cError")
	}

	wrapper := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.hpp")
	if !strings.Contains(wrapper, "std::string apiErrorKindFor(const std::optional<std::string>& err_param)") {
		t.Error("urnetwork_sdk.hpp does not take a callback's optional error in apiErrorKindFor")
	}
	if !strings.Contains(wrapper, "urnet_api_error_kind_for(err_param ? err_param->c_str() : nullptr)") {
		t.Error("urnetwork_sdk.hpp does not pass no error as NULL")
	}
}

// The rest of the surface the apps code against (API-FOR-APPS.md): the
// re-check helpers with their results and callbacks, the pending sign-up's
// query, the redeem classification's kind, and every new constant, in the c
// header and the c++ wrapper.
func TestRecheckHelpersAndErrorKindConstantsCrossTheCAbi(t *testing.T) {
	header := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.h")
	wrapper := testingGeneratedFile(t, "..", "include", "urnetwork_sdk.hpp")
	for _, declaration := range []string{
		"void urnet_api_auth_email_change_and_recheck(uint64_t self, const char* args_json, urnet_auth_email_change_recheck_cb callback_result, void* callback_user_data);",
		"void urnet_api_auth_email_change_confirm_and_recheck(uint64_t self, const char* args_json, const char* new_email, urnet_auth_email_change_confirm_recheck_cb callback_result, void* callback_user_data);",
		"void urnet_api_sn_wallet_disconnect_and_recheck(uint64_t self, const char* code, urnet_sn_wallet_disconnect_recheck_cb callback_result, void* callback_user_data);",
		"char* urnet_api_pending_sign_up(uint64_t self, bool seedphrase);",
		"char* urnet_default_sign_up_resume_settings(void);",
		"typedef void (*urnet_auth_email_change_recheck_cb)(void* user_data, const char* result_json, const char* err_param);",
		"typedef void (*urnet_auth_email_change_confirm_recheck_cb)(void* user_data, const char* result_json, const char* err_param);",
		"typedef void (*urnet_sn_wallet_disconnect_recheck_cb)(void* user_data, const char* result_json, const char* err_param);",
	} {
		if !strings.Contains(header, declaration) {
			t.Errorf("urnetwork_sdk.h does not declare %s", declaration)
		}
	}
	constants := map[string]string{
		"API_ERROR_KIND_OUTCOME_UNKNOWN":              "outcome_unknown",
		"API_ERROR_KIND_IN_PROGRESS":                  "in_progress",
		"API_ERROR_KIND_NOT_SENT":                     "not_sent",
		"API_ERROR_KIND_RETRY_SHORTLY":                "retry_shortly",
		"API_ERROR_KIND_FAILED":                       "failed",
		"RECHECK_OUTCOME_DONE":                        "done",
		"RECHECK_OUTCOME_NOT_DONE":                    "not_done",
		"RECHECK_OUTCOME_UNKNOWN":                     "outcome_unknown",
		"SN_ERROR_CODE_OUTCOME_UNKNOWN":               "outcome_unknown",
		"SN_ERROR_CODE_IN_PROGRESS":                   "in_progress",
		"SN_ERROR_CODE_NOT_SENT":                      "not_sent",
		"SN_ERROR_CODE_RETRY_SHORTLY":                 "retry_shortly",
		"PRODUCT_UPDATES_EMAIL_ERROR_OUTCOME_UNKNOWN": "outcome_unknown",
		"PRODUCT_UPDATES_EMAIL_ERROR_NOT_SENT":        "not_sent",
		"PRODUCT_UPDATES_EMAIL_ERROR_RETRY_SHORTLY":   "retry_shortly",
	}
	for name, value := range constants {
		if define := fmt.Sprintf("#define URNET_%s %q\n", name, value); !strings.Contains(header, define) {
			t.Errorf("urnetwork_sdk.h does not define %s", strings.TrimSpace(define))
		}
	}
	for _, name := range []string{
		"ApiErrorKindOutcomeUnknown", "ApiErrorKindInProgress", "ApiErrorKindNotSent", "ApiErrorKindRetryShortly", "ApiErrorKindFailed",
		"RecheckOutcomeDone", "RecheckOutcomeNotDone", "RecheckOutcomeUnknown",
		"SnErrorCodeOutcomeUnknown", "SnErrorCodeInProgress", "SnErrorCodeNotSent", "SnErrorCodeRetryShortly",
		"ProductUpdatesEmailErrorOutcomeUnknown", "ProductUpdatesEmailErrorNotSent", "ProductUpdatesEmailErrorRetryShortly",
	} {
		if !strings.Contains(wrapper, "inline constexpr const char* "+name+" = ") {
			t.Errorf("urnetwork_sdk.hpp does not define %s", name)
		}
	}
	for _, method := range []string{
		"void authEmailChangeAndRecheck(",
		"void authEmailChangeConfirmAndRecheck(",
		"void snWalletDisconnectAndRecheck(",
		"std::optional<PendingSignUp> pendingSignUp(bool seedphrase) const;",
	} {
		if !strings.Contains(wrapper, method) {
			t.Errorf("urnetwork_sdk.hpp's Api has no %s", method)
		}
	}
	for name, fields := range map[string][]string{
		"PendingSignUp":        {"seedphrase", "remaining_millis", "start_time_millis", "product_updates_opt_out", "referral_code", "has_balance_code", "user_auth", "network_name"},
		"SignUpResumeSettings": {"resume_timeout_millis"},
	} {
		body := regexp.MustCompile(`(?s)\nstruct ` + name + ` \{\n(.*?)\n\};\n`).FindStringSubmatch(wrapper)
		if body == nil {
			t.Errorf("urnetwork_sdk.hpp has no struct %s", name)
			continue
		}
		for _, field := range fields {
			if !regexp.MustCompile(`\b` + field + `\b`).MatchString(body[1]) {
				t.Errorf("struct %s has no %s", name, field)
			}
		}
	}
	for _, name := range []string{"AuthEmailChangeRecheck", "AuthEmailChangeConfirmRecheck", "SnWalletDisconnectRecheck", "BalanceCodeRedeemClassification"} {
		body := regexp.MustCompile(`(?s)\nstruct ` + name + ` \{\n(.*?)\n\};\n`).FindStringSubmatch(wrapper)
		if body == nil {
			t.Errorf("urnetwork_sdk.hpp has no struct %s", name)
			continue
		}
		fields := []string{"error_kind", "retry_after_millis"}
		if name != "BalanceCodeRedeemClassification" {
			fields = append(fields, "outcome", "result")
		}
		for _, field := range fields {
			if !regexp.MustCompile(`\b` + field + `\b`).MatchString(body[1]) {
				t.Errorf("struct %s has no %s", name, field)
			}
		}
	}
}
