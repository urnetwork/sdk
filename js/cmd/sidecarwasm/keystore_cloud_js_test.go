//go:build js && wasm && sidecar_page

// This browser's keys for the machines in the person's own cloud, in Node under test/sidecarwasm_harness.mjs.

package main

import (
	"crypto"
	"crypto/ecdsa"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"sync"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A machine's key is made once, says so where there is none, signs what Go's own verifiers take, and goes for good.
func TestPageCloudKeyOfAMachine(t *testing.T) {
	keys := newPageCloudKeys(testIndexedDb(t))
	stackId, other := sidecar.NewId(), sidecar.NewId()
	if _, err := keys.CloudSigner(stackId, false); !errors.Is(err, sidecar.ErrCloudKeyAbsent) {
		t.Fatalf("a key that nobody made: %v", err)
	}
	signer, err := keys.CloudSigner(stackId, true)
	if err != nil {
		t.Fatal(err)
	}
	for name, create := range map[string]bool{"read": false, "asked to make it again": true} {
		again, err := keys.CloudSigner(stackId, create)
		if err != nil || !signer.Public().(*ecdsa.PublicKey).Equal(again.Public()) {
			t.Fatalf("%s: another key, %v", name, err)
		}
	}
	if second, err := keys.CloudSigner(other, true); err != nil || signer.Public().(*ecdsa.PublicKey).Equal(second.Public()) {
		t.Fatalf("two machines have one key: %v", err)
	}

	message := []byte("what a cloud asks to be signed")
	signature, err := crypto.SignMessage(signer, cryptorand.Reader, message, crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(message)
	if !ecdsa.VerifyASN1(signer.Public().(*ecdsa.PublicKey), digest[:], signature) {
		t.Fatal("the signature doesn't verify")
	}
	if _, err := signer.Sign(cryptorand.Reader, digest[:], crypto.SHA256); err == nil {
		t.Error("a digest was signed")
	}
	if _, err := crypto.SignMessage(signer, cryptorand.Reader, message, crypto.SHA384); err == nil {
		t.Error("another hash was taken")
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{OrganizationalUnit: []string{"stack"}}, NotBefore: time.Now().Add(-time.Minute),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(cryptorand.Reader, template, template, signer.Public(), signer)
	if err != nil {
		t.Fatal(err)
	}
	if certificate, err := x509.ParseCertificate(der); err != nil || certificate.CheckSignatureFrom(certificate) != nil {
		t.Fatalf("the machine's certificate doesn't hold: %v", err)
	}

	for range 2 {
		if err := keys.DeleteCloudSigner(stackId); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := keys.CloudSigner(stackId, false); !errors.Is(err, sidecar.ErrCloudKeyAbsent) {
		t.Fatalf("a dropped key: %v", err)
	}
	if _, err := keys.CloudSigner(other, false); err != nil {
		t.Fatalf("the other machine's key went with it: %v", err)
	}
}

// No script gets the key's bytes, and nothing but such a key is taken for one.
func TestPageCloudKeyNeverLeaves(t *testing.T) {
	control := testFakeIndexedDb(t)
	database := testIndexedDb(t)
	keys := newPageCloudKeys(database)
	stackId := sidecar.NewId()
	if _, err := keys.CloudSigner(stackId, true); err != nil {
		t.Fatal(err)
	}
	pair := control.Call("raw", testIndexedDbName(t), indexedDbKeysStore, pageCloudKeyName(stackId))
	subtle, _ := webCryptoSubtle()
	for _, format := range []string{"pkcs8", "jwk"} {
		if _, err := awaitPromise(subtle.Call("exportKey", format, pair.Get("private"))); err == nil {
			t.Errorf("the key was exported as %s", format)
		}
	}
	// one that could be exported, and a record that is no key
	exportable, err := awaitPromise(subtle.Call("generateKey", map[string]any{"name": "ECDSA", "namedCurve": "P-256"}, true, []any{"sign", "verify"}))
	if err != nil {
		t.Fatal(err)
	}
	for name, record := range map[string]js.Value{
		"an exportable key": js.ValueOf(map[string]any{"private": exportable.Get("privateKey"), "public": exportable.Get("publicKey")}),
		"no key":            js.ValueOf(map[string]any{"private": "text", "public": "text"}),
		"half a pair":       js.ValueOf(map[string]any{"public": pair.Get("public")}),
	} {
		if err := database.put(indexedDbKeysStore, pageCloudKeyName(stackId), record); err != nil {
			t.Fatal(err)
		}
		for _, create := range []bool{false, true} {
			if signer, err := keys.CloudSigner(stackId, create); err == nil || errors.Is(err, sidecar.ErrCloudKeyAbsent) || signer != nil {
				t.Errorf("%s was taken: %v", name, err)
			}
		}
	}
}

// Two tabs that begin one machine at the same moment have one key for it.
func TestPageCloudKeyIsMadeOnce(t *testing.T) {
	database := testIndexedDb(t)
	stackId := sidecar.NewId()
	signers := make([]crypto.Signer, 8)
	var made sync.WaitGroup
	for i := range signers {
		made.Go(func() {
			signer, err := newPageCloudKeys(database).CloudSigner(stackId, true)
			if err != nil {
				t.Error(err)
				return
			}
			signers[i] = signer
		})
	}
	made.Wait()
	for _, signer := range signers[1:] {
		if signer == nil || signers[0] == nil || !signers[0].Public().(*ecdsa.PublicKey).Equal(signer.Public()) {
			t.Fatal("two keys for one machine")
		}
	}
}

// Each of the programs beside this one ends its own streams alone.
func TestPageProgramsEndByName(t *testing.T) {
	programs := &pageSideProgramSet{ends: map[string]func(){}}
	before := js.Global().Get(pageProgramEndFunctionName)
	t.Cleanup(func() { js.Global().Set(pageProgramEndFunctionName, before) })
	ended := map[string]int{}
	for _, name := range []string{pageStoreProgramName, pageCloudProgramName} {
		programs.whenEnded(name, func() { ended[name] += 1 })
	}
	end := js.Global().Get(pageProgramEndFunctionName)
	end.Invoke(pageCloudProgramName)
	end.Invoke("tuning")
	if ended[pageCloudProgramName] != 1 || ended[pageStoreProgramName] != 0 {
		t.Fatalf("ended: %v", ended)
	}
}

// The sign-in's answer comes by worker.js's function, once, and not after the wait ended.
func TestPageCloudReturn(t *testing.T) {
	before := js.Global().Get(pageCloudReturnFunctionName)
	t.Cleanup(func() { js.Global().Set(pageCloudReturnFunctionName, before) })
	js.Global().Delete(pageCloudReturnFunctionName)
	if pageCloudReturn() != nil {
		t.Fatal("a way back where the Worker has none")
	}
	var asked string
	var received js.Value
	stops := 0
	stop := js.FuncOf(func(js.Value, []js.Value) any { stops += 1; return nil })
	wait := js.FuncOf(func(_ js.Value, args []js.Value) any {
		asked, received = args[0].String(), args[1]
		return stop
	})
	t.Cleanup(func() { stop.Release(); wait.Release() })
	js.Global().Set(pageCloudReturnFunctionName, wait)
	answers := []string{}
	end := pageCloudReturn()("the key", func(address string) { answers = append(answers, address) })
	received.Invoke("https://sidecar.example/v1/cloud-return#state=the%20key")
	received.Invoke(js.Null())
	end()
	end()
	if asked != "the key" || len(answers) != 1 || answers[0] != "https://sidecar.example/v1/cloud-return#state=the%20key" || stops != 1 {
		t.Fatalf("asked for %q, answers %v, %d stops", asked, answers, stops)
	}
}
