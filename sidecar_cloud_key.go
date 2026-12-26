//go:build !ios_extension && (!js || sidecar_page)

// A cloud stack's key in the app's hardware (D-SDK-39; DESIGN-COMPUTE §11.3, D-ENC-21; STORAGE-814 T73): the twin the
// apps implement of the root's CloudSigningKeyStore (cloud_key.go), gomobile-safe, and its adapter, which the local
// wizard's keyring takes in place of a software key in the network's core keychain namespace. The adapter fails closed:
// a key that is not P-256 PKIX, a signature that does not verify under it, a digest that is not SHA-256's or nothing
// where the host was asked to make a key are refused, so a wrong host can never leave the wizard signing with something
// the stack's CA does not name. The remote backend's daemon keeps its own keys (cli/cloud_key_darwin.go), so the host is
// the local backend's alone, and the C ABI skips it: desktops keep each stack's key in ur daemon's keychain.

package sdk

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The key host answered a key that is not P-256, a signature that does not verify, or nothing where it made one.
var errSidecarCloudKeyHost = errors.New("cloud setup: the key host answered no usable P-256 key or signature")

// What an app keeps a stack's key in where the device has a hardware signer: the Secure Enclave on Apple, StrongBox or
// the platform keystore on Android. The key is made inside it and never leaves it, and the person's presence is not
// asked for each use, as the kept credential signs in the background (the root's CloudSigningKeyStore).
type SidecarCloudKeyHost interface {
	// The stack's P-256 public key, PKIX DER: made inside the hardware when create is set and none exists; empty, with
	// no error, where none exists and create is not set.
	CloudPublicKey(stackId string, create bool) ([]byte, error)
	// The stack key's ECDSA signature over a SHA-256 digest, ASN.1 DER.
	CloudSign(stackId string, digest []byte) ([]byte, error)
	// Drops the stack's key. Nothing there is not an error.
	CloudDeleteKey(stackId string) error
}

// Sets the app's hardware key host, nil for none: the local wizard is made again over it at its next use, so a
// sign-in begun before keeps the key store it began with. The remote backend's daemon keeps its own keys.
func (self *SidecarCloudSetup) SetCloudKeyHost(host SidecarCloudKeyHost) {
	trace(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.keyHost = host
		self.wizard = nil
	})
}

// The app's key host as the root's CloudSigningKeyStore, failing closed on anything but a P-256 key and a signature
// that verifies under it.
type sidecarCloudKeyStore struct {
	host SidecarCloudKeyHost
}

// See sidecar.CloudSigningKeyStore.
func (self *sidecarCloudKeyStore) CloudSigner(stackId sidecar.Id, create bool) (crypto.Signer, error) {
	der, err := self.host.CloudPublicKey(stackId.String(), create)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSidecarCloudKeyHost, err)
	}
	if len(der) == 0 {
		if create {
			return nil, errSidecarCloudKeyHost
		}
		return nil, sidecar.ErrCloudKeyAbsent
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, errSidecarCloudKeyHost
	}
	public, ok := parsed.(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, errSidecarCloudKeyHost
	}
	return &sidecarCloudHostSigner{host: self.host, stackId: stackId, public: public}, nil
}

// See sidecar.CloudSigningKeyStore.
func (self *sidecarCloudKeyStore) DeleteCloudSigner(stackId sidecar.Id) error {
	return self.host.CloudDeleteKey(stackId.String())
}

// One stack's key in the app's hardware.
type sidecarCloudHostSigner struct {
	host    SidecarCloudKeyHost
	stackId sidecar.Id
	public  *ecdsa.PublicKey
}

// The key's public half, as the host answered it.
func (self *sidecarCloudHostSigner) Public() crypto.PublicKey {
	return self.public
}

// The host's signature over a SHA-256 digest, verified under the public half before it is used.
func (self *sidecarCloudHostSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts == nil || opts.HashFunc() != crypto.SHA256 || len(digest) != crypto.SHA256.Size() {
		return nil, errSidecarCloudKeyHost
	}
	signature, err := self.host.CloudSign(self.stackId.String(), slices.Clone(digest))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSidecarCloudKeyHost, err)
	}
	if !ecdsa.VerifyASN1(self.public, digest, signature) {
		return nil, errSidecarCloudKeyHost
	}
	return signature, nil
}
