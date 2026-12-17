package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// The client settings every window client of this device is built from, read
// through the real destination factory.
func testingWindowClientSettings(t *testing.T, settings *DeviceLocalSettings) *connect.ClientSettings {
	t.Helper()
	settings.AllowProvider = false
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, false)
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH1})
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	device.stateLock.Lock()
	generator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if generator == nil {
		t.Fatal("the real destination factory built no generator")
	}
	return generator.NewClientSettings()
}

// Root cause: a discovery window builds a new client with a new key for every
// candidate, and each key it published became a permanent signed registration,
// whether or not the candidate ever got a contract. A hosted window client has
// no reader of its key: encryption is off, so it signs no certificate or
// identity proof, and it has no close-report domain, so it signs no original
// close report. A host that opts in keeps every window client's key local, and
// connect still gives the client a key manager.
func TestWindowClientsKeepTheirKeysLocalWhenTheHostOptsIn(t *testing.T) {
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.HostedIncompatible = true
	settings.KeepWindowClientKeysLocal = true
	client := testingWindowClientSettings(t, settings)
	if !client.SkipClientKeyPublication {
		t.Error("a window client of a device that opted in publishes a key nothing reads")
	}
	// the skip is valid only for a key with no reader
	if client.EncryptionSettings.Mode != connect.EncryptionModeOff || client.ClientKeyRegistrationRequired ||
		client.ContractManagerSettings.CloseReportDomainHash != ([32]byte{}) {
		t.Error("a window client that skips publication has a reader of its key")
	}
	// a connect that refused these settings would leave the client without a
	// key manager
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	built := connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), client)
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer closeCancel()
		if err := built.CloseAndWait(closeCtx); err != nil {
			t.Error(err)
		}
	}()
	if built.ClientKeyManager() == nil {
		t.Fatal("connect built a window client without a key manager")
	}
}

// Only a host that opts in keeps its window clients' keys local. Apps and every
// other host keep publishing, and a default setting never opts a host in.
func TestWindowClientsPublishTheirKeysWithoutTheOptIn(t *testing.T) {
	for name, settings := range map[string]*DeviceLocalSettings{
		"default":    DefaultDeviceLocalSettings(),
		"low memory": DefaultLowMemoryDeviceLocalSettings(),
		"android":    defaultDeviceLocalSettingsForPlatform("android"),
		"ios":        defaultDeviceLocalSettingsForPlatform("ios"),
		"windows":    defaultDeviceLocalSettingsForPlatform("windows"),
		"linux":      defaultDeviceLocalSettingsForPlatform("linux"),
		"darwin":     defaultDeviceLocalSettingsForPlatform("darwin"),
	} {
		if settings.KeepWindowClientKeysLocal {
			t.Errorf("%s: the default settings keep window client keys local", name)
		}
		if testingWindowClientSettings(t, settings).SkipClientKeyPublication {
			t.Errorf("%s: a window client of a device that did not opt in keeps its key local", name)
		}
	}
}

// The opt-in reaches window clients only. A provider's key has readers, so a
// device's provider client publishes it whatever the host chose for its windows.
//
// The provider client's out-of-band control is the platform api, so connect
// sends its key there, where the response is the registration's outcome, and
// the key reads published only once the api accepted it; the platform
// acknowledges an in-band control when it queues it, before the registration
// runs. This api holds each registration until the test has read the key
// unpublished, then accepts it.
func TestProviderClientPublishesWhenTheHostKeepsWindowKeysLocal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	type registration struct {
		publicKeys [][]byte
		accept     chan struct{}
	}
	// the public keys of the ClientKey controls one control request carries
	controlClientKeys := func(r *http.Request) ([][]byte, error) {
		var args connect.ConnectControlArgs
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			return nil, err
		}
		packBytes, err := base64.StdEncoding.DecodeString(args.Pack)
		if err != nil {
			return nil, err
		}
		var pack protocol.Pack
		if err := connect.ProtoUnmarshal(packBytes, &pack); err != nil {
			return nil, err
		}
		publicKeys := [][]byte{}
		for _, frame := range pack.Frames {
			if frame.GetMessageType() != protocol.MessageType_TransferClientKey {
				continue
			}
			message, err := connect.FromFrame(frame)
			if err != nil {
				return nil, err
			}
			if clientKey, ok := message.(*protocol.ClientKey); ok {
				publicKeys = append(publicKeys, bytes.Clone(clientKey.PublicKey))
			}
		}
		return publicKeys, nil
	}
	registrations := make(chan registration)
	stop := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/hello" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/connect/control" {
			http.NotFound(w, r)
			return
		}
		publicKeys, err := controlClientKeys(r)
		if err != nil {
			t.Errorf("decode the control request: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if 0 < len(publicKeys) {
			accept := make(chan struct{})
			select {
			case registrations <- registration{publicKeys: publicKeys, accept: accept}:
			case <-r.Context().Done():
				return
			case <-stop:
				return
			}
			select {
			case <-accept:
			case <-r.Context().Done():
				return
			case <-stop:
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"pack":"","error":null}`))
	}))
	t.Cleanup(api.Close)
	// runs before the api closes, which waits for every held request
	t.Cleanup(func() { close(stop) })
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.KeepWindowClientKeysLocal = true
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpaceWithApiUrl(t, api.URL), settings, false)
	if device.provider == nil {
		t.Fatal("the device built no provider")
	}
	client := device.provider.Client()
	publicKey := client.ClientKeyManager().PublicKey()
	for registered := false; !registered; {
		var held registration
		select {
		case held = <-registrations:
		case <-ctx.Done():
			t.Fatal("the provider client of a device that opted in never sent its key to the api")
		}
		registered = slices.ContainsFunc(held.publicKeys, func(key []byte) bool {
			return bytes.Equal(key, publicKey)
		})
		if registered && device.GetProviderClientKeyPublished() {
			t.Fatal("the provider's key reads published before the api accepted it")
		}
		close(held.accept)
	}
	if err := client.ClientKeyManager().WaitForPublication(ctx); err != nil {
		t.Fatal("the provider's key the api accepted never read published:", err)
	}
	if !device.GetProviderClientKeyPublished() {
		t.Fatal("the device does not read its provider's accepted key published")
	}
}
