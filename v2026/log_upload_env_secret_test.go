package sdk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A network space's EnvSecret is a path segment of its service urls, so an
// error that quotes one (Post "https://api.../<secret>/auth/login": ...)
// carried the secret into the device's log, and into an upload of it. The
// upload writes <env-secret> in its place.
func TestUploadLogsMaskTheSpacesEnvSecret(t *testing.T) {
	restoreTestingLogDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	envSecret := "syntheticEnvSecret0123456789"
	key := NetworkSpaceKey{HostName: "test", EnvName: "test"}
	values := NetworkSpaceValues{Bundled: true, EnvSecret: envSecret}
	storagePath := t.TempDir()
	networkSpace := newNetworkSpace(ctx, key, values, storagePath)
	defer func() {
		cancel()
		if networkSpace.asyncLocalState != nil {
			_ = networkSpace.asyncLocalState.CloseAndWait(context.Background())
		}
	}()
	apiUrl := ServiceUrl(&key, &values, "https", "api")
	if !strings.Contains(apiUrl, envSecret) {
		t.Fatalf("the space's api url %q does not carry its EnvSecret", apiUrl)
	}

	root := t.TempDir()
	appName := "urnetwork.synthetic-host.synthetic_user.log.INFO.20261208-120000.101"
	content := "I1208 12:00:00.000000 1 api.go:10] [api]auth err = Post \"" + apiUrl + "/auth/login\": dial tcp: connection refused\n"
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), appName, content, time.Now().Add(-time.Hour))
	if err := SetLogDirForProcess(root, "app"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}

	zipPath, err := zipUploadLogs(uploadLogsMaxByteCount, nil, connect.DefaultLogger())
	if err != nil {
		t.Fatalf("zipUploadLogs = %v", err)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	found := false
	for entryName, entry := range readTestingZip(t, zipBytes) {
		if strings.Contains(entry, envSecret) {
			t.Errorf("the upload's %q carries the space's EnvSecret: %q", entryName, entry)
		}
		if strings.Contains(entry, "/<env-secret>/auth/login") {
			found = true
		}
	}
	if !found {
		t.Error("the upload has no <env-secret> where the url's secret was")
	}
}

// A space built with explicit service urls (NetworkSpaceValues.ApiUrl and
// PlatformUrl, or NewNetworkSpaceWithUrls) carries its EnvSecret in them as
// its caller wrote it, in the path or the query, and has no EnvSecret of its
// own to register. Its urls' secrets went into an upload as written; every
// path segment and query value of an explicit url is masked now, through
// either constructor.
func TestUploadLogsMaskTheSecretsOfExplicitUrls(t *testing.T) {
	restoreTestingLogDir(t)

	for _, c := range []struct {
		name     string
		suffix   string
		newSpace func(ctx context.Context, apiUrl string, platformUrl string) *NetworkSpace
	}{
		{
			name:   "values",
			suffix: "V",
			newSpace: func(ctx context.Context, apiUrl string, platformUrl string) *NetworkSpace {
				key := NetworkSpaceKey{HostName: "test", EnvName: "test"}
				values := NetworkSpaceValues{Bundled: true, ApiUrl: apiUrl, PlatformUrl: platformUrl}
				return newNetworkSpace(ctx, key, values, t.TempDir())
			},
		},
		{
			name:   "urls",
			suffix: "U",
			newSpace: func(ctx context.Context, apiUrl string, platformUrl string) *NetworkSpace {
				return NewNetworkSpaceWithUrls(ctx, apiUrl, platformUrl, testOfflineClientStrategySettings())
			},
		},
	} {
		// distinct for each constructor: a secret stays registered for the
		// process's life, so one case cannot pass on what another registered
		secrets := []string{
			"syntheticApiPathSecret01" + c.suffix,
			"syntheticApiQuerySecret01" + c.suffix,
			"syntheticPlatformPathSecret01" + c.suffix,
			"syntheticPlatformQuerySecret01" + c.suffix,
		}
		apiUrl := "https://api.synthetic-explicit.example/" + secrets[0] + "?env_secret=" + secrets[1]
		platformUrl := "wss://connect.synthetic-explicit.example/" + secrets[2] + "?env_secret=" + secrets[3]

		ctx, cancel := context.WithCancel(context.Background())
		networkSpace := c.newSpace(ctx, apiUrl, platformUrl)

		root := t.TempDir()
		appName := "urnetwork.synthetic-host.synthetic_user.log.INFO.20261208-120000.101"
		content := "I1208 12:00:00.000000 1 api.go:10] [api]auth err = Post \"" + apiUrl + "/auth/login\": dial tcp: connection refused\n" +
			"I1208 12:00:00.000000 1 transport.go:10] [c]connect err = dial \"" + platformUrl + "\": bad handshake\n"
		writeTestingUploadLogFile(t, filepath.Join(root, "app"), appName, content, time.Now().Add(-time.Hour))
		if err := SetLogDirForProcess(root, "app"); err != nil {
			t.Fatalf("%s: SetLogDirForProcess: %v", c.name, err)
		}
		zipPath, err := zipUploadLogs(uploadLogsMaxByteCount, nil, connect.DefaultLogger())
		networkSpace.Close()
		cancel()
		if err != nil {
			t.Fatalf("%s: zipUploadLogs = %v", c.name, err)
		}
		zipBytes, err := os.ReadFile(zipPath)
		if err != nil {
			t.Fatalf("%s: ReadFile: %v", c.name, err)
		}
		found := false
		for entryName, entry := range readTestingZip(t, zipBytes) {
			for _, secret := range secrets {
				if strings.Contains(entry, secret) {
					t.Errorf("%s: the upload's %q carries the explicit url's secret %q: %q", c.name, entryName, secret, entry)
				}
			}
			if strings.Contains(entry, "/<env-secret>?env_secret=<env-secret>") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: the upload has no <env-secret> where the urls' secrets were", c.name)
		}
	}
}
