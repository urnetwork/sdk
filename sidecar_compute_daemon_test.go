//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's compute wire against ur daemon's own (the root's compute_daemon.go, which builds on desktop legs
// alone, as this file does): the method names are the daemon's, every params Compute() sends decodes whole into the
// daemon's params, which it reads strictly, and the refusal reply is the daemon's shape.

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's, and each params decodes into the daemon's with no field left over.
func TestComputeControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodComputeBalance:       sidecar.DaemonMethodComputeBalance,
		sidecarControlMethodComputeTiers:         sidecar.DaemonMethodComputeTiers,
		sidecarControlMethodComputeInvoice:       sidecar.DaemonMethodComputeInvoice,
		sidecarControlMethodComputePaygo:         sidecar.DaemonMethodComputePaygo,
		sidecarControlMethodComputeReserve:       sidecar.DaemonMethodComputeReserve,
		sidecarControlMethodComputeNotNow:        sidecar.DaemonMethodComputeNotNow,
		sidecarControlMethodComputeCheckout:      sidecar.DaemonMethodComputeCheckout,
		sidecarControlMethodComputeRedeem:        sidecar.DaemonMethodComputeRedeem,
		sidecarControlMethodComputeRequest:       sidecar.DaemonMethodComputeRequest,
		sidecarControlMethodComputeCharges:       sidecar.DaemonMethodComputeCharges,
		sidecarControlMethodComputeStatement:     sidecar.DaemonMethodComputeStatement,
		sidecarControlMethodComputeSpend:         sidecar.DaemonMethodComputeSpend,
		sidecarControlMethodComputeStatement:     sidecar.DaemonMethodComputeStatement,
		sidecarControlMethodComputeBudgetRaise:   sidecar.DaemonMethodComputeBudgetRaise,
		sidecarControlMethodComputeTerms:         sidecar.DaemonMethodComputeTerms,
		sidecarControlMethodComputeTermsAccept:   sidecar.DaemonMethodComputeTermsAccept,
		sidecarControlMethodComputeOverruns:      sidecar.DaemonMethodComputeOverruns,
		sidecarControlMethodComputeMismatches:    sidecar.DaemonMethodComputeMismatches,
		sidecarControlMethodComputeAnswerOverrun: sidecar.DaemonMethodComputeAnswerOverrun,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	// Confirm redemptions, plan requests, reserve changes and provider decisions.
	confirms := map[string]bool{}
	for _, method := range sidecar.DaemonComputeMethods(nil) {
		confirms[method.Name] = method.Confirm
	}
	for _, method := range sidecar.DaemonComputeTermsMethods(nil) {
		confirms[method.Name] = method.Confirm
		if !method.Network {
			t.Errorf("the daemon's compute terms method %s is not network-scoped", method.Name)
		}
	}
	if confirms[sidecarControlMethodComputeTerms] || !confirms[sidecarControlMethodComputeTermsAccept] {
		t.Error("only the terms write should require confirmation")
	}
	if confirms[sidecarControlMethodComputeMismatches] || confirms[sidecarControlMethodComputeOverruns] || !confirms[sidecarControlMethodComputeAnswerOverrun] || !confirms[sidecarControlMethodComputeRedeem] || !confirms[sidecarControlMethodComputeRequest] || confirms[sidecarControlMethodComputeBudgetRaise] {
		t.Errorf("the daemon's Confirm methods are %v", confirms)
	}

	strict := func(label string, params any, into any) {
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s's params %s do not decode as the daemon's: %v", label, data, err)
		}
	}
	strict("balance", &sidecarControlComputeParams{Network: "n"}, &sidecar.DaemonComputeParams{})
	strict("terms", &sidecarControlComputeParams{Network: "n"}, &sidecar.DaemonComputeParams{})
	strict("mismatches", &sidecarControlComputeParams{Network: "n"}, &sidecar.DaemonComputeParams{})
	acceptTerms := &sidecar.DaemonComputeTermsAcceptParams{}
	strict("terms.accept", &sidecarControlComputeTermsAcceptParams{Network: "n", Version: 2}, acceptTerms)
	if acceptTerms.Network != "n" || acceptTerms.Version != 2 {
		t.Errorf("the daemon reads the acceptance %+v", acceptTerms)
	}
	invoice := &sidecar.DaemonComputeInvoiceParams{}
	strict("invoice", &sidecarControlComputeInvoice{Network: "n", Usd: 10, Asset: "btc"}, invoice)
	redeem := &sidecar.DaemonComputeRedeemParams{}
	strict("redeem", &sidecarControlComputeRedeemParams{Network: "n", Code: "TESTCODE0001"}, redeem)
	charges := &sidecar.DaemonComputeChargesParams{}
	strict("charges", &sidecarControlComputeChargesParams{Network: "n", Cursor: "c"}, charges)
	statement := &sidecar.DaemonComputeStatementParams{}
	strict("statement", &sidecarControlComputeStatementParams{Network: "n", Month: "2026-12"}, statement)
	if statement.Month != "2026-12" || statement.Network != "n" || confirms[sidecarControlMethodComputeStatement] {
		t.Errorf("the daemon reads the statement %+v, a read that asks for no confirmation", statement)
	}
	spend := &sidecar.DaemonComputeSpendParams{}
	strict("spend", &sidecarControlComputeSpendParams{Network: "n", By: "agent"}, spend)
	if invoice.Asset != "btc" || invoice.Usd != 10 || redeem.Code != "TESTCODE0001" || charges.Cursor != "c" || spend.By != "agent" || spend.Network != "n" {
		t.Errorf("the daemon reads %+v %+v %+v %+v", invoice, redeem, charges, spend)
	}
	statement := &sidecar.DaemonComputeStatementParams{}
	strict("statement", &sidecarControlComputeStatementParams{Network: "n", Month: "2026-12", Lots: true}, statement)
	if statement.Network != "n" || statement.Month != "2026-12" || !statement.Lots {
		t.Errorf("the daemon reads the credits' request %+v", statement)
	}
	checkout := &sidecar.DaemonComputeCheckoutParams{}
	strict("checkout", &struct {
		Network string `json:"network,omitempty"`
		*sidecar.ComputeCheckoutArgs
	}{Network: "n", ComputeCheckoutArgs: &sidecar.ComputeCheckoutArgs{Credits: 25}}, checkout)
	if checkout.Credits != 25 {
		t.Errorf("the daemon reads the checkout %+v", checkout)
	}
	reserve := &sidecar.DaemonComputeReserveParams{}
	strict("reserve", &sidecarControlComputeReserve{Network: "n", EnclaveId: sidecar.NewId(), On: true}, reserve)
	if reserve.On == nil || !*reserve.On || reserve.Network != "n" || !confirms[sidecarControlMethodComputeReserve] {
		t.Fatal("the enclave reservation lost its confirmation")
	}
	request := &sidecar.DaemonComputeRequestParams{}
	strict("request", &sidecarControlComputeRequest{Network: "n", Action: "model"}, request)
	if request.Action != "model" || request.Network != "n" {
		t.Fatal("the request lost its action")
	}
	raise := &sidecar.DaemonComputeBudgetRaiseParams{}
	strict("budget.raise", &struct {
		Network string `json:"network,omitempty"`
		*sidecar.ComputeBudgetRaiseArgs
	}{Network: "n", ComputeBudgetRaiseArgs: &sidecar.ComputeBudgetRaiseArgs{Period: "month", AmountNanoUsd: 2, CurrentNanoUsd: 1}}, raise)
	if raise.Period != "month" {
		t.Errorf("the daemon reads the raise %+v", raise)
	}

	// the refusal reply is the daemon's shape
	own, _ := json.Marshal(&sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "code_ended", RetryAfterMs: 3}})
	daemon, _ := json.Marshal(&sidecar.DaemonComputeRefusalReply{Refusal: &sidecar.DaemonComputeRefusal{Code: "code_ended", RetryAfterMs: 3}})
	if !bytes.Equal(own, daemon) {
		t.Errorf("the sdk's refusal %s is not the daemon's %s", own, daemon)
	}
}
