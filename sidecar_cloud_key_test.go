//go:build !ios_extension && !js

package sdk

// The app's hardware key host behind the root's CloudSigningKeyStore (sidecar_cloud_key.go): a P-256 key the host made
// signs through the root's keyring and verifies under its public half, and every other answer of the host is refused.

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A key host over software keys, which a test bends: the curve it makes, the bytes it answers, the key it signs with.
type testCloudKeyHost struct {
	stateLock sync.Mutex
	keys      map[string]*ecdsa.PrivateKey
	// the curve a new key is made on
	curve elliptic.Curve
	// answered in place of the public key's DER where set
	publicDer []byte
	// signs with this key in place of the stack's where set
	signWith *ecdsa.PrivateKey
	// answered by every call where set
	err error
	// the digests the host was asked to sign
	signed  [][]byte
	deleted []string
}

func newTestCloudKeyHost() *testCloudKeyHost {
	return &testCloudKeyHost{keys: map[string]*ecdsa.PrivateKey{}, curve: elliptic.P256()}
}

func (self *testCloudKeyHost) CloudPublicKey(stackId string, create bool) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	if self.publicDer != nil {
		return self.publicDer, nil
	}
	key := self.keys[stackId]
	if key == nil {
		if !create {
			return nil, nil
		}
		made, err := ecdsa.GenerateKey(self.curve, cryptorand.Reader)
		if err != nil {
			return nil, err
		}
		self.keys[stackId], key = made, made
	}
	return x509.MarshalPKIXPublicKey(&key.PublicKey)
}

func (self *testCloudKeyHost) CloudSign(stackId string, digest []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	self.signed = append(self.signed, digest)
	key := self.keys[stackId]
	if self.signWith != nil {
		key = self.signWith
	}
	if key == nil {
		return nil, errors.New("no such key")
	}
	return ecdsa.SignASN1(cryptorand.Reader, key, digest)
}

func (self *testCloudKeyHost) CloudDeleteKey(stackId string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deleted = append(self.deleted, stackId)
	delete(self.keys, stackId)
	return nil
}

// Secrets in memory, the network's core keychain namespace a keyring keeps its CA certificate in.
type testCloudSecrets struct {
	stateLock sync.Mutex
	values    map[string][]byte
}

func newTestCloudSecrets() *testCloudSecrets {
	return &testCloudSecrets{values: map[string][]byte{}}
}

func (self *testCloudSecrets) Get(name string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	value, ok := self.values[name]
	if !ok {
		return nil, sidecar.ErrSidecarStoreAbsent
	}
	return append([]byte{}, value...), nil
}

func (self *testCloudSecrets) Put(name string, value []byte) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.values[name] = append([]byte{}, value...)
	return nil
}

func (self *testCloudSecrets) Delete(name string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.values, name)
	return nil
}

func (self *testCloudSecrets) List(prefix string) ([]string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	names := []string{}
	for name := range self.values {
		if len(prefix) <= len(name) && name[:len(prefix)] == prefix {
			names = append(names, name)
		}
	}
	return names, nil
}

