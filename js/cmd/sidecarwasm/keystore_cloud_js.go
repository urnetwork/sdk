//go:build js && wasm && sidecar_page

// This browser's keys for the machines in the person's own cloud, one P-256 key for each (sidecar's cloud_key.go;
// D-ENC-21). WebCrypto makes the key with extractable false, and IndexedDB keeps the CryptoKey object itself, in the keys
// store of the person's own database beside the root key (keystore_webcrypto.go): its bytes never exist in Go or in
// script, and it goes with that database, as when the person removes this browser.
//
// WebCrypto hashes what it signs, so the key signs whole messages and no digest (crypto.MessageSigner), which is all that
// a certificate, TLS and AWS's signature need.
//
// Only a database that answers and holds no such key makes a new one or says that there is none. Every call waits on the
// browser, so none may run inside a js.FuncOf callback (async_js.go). Safe for concurrent use from goroutines.

package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

const (
	pageCloudKeyPrefix = "cloud_key/"
	// r and s, one after the other, as WebCrypto answers a signature
	pageCloudSignatureByteCount = 64
)

var (
	errPageCloudKey       = errors.New("this browser's key for the machine doesn't answer")
	errPageCloudKeyDigest = errors.New("this browser's key signs a message, not its digest")
)

// See sidecar.CloudSigningKeyStore.
type pageCloudKeys struct {
	database *indexedDb
	// one call at a time, so a machine's key is made once
	operationLock sync.Mutex
}

func newPageCloudKeys(database *indexedDb) *pageCloudKeys {
	return &pageCloudKeys{database: database}
}

// Turns a panic, which syscall/js raises for a thrown exception, into an error.
func pageCloudKeyGuard(err *error) {
	if recovered := recover(); recovered != nil {
		*err = errPageCloudKey
	}
}

func pageCloudKeyName(stackId sidecar.Id) string {
	return pageCloudKeyPrefix + hex.EncodeToString(stackId[:])
}

func (self *pageCloudKeys) CloudSigner(stackId sidecar.Id, create bool) (signer crypto.Signer, err error) {
	defer pageCloudKeyGuard(&err)
	self.operationLock.Lock()
	defer self.operationLock.Unlock()
	pair, err := self.database.get(indexedDbKeysStore, pageCloudKeyName(stackId))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	if !pair.IsUndefined() {
		return newPageCloudSigner(pair)
	}
	if !create {
		return nil, sidecar.ErrCloudKeyAbsent
	}
	subtle, ok := webCryptoSubtle()
	if !ok {
		return nil, errPageCloudKey
	}
	made, err := awaitPromise(subtle.Call("generateKey", map[string]any{"name": "ECDSA", "namedCurve": "P-256"}, false, []any{"sign", "verify"}))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	pair = js.ValueOf(map[string]any{"private": made.Get("privateKey"), "public": made.Get("publicKey")})
	own, err := newPageCloudSigner(pair)
	if err != nil {
		return nil, err
	}
	added, err := self.database.add(indexedDbKeysStore, pageCloudKeyName(stackId), pair)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	if !added {
		// another tab's Worker made it first: that one is the machine's
		if pair, err = self.database.get(indexedDbKeysStore, pageCloudKeyName(stackId)); err != nil || pair.IsUndefined() {
			return nil, errPageCloudKey
		}
		return newPageCloudSigner(pair)
	}
	return own, nil
}

func (self *pageCloudKeys) DeleteCloudSigner(stackId sidecar.Id) (err error) {
	defer pageCloudKeyGuard(&err)
	self.operationLock.Lock()
	defer self.operationLock.Unlock()
	if err := self.database.delete(indexedDbKeysStore, pageCloudKeyName(stackId)); err != nil {
		return fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	return nil
}

// A key that this browser has and won't give away.
type pageCloudSigner struct {
	private js.Value
	public  *ecdsa.PublicKey
}

// The signer of a stored pair, refused where it isn't one that CloudSigner made. A refusal answers no signer at all, which
// a nil *pageCloudSigner in the interface would be.
func newPageCloudSigner(pair js.Value) (crypto.Signer, error) {
	if pair.Type() != js.TypeObject {
		return nil, errPageCloudKey
	}
	private, public := pair.Get("private"), pair.Get("public")
	cryptoKey := js.Global().Get("CryptoKey")
	for _, key := range []js.Value{private, public} {
		if key.Type() != js.TypeObject || cryptoKey.Type() != js.TypeFunction || !key.InstanceOf(cryptoKey) ||
			key.Get("algorithm").Get("name").String() != "ECDSA" || key.Get("algorithm").Get("namedCurve").String() != "P-256" {
			return nil, errPageCloudKey
		}
	}
	if private.Get("type").String() != "private" || private.Get("extractable").Bool() || !private.Get("usages").Call("includes", "sign").Bool() {
		return nil, errPageCloudKey
	}
	subtle, ok := webCryptoSubtle()
	if !ok {
		return nil, errPageCloudKey
	}
	exported, err := awaitPromise(subtle.Call("exportKey", "raw", public))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	point, ok := bytesFromJs(exported)
	if !ok {
		return nil, errPageCloudKey
	}
	publicKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil {
		return nil, errPageCloudKey
	}
	return &pageCloudSigner{private: private, public: publicKey}, nil
}

func (self *pageCloudSigner) Public() crypto.PublicKey {
	return self.public
}

func (self *pageCloudSigner) Sign(_ io.Reader, _ []byte, _ crypto.SignerOpts) ([]byte, error) {
	return nil, errPageCloudKeyDigest
}

// See crypto.MessageSigner.
func (self *pageCloudSigner) SignMessage(_ io.Reader, message []byte, options crypto.SignerOpts) (signature []byte, err error) {
	defer pageCloudKeyGuard(&err)
	if options == nil || options.HashFunc() != crypto.SHA256 {
		return nil, errPageCloudKeyDigest
	}
	subtle, ok := webCryptoSubtle()
	if !ok {
		return nil, errPageCloudKey
	}
	answer, err := awaitPromise(subtle.Call("sign", map[string]any{"name": "ECDSA", "hash": "SHA-256"}, self.private, bytesToJs(message)))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPageCloudKey, err)
	}
	raw, ok := bytesFromJs(answer)
	if !ok || len(raw) != pageCloudSignatureByteCount {
		return nil, errPageCloudKey
	}
	half := pageCloudSignatureByteCount / 2
	return asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(raw[:half]), new(big.Int).SetBytes(raw[half:])})
}
