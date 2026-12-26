//go:build !js && !ios && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

package sdk

import (
	"context"
	"errors"
	"go/build"
	"net/http"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Only an app of a Mac with a class that stays up opens its computer's names and links. A phone doesn't, nor does an app
// beside a daemon, and nobody does before the class is known. The build says whether it is a Mac's, and only a Mac's
// build says yes.
func TestOnlyAMacsAppOpensToOthers(t *testing.T) {
	classes := defaultSidecarHostClassSettings()
	for _, over := range []struct {
		here      bool
		hostClass *sidecarHostClass
		want      bool
	}{
		{true, classes.Desktop, true},
		{true, classes.Ios, false},
		{true, classes.Android, false},
		{true, nil, false},
		{false, classes.Desktop, false},
		{false, classes.Ios, false},
		{false, nil, false},
	} {
		if got := sidecarOpensToOthers(over.here, over.hostClass); got != over.want {
			t.Errorf("%+v: %v", over, got)
		}
	}
	for _, leg := range []struct {
		goos string
		tags []string
		mac  bool
	}{
		{"darwin", []string{"sdk_mobile_bind"}, true},
		{"darwin", nil, true},
		{"ios", []string{"sdk_mobile_bind", "macos"}, true},
		{"ios", []string{"sdk_mobile_bind"}, false},
		{"android", []string{"sdk_mobile_bind"}, false},
		{"windows", nil, false},
		{"linux", nil, false},
	} {
		context := build.Default
		context.GOOS, context.BuildTags = leg.goos, leg.tags
		for file, want := range map[string]bool{"sidecar_names_here_mac.go": leg.mac, "sidecar_names_here_other.go": !leg.mac} {
			if in, err := context.MatchFile(".", file); err != nil || in != want {
				t.Errorf("%s %v: %s in the build %v, %v", leg.goos, leg.tags, file, in, err)
			}
		}
	}
}

// The core of a Mac's app, once it is enrolled: it answers for the names of its own computer, has none and opens none by
// itself, files nothing while it can't see its computer's ports, reads no reserved names before the network's config is
// verified, and answers no more once the Sidecar closed, as at a sign-out.
func TestAnAppsOwnCoreGivesNames(t *testing.T) {
	world := newTestSidecarWorld(t)
	childClientId := sidecar.NewId()
	coreUrl := newTestTlsCoreServer(t, childClientId.String())
	child := testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 0)
	ctx, deviceApi := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			return http.StatusOK, map[string]any{"by_client_jwt": child, "client_id": childClientId.String(), "admin_refused": true, "strict_exp": true}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": child}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	}))
	deviceApi.SetByJwt(dpopTestClientToken(t))
	settings := DefaultSidecarSettings()
	settings.HostClass = SidecarHostClassDesktop
	settings.Components.Add(SidecarComponentEvs)
	local := world.openWith(t, settings, &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl, settings.EvsUrl, settings.GkmUrl, settings.PlatformUrl = coreUrl, coreUrl, coreUrl, "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	if _, err := local.enrollWithDeviceApi(ctx, deviceApi); err != nil {
		t.Fatal(err)
	}
	core := local.Core()
	source := newSidecarPublishNameOwn(core)
	names := func() (*sidecar.TlsNames, error) {
		answer := &sidecar.TlsNames{}
		return answer, source.ask(t.Context(), sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, answer)
	}
	if _, err := names(); !errors.Is(err, sidecar.ErrTlsComponentAbsent) || sidecarPublishNameActErrorId(err) != SidecarPublishNameErrorNotReached {
		t.Fatalf("before its component: %v", err)
	}

	args, err := core.TlsComponentArgs()
	if err != nil {
		t.Fatal(err)
	}
	if args.Publish != nil {
		t.Fatal("CONTROL FAILED: the core gives names by itself")
	}
	giveSidecarNames(ctx, core, args)
	component, err := sidecar.NewTlsComponent(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.AddComponent(component); err != nil {
		t.Fatal(err)
	}
	if answer, err := names(); err != nil || len(answer.Names) != 0 || len(core.TlsPublishedHosts()) != 0 {
		t.Fatalf("%+v, %v, open %v", answer, err, core.TlsPublishedHosts())
	}
	if reserved, err := args.Publish.ClientNames(); err == nil {
		t.Fatalf("the names of an unverified network: %v", reserved)
	}
	published := &sidecar.TlsNamePublished{}
	params := &sidecar.TlsNamePublishParams{Port: 3000, Name: "demo", Audience: sidecar.TlsPublishAudienceMembers, ExpiresMs: 3600000}
	if err := source.ask(t.Context(), sidecar.TlsMethodNamePublish, func(network string) any { return params }, published); !errors.Is(err, sidecar.ErrListenersUnbound) || published.Name != nil {
		t.Fatalf("filed for a port that it can't see: %+v, %v", published, err)
	}
	if answer, err := names(); err != nil || len(answer.Names) != 0 {
		t.Fatalf("%+v, %v", answer, err)
	}

	// the links of shared programs, once and until the close
	if core.ServesProgramShares() {
		t.Fatal("CONTROL FAILED: the core serves by itself")
	}
	serveSidecarShares(ctx, core, defaultSidecarHostClassSettings().Ios)
	if core.ServesProgramShares() {
		t.Fatal("a phone's class serves")
	}
	if _, err := core.ServeProgramShares(ctx); err != nil || !core.ServesProgramShares() {
		t.Fatalf("%v, serves %v", err, core.ServesProgramShares())
	}
	if _, err := core.ServeProgramShares(ctx); err == nil {
		t.Fatal("it serves twice")
	}
	if err := local.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if core.ServesProgramShares() || len(core.TlsPublishedHosts()) != 0 {
		t.Fatal("something is open after the Sidecar closed")
	}
	if _, err := names(); err == nil {
		t.Fatal("the closed Sidecar answers for names")
	}
}