// The host's key signs through the root's keyring, its signature verifying under the public half the host answered;
// a key on another curve, bytes that are no key, nothing where a key was to be made, a signature by another key, a
// digest of another hash and a host's error are each refused, and a stack the host holds no key for is
// ErrCloudKeyAbsent. Delete reaches the host.
func TestSidecarCloudKeyHostAdapterFailsClosed(t *testing.T) {
	host := newTestCloudKeyHost()
	store := &sidecarCloudKeyStore{host: host}
	keyring, err := sidecar.NewCloudKeyring(&sidecar.CloudKeyringArgs{Secrets: newTestCloudSecrets(), Hardware: store, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	stackId := sidecar.NewId()

	// a stack the host holds no key for, and none asked for
	if _, err := keyring.Signer(stackId, false); !errors.Is(err, sidecar.ErrCloudKeyAbsent) {
		t.Fatalf("no key and none asked for: %v", err)
	}
	// made in the host, signing through the keyring
	signer, err := keyring.Signer(stackId, true)
	if err != nil {
		t.Fatal(err)
	}
	public, ok := signer.Public().(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		t.Fatalf("the signer's public half: %T", signer.Public())
	}
	digest := sha256.Sum256([]byte("a synthetic certificate's to-be-signed bytes"))
	signature, err := signer.Sign(cryptorand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if !ecdsa.VerifyASN1(public, digest[:], signature) {
		t.Fatal("the host's signature does not verify")
	}
	// the root's CA is made with the host's key, its certificate under the key's public half
	identity, err := keyring.Identity(stackId, sidecar.NewId(), true)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(identity.CaCertificateDer)
	if err != nil {
		t.Fatal(err)
	}
	if caPublic, ok := certificate.PublicKey.(*ecdsa.PublicKey); !ok || !caPublic.Equal(public) {
		t.Fatalf("the CA names another key: %T", certificate.PublicKey)
	}
	if err := certificate.CheckSignatureFrom(certificate); err != nil {
		t.Fatalf("the CA's self-signature does not verify: %v", err)
	}

	// a digest of another hash, or of the wrong length
	long := sha512.Sum512([]byte("a synthetic certificate"))
	if _, err := signer.Sign(cryptorand.Reader, long[:], crypto.SHA512); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a SHA-512 digest: %v", err)
	}
	if _, err := signer.Sign(cryptorand.Reader, digest[:16], crypto.SHA256); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a short digest: %v", err)
	}
	// a signature by another key
	other, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host.signWith = other
	if _, err := signer.Sign(cryptorand.Reader, digest[:], crypto.SHA256); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a signature by another key: %v", err)
	}
	host.signWith = nil
	// a host that fails
	host.err = errors.New("the enclave is locked")
	if _, err := signer.Sign(cryptorand.Reader, digest[:], crypto.SHA256); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a host's failed sign: %v", err)
	}
	if _, err := store.CloudSigner(stackId, true); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a host's failed key read: %v", err)
	}
	host.err = nil

	// a key on another curve
	p384 := newTestCloudKeyHost()
	p384.curve = elliptic.P384()
	if _, err := (&sidecarCloudKeyStore{host: p384}).CloudSigner(sidecar.NewId(), true); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("a P-384 key: %v", err)
	}
	// bytes that are no key
	garbage := newTestCloudKeyHost()
	garbage.publicDer = []byte("not a key")
	if _, err := (&sidecarCloudKeyStore{host: garbage}).CloudSigner(sidecar.NewId(), true); !errors.Is(err, errSidecarCloudKeyHost) {
		t.Errorf("bytes that are no key: %v", err)
	}
	// nothing, where a key was to be made
	empty := newTestCloudKeyHost()
	empty.publicDer = []byte{}
	if _, err := (&sidecarCloudKeyStore{host: empty}).CloudSigner(sidecar.NewId(), true); !errors.Is(err, errSidecarCloudKeyHost) || errors.Is(err, sidecar.ErrCloudKeyAbsent) {
		t.Errorf("no key where one was made: %v", err)
	}

	// the keyring's delete reaches the host
	if err := keyring.Delete(stackId); err != nil {
		t.Fatal(err)
	}
	if len(host.deleted) != 1 || host.deleted[0] != stackId.String() {
		t.Fatalf("deleted %v", host.deleted)
	}
}

// SetCloudKeyHost makes the local wizard again at its next use, over the host, and nil takes the host away.
func TestSidecarCloudSetupKeyHostRemakesTheWizard(t *testing.T) {
	setup := newSidecarCloudSetup(&sidecarComputeArgs{}, nil)
	hardwares := []sidecar.CloudSigningKeyStore{}
	setup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
		hardwares = append(hardwares, hardware)
		return &sidecar.CloudWizard{}, nil
	}
	first, _, err := setup.backend()
	if err != nil {
		t.Fatal(err)
	}
	if again, _, _ := setup.backend(); again != first || len(hardwares) != 1 || hardwares[0] != nil {
		t.Fatalf("a second use made another wizard, or the first had a key host: %d, %v", len(hardwares), hardwares)
	}
	host := newTestCloudKeyHost()
	setup.SetCloudKeyHost(host)
	if _, _, err := setup.backend(); err != nil {
		t.Fatal(err)
	}
	if len(hardwares) != 2 {
		t.Fatalf("%d wizards made", len(hardwares))
	}
	if adapted, ok := hardwares[1].(*sidecarCloudKeyStore); !ok || adapted.host != host {
		t.Fatalf("the wizard's key store: %T", hardwares[1])
	}
	setup.SetCloudKeyHost(nil)
	if _, _, err := setup.backend(); err != nil {
		t.Fatal(err)
	}
	if len(hardwares) != 3 || hardwares[2] != nil {
		t.Fatalf("the key host taken away: %v", hardwares)
	}
}
