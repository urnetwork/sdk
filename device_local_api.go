//go:build !sidecar_page

package sdk

import (
	"context"
	"fmt"

	"github.com/urnetwork/connect"
)

// Encrypted peer verification remains enforced while its public-key reads
// use the same local authority as credential refresh and provider discovery.
func applyLocalDeviceApiKeyFetchers(settings *connect.ClientSettings, local localDeviceApi, apiUrl string) {
	if local == nil || settings.EncryptionSettings == nil {
		return
	}
	encryption := *settings.EncryptionSettings
	encryption.NewPeerClientPublicKeyFetcher = func(peerId connect.Id) func(context.Context) ([]byte, error) {
		return func(ctx context.Context) ([]byte, error) {
			result, err := connect.HttpGetWithRawFunction(ctx, local.Get, fmt.Sprintf("%s/key/%s", apiUrl, peerId), "", &connect.GetClientKeyResult{}, connect.NewNoopApiCallback[*connect.GetClientKeyResult]())
			if err != nil {
				return nil, err
			}
			return result.PublicKey, nil
		}
	}
	encryption.NewPeerClientKeyHistoryFetcher = func(peerId connect.Id) func(context.Context) ([][]byte, error) {
		return func(ctx context.Context) ([][]byte, error) {
			// this build's connect verifies registration v2, so it asks for it
			// (connect DESIGNNOTES3 §11)
			result, err := connect.HttpGetWithRawFunction(ctx, local.Get, fmt.Sprintf("%s/key/%s/history?%s", apiUrl, peerId, connect.ClientKeyHistoryRegistrationV2Query), "", &connect.GetClientKeyHistoryResult{}, connect.NewNoopApiCallback[*connect.GetClientKeyHistoryResult]())
			if err != nil {
				return nil, err
			}
			return result.History, nil
		}
	}
	// the whole answer through the same local authority, in place of the
	// default one, which reads the api directly: with the post-quantum
	// attestation of the head when the settings' policy is PQ-on (G6)
	policy := encryption.PlatformAuthPolicy
	encryption.NewPeerClientKeyHistoryResultFetcher = func(peerId connect.Id) func(context.Context) (*connect.GetClientKeyHistoryResult, error) {
		return func(ctx context.Context) (*connect.GetClientKeyHistoryResult, error) {
			url := fmt.Sprintf("%s/key/%s/history?%s", apiUrl, peerId, connect.ClientKeyHistoryRegistrationV2Query)
			if query := policy.SignatureRequestQuery(connect.PlatformSignatureCheckKeyHistory); query != "" {
				url += "&" + query
			}
			return connect.HttpGetWithRawFunction(ctx, local.Get, url, "", &connect.GetClientKeyHistoryResult{}, connect.NewNoopApiCallback[*connect.GetClientKeyHistoryResult]())
		}
	}
	// the post-quantum identity listing reads the same route through the same
	// local authority (connect/PQ-IDENTITY.md)
	encryption.NewPeerClientKeyListingFetcher = func(peerId connect.Id) func(context.Context) (*connect.PeerClientKeyListing, error) {
		return func(ctx context.Context) (*connect.PeerClientKeyListing, error) {
			result, err := connect.HttpGetWithRawFunction(ctx, local.Get, fmt.Sprintf("%s/key/%s", apiUrl, peerId), "", &connect.GetClientKeyResult{}, connect.NewNoopApiCallback[*connect.GetClientKeyResult]())
			if err != nil {
				// an availability failure, never "no key"
				return nil, err
			}
			return connect.NewPeerClientKeyListing(result)
		}
	}
	settings.EncryptionSettings = &encryption
}
