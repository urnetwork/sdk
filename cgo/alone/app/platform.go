//go:build sidecar_alone

package main

// platform.go -- what the phone or computer supplies, and nothing else: a key store, and a chip that holds presence keys and
// asks the person each time. Both keep what they hold in the app's folder, so it is there after a restart.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/urnetwork/sdk"
)

// A folder of small files by any name, each written whole or not at all.
type vault struct {
	directory string
}

func newVault(directory string) (*vault, error) {
	return &vault{directory: directory}, os.MkdirAll(directory, 0o700)
}

func (self *vault) path(name string) string {
	return filepath.Join(self.directory, hex.EncodeToString([]byte(name)))
}

func (self *vault) put(name string, value []byte) error {
	file, err := os.CreateTemp(self.directory, "new-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(value)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), self.path(name))
}

// See sdk.SidecarKeyStore: the Keychain's and Android's Keystore's place.
type keyStore struct {
	*vault
}

func newKeyStore(directory string) (*keyStore, error) {
	vault, err := newVault(directory)
	return &keyStore{vault: vault}, err
}

func (self *keyStore) PutSecret(name string, valueBase64 string) int32 {
	if err := self.put(name, []byte(valueBase64)); err != nil {
		return sdk.SidecarKeyStoreFailed
	}
	return sdk.SidecarKeyStoreOk
}

func (self *keyStore) GetSecret(name string) *sdk.SidecarSecret {
	value, err := os.ReadFile(self.path(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &sdk.SidecarSecret{Status: sdk.SidecarSecretAbsent}
	case err != nil:
		return &sdk.SidecarSecret{Status: sdk.SidecarSecretFailed}
	}
	return &sdk.SidecarSecret{Status: sdk.SidecarSecretPresent, ValueBase64: string(value)}
}

func (self *keyStore) DeleteSecret(name string) int32 {
	if err := os.Remove(self.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sdk.SidecarKeyStoreFailed
	}
	return sdk.SidecarKeyStoreOk
}

// See sdk.SidecarForwardKeyStore: files of its own under a key of Android's Keystore (AndroidForwardKeyStore.kt).
type forwardKeys struct {
	*vault
}

func newForwardKeys(directory string) (*forwardKeys, error) {
	vault, err := newVault(directory)
	return &forwardKeys{vault: vault}, err
}

func (self *forwardKeys) PutSecret(name string, valueBase64 string) int32 {
	if err := self.put(name, []byte(valueBase64)); err != nil {
		return sdk.SidecarForwardKeyStoreFailed
	}
	return sdk.SidecarForwardKeyStoreOk
}

func (self *forwardKeys) GetSecret(name string) *sdk.SidecarForwardSecret {
	value, err := os.ReadFile(self.path(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &sdk.SidecarForwardSecret{Status: sdk.SidecarForwardSecretAbsent}
	case err != nil:
		return &sdk.SidecarForwardSecret{Status: sdk.SidecarForwardSecretFailed}
	}
	return &sdk.SidecarForwardSecret{Status: sdk.SidecarForwardSecretPresent, ValueBase64: string(value)}
}

func (self *forwardKeys) DeleteSecret(name string) int32 {
	if err := os.Remove(self.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sdk.SidecarForwardKeyStoreFailed
	}
	return sdk.SidecarForwardKeyStoreOk
}

// See sdk.LocalStateSealer: the Mac's Keychain, which holds the key that seals the app's own sign-in.
type sealer struct {
	*vault
}

func (self *sealer) PutSealKey(name string, keyBase64 string) int32 {
	if err := self.put("seal "+name, []byte(keyBase64)); err != nil {
		return sdk.LocalStateSealerFailed
	}
	return sdk.LocalStateSealerOk
}

func (self *sealer) GetSealKey(name string) *sdk.LocalStateSealKey {
	value, err := os.ReadFile(self.path("seal " + name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &sdk.LocalStateSealKey{Status: sdk.LocalStateSealKeyAbsent}
	case err != nil:
		return &sdk.LocalStateSealKey{Status: sdk.LocalStateSealKeyFailed}
	}
	return &sdk.LocalStateSealKey{Status: sdk.LocalStateSealKeyPresent, KeyBase64: string(value)}
}

func (self *sealer) DeleteSealKey(name string) int32 {
	if err := os.Remove(self.path("seal " + name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sdk.LocalStateSealerFailed
	}
	return sdk.LocalStateSealerOk
}

// See sdk.SidecarPresenceKeyHost and sdk.SidecarPersonUnlock: the Secure Enclave's and the StrongBox's place.
type presenceKeys struct {
	*vault
	ask func(kind string, act string, subject string) bool
}

func newPresenceKeys(directory string, ask func(kind string, act string, subject string) bool) (*presenceKeys, error) {
	vault, err := newVault(directory)
	return &presenceKeys{vault: vault, ask: ask}, err
}

func (self *presenceKeys) PresenceKeyReady() string { return sdk.SidecarPresenceKeyOk }

func (self *presenceKeys) CreatePresenceKey(name string) *sdk.SidecarPresenceKeyAnswer {
	failed := sdk.NewSidecarPresenceKeyAnswer(sdk.SidecarPresenceKeyFailed, nil)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return failed
	}
	encoded, err := x509.MarshalECPrivateKey(key)
	if err != nil || self.put(name, encoded) != nil {
		return failed
	}
	public, err := key.PublicKey.ECDH()
	if err != nil {
		return failed
	}
	return sdk.NewSidecarPresenceKeyAnswer(sdk.SidecarPresenceKeyOk, public.Bytes())
}

func (self *presenceKeys) FindPresenceKey(name string) string {
	_, statusId := self.key(name)
	return statusId
}

func (self *presenceKeys) key(name string) (*ecdsa.PrivateKey, string) {
	encoded, err := os.ReadFile(self.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, sdk.SidecarPresenceKeyLost
	}
	if err != nil {
		return nil, sdk.SidecarPresenceKeyFailed
	}
	key, err := x509.ParseECPrivateKey(encoded)
	if err != nil {
		return nil, sdk.SidecarPresenceKeyFailed
	}
	return key, sdk.SidecarPresenceKeyOk
}

func (self *presenceKeys) SignWithPresenceKey(name string, actId string, subjectId string, message []byte) *sdk.SidecarPresenceKeyAnswer {
	return sdk.NewSidecarPresenceKeyAnswer(self.sign(name, actId, subjectId, message))
}

// Signs message where the key is there and the person says yes.
func (self *presenceKeys) sign(name string, act string, subject string, message []byte) (string, []byte) {
	key, statusId := self.key(name)
	if key == nil {
		return statusId, nil
	}
	if !self.ask("presence", act, subject) {
		return sdk.SidecarPresenceKeyRefused, nil
	}
	digest := sha256.Sum256(message)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return sdk.SidecarPresenceKeyFailed, nil
	}
	return sdk.SidecarPresenceKeyOk, signature
}

func (self *presenceKeys) RemovePresenceKey(name string) {
	os.Remove(self.path(name))
}

// A prompt that stands until the person answers it.
type prompt struct{}

func (self prompt) Cancel() {}

func (self *presenceKeys) Ask(words string, answer *sdk.SidecarPersonUnlockAnswer) sdk.SidecarPersonUnlockPrompt {
	go func() {
		if self.ask("unlock", words, "") {
			answer.Unlocked()
		} else {
			answer.NotUnlocked(0)
		}
	}()
	return prompt{}
}

func (self *presenceKeys) AskKey(name string, message []byte, words string, answer *sdk.SidecarPersonUnlockAnswer) sdk.SidecarPersonUnlockPrompt {
	go func() {
		if statusId, signature := self.sign(name, words, "", message); statusId == sdk.SidecarPresenceKeyOk {
			answer.Signed(signature)
		} else {
			answer.NotSigned(statusId)
		}
	}()
	return prompt{}
}

// What automatic approvals run on, a library in the app's bundle: here beside the program, from ../check.
// apple SidecarSafetyCheck.swift, android SidecarSafetyCheck.kt.
func openSafetyCheck() (sdk.SidecarSafetyClassifierHost, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return sdk.NewSidecarSafetyChecker(filepath.Join(filepath.Dir(program), "libonnxruntime.so"), 0)
}

// The memory of a person's phone or Mac.
const deviceMemoryByteCount = 8 * 1024 * mib

// The library of the engine for models of the device, which lies in the app's bundle: here beside the program, from ../engine.
// apple SidecarLocalEngine.swift, android SidecarLocalEngine.kt, whose own process for the engine is a part of the platform.
func openLocalEngine() (sdk.SidecarLocalInferenceHost, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return sdk.NewSidecarLocalEngine(filepath.Join(filepath.Dir(program), "liblitert-lm.so"), deviceMemoryByteCount)
}
