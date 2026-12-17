package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSubprotocolRpcInternalsStayOutsideMobileBindings(t *testing.T) {
	for _, language := range []string{"java", "objc", "go"} {
		t.Run(language, func(t *testing.T) {
			outputDirectory := t.TempDir()
			args := []string{
				"run", "golang.org/x/mobile/cmd/gobind",
				"-lang=" + language,
				"-tags=sdk_mobile_bind",
				"-outdir=" + outputDirectory,
			}
			if language == "java" {
				args = append(args, "-javapkg=com.bringyour")
			}
			args = append(args, "github.com/urnetwork/sdk")
			command := exec.Command("go", args...)
			command.Dir = "../.."
			command.Env = append(
				os.Environ(),
				"GOEXPERIMENT=greenteagc",
				"GOPROXY=off",
				"GOSUMDB=off",
				"GOWORK=off",
			)
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("generate %s bindings: %v\n%s", language, err, output)
			}
			if language == "java" {
				if err := validateMobileExports(outputDirectory); err != nil {
					t.Fatalf("validate generated Java: %v", err)
				}
			}

			forbidden := []string{
				"DeviceSubprotocolRequest",
				"DeviceSubprotocolResponse",
				"GetPeerClientKeyPinStore",
				"RemoteSubprotocol",
				// Hosted local authorities must not generate empty foreign
				// interfaces or invalid Go proxy assignments (missing Get).
				"LocalDeviceApi",
				"localDeviceApi",
				"SimProvider",
				"SimClient",
				"NewProxyDeviceWithDefaults",
				"SetupNewDeviceCallback",
				"@interface SdkProxyDevice :",
				"class ProxyDevice ",
			}
			err := filepath.WalkDir(outputDirectory, func(path string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					return nil
				}
				contents, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				for _, line := range strings.Split(string(contents), "\n") {
					// gobind names the alias type of a field it omits, so the omitted
					// local api field's note names localDeviceApi without binding it
					if strings.Contains(line, "// skipped ") && strings.HasSuffix(line, " github.com/urnetwork/sdk.localDeviceApi") {
						continue
					}
					for _, name := range forbidden {
						if strings.Contains(line, name) {
							t.Errorf("%s binding leaked Go-only implementation type %s in %s: %s", language, name, path, strings.TrimSpace(line))
						}
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The pin store is security-critical Go wiring, not an app API. Allowlisting
// its unsupported connect interface would silently omit the getter again.
func TestMobilePinStoreOmissionIsRejected(t *testing.T) {
	root := t.TempDir()
	source := "// skipped method LocalState.GetPeerClientKeyPinStore with unsupported parameter or return types\n"
	if err := os.WriteFile(filepath.Join(root, "LocalState.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err == nil {
		t.Fatal("the internal peer client key pin store was accepted as a mobile omission")
	}
}

func TestMobileLifecycleJoinOmissionsAreExplicit(t *testing.T) {
	root := t.TempDir()
	source := strings.Join([]string{
		"// skipped method Api.CloseAndWait with unsupported parameter or return types",
		"// skipped method AsyncLocalState.CloseAndWait with unsupported parameter or return types",
		"// skipped method DeviceLocal.CloseAndWait with unsupported parameter or return types",
	}, "\n")
	if err := os.WriteFile(filepath.Join(root, "Lifecycle.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("Go-only lifecycle joins were not accepted: %v", err)
	}
}

func TestMobileLifecycleJoinPolicyRejectsAdjacentApiLoss(t *testing.T) {
	root := t.TempDir()
	source := "// skipped method NetworkSpace.CloseAndWait with unsupported parameter or return types\n"
	if err := os.WriteFile(filepath.Join(root, "NetworkSpace.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	err := validateMobileExports(root)
	if err == nil {
		t.Fatal("an unreviewed lifecycle omission was accepted")
	}
	if !strings.Contains(err.Error(), "NetworkSpace.CloseAndWait") {
		t.Fatalf("unexpected omission was not identified: %v", err)
	}
}

func TestMobileLifecycleJoinPolicyDoesNotPrefixMatch(t *testing.T) {
	root := t.TempDir()
	source := "// skipped method DeviceLocal.CloseAndWaitForLeak with unsupported parameter or return types\n"
	if err := os.WriteFile(filepath.Join(root, "DeviceLocal.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err == nil {
		t.Fatal("a similarly named but unreviewed omission was accepted")
	}
}

func TestMobileApiOnlyControllerOmissionsAreExplicit(t *testing.T) {
	root := t.TempDir()
	source := strings.Join([]string{
		"// skipped constructor AccountDeletionViewController.NewAccountDeletionViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor AccountPreferencesViewController.NewAccountPreferencesViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor ClientSessionViewController.NewClientSessionViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor ClientSessionViewController.NewClientSessionViewControllerWithDevice with unsupported parameter or return types",
		"// skipped constructor DevicesViewController.NewDevicesViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor FeedbackViewController.NewFeedbackViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor LocationsViewController.NewLocationsViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor NetworkUserViewController.NewNetworkUserViewControllerWithApi with unsupported parameter or return types",
		"// skipped constructor ReferralCodeViewController.NewReferralCodeViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewAccountDeletionViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewAccountPreferencesViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewClientSessionViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewClientSessionViewControllerWithDevice with unsupported parameter or return types",
		"// skipped function NewDevicesViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewFeedbackViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewLocationsViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewNetworkUserViewControllerWithApi with unsupported parameter or return types",
		"// skipped function NewReferralCodeViewControllerWithApi with unsupported parameter or return types",
	}, "\n")
	if err := os.WriteFile(filepath.Join(root, "LocationsViewController.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("browser-only api controllers were not accepted: %v", err)
	}
}

func TestMobileApiOnlyControllerPolicyDoesNotPrefixMatch(t *testing.T) {
	root := t.TempDir()
	source := "// skipped function NewLocationsViewControllerWithApiAndLeak with unsupported parameter or return types\n"
	if err := os.WriteFile(filepath.Join(root, "Sdk.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err == nil {
		t.Fatal("a similarly named but unreviewed api omission was accepted")
	}
}

func TestMobileExportPolicyRejectsMalformedSkippedRecord(t *testing.T) {
	root := t.TempDir()
	source := "// skipped unexpectedly malformed output\n"
	if err := os.WriteFile(filepath.Join(root, "Broken.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err == nil {
		t.Fatal("a malformed skipped record was ignored")
	}
}

func TestMobileExportPolicyRejectsAnnotatedFieldSetters(t *testing.T) {
	sdkRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(sdkRoot, "hotspot"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"hotspot/settings.go": "package hotspot\n",
		"settings_android_arm64.go": `//go:build sdk_mobile_bind

package sdk

type Settings struct {
	//gomobile:noexport clients use the milliseconds setter
	Timeout int64
	GoOnly string //gomobile:noexport
	//gomobile:noexport
	*Defaults
	Public bool
}

type Defaults struct{}
type PublicSettings privateSettingsAlias`,
		"settings_wrapper.go": `package sdk

type privateSettings struct {
	//gomobile:noexport
	Inherited bool
}

type privateSettingsAlias = privateSettings`,
		"settings_native.go": `//go:build !sdk_mobile_bind

package sdk

type Settings struct {
	//gomobile:noexport on this build only
	Public bool
}`,
	} {
		if err := os.WriteFile(filepath.Join(sdkRoot, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	javaRoot := t.TempDir()
	packageDirectory := filepath.Join(javaRoot, "com", "bringyour", "sdk")
	if err := os.MkdirAll(packageDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	javaPath := filepath.Join(packageDirectory, "Settings.java")
	const declarations = `package com.bringyour.sdk;
public final class Settings {
	public native void setTimeoutMillis(long value);
	public final native void setPublic(boolean v);
`
	if err := os.WriteFile(javaPath, []byte(declarations+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	strictArgs := []string{"-check-noexport", sdkRoot, javaRoot}
	var diagnostics strings.Builder
	if status := runMobileExports(strictArgs, io.Discard, &diagnostics); status != 0 {
		t.Fatalf("accepted setter declarations were rejected: %s", diagnostics.String())
	}

	const plantedSetters = `	public final native void setTimeout(long v);
	public final native void setGoOnly(String v);
	public final native void setDefaults(Defaults v);
}
`
	if err := os.WriteFile(javaPath, []byte(declarations+plantedSetters), 0o600); err != nil {
		t.Fatal(err)
	}
	const inheritedSetter = `package com.bringyour.sdk;
public final class PublicSettings {
	public final native void setInherited(boolean v);
}
`
	if err := os.WriteFile(filepath.Join(packageDirectory, "PublicSettings.java"), []byte(inheritedSetter), 0o600); err != nil {
		t.Fatal(err)
	}
	if status := runMobileExports([]string{javaRoot}, io.Discard, &diagnostics); status != 0 {
		t.Fatalf("omission check rejected setters without a source root: %s", diagnostics.String())
	}
	if status := runMobileExports(strictArgs, io.Discard, &diagnostics); status != 1 {
		t.Fatalf("annotated setters returned status %d, want 1: %s", status, diagnostics.String())
	}
	for _, field := range []string{"sdk.Settings.Timeout", "sdk.Settings.GoOnly", "sdk.Settings.Defaults", "sdk.PublicSettings.Inherited"} {
		want := "generated setter for //gomobile:noexport field " + field
		if !strings.Contains(diagnostics.String(), want) {
			t.Errorf("expected failure %q, got %s", want, diagnostics.String())
		}
	}

	const omittedField = "// skipped field Settings.Unknown with unsupported type\n"
	if err := os.WriteFile(javaPath, []byte(declarations+omittedField+plantedSetters), 0o600); err != nil {
		t.Fatal(err)
	}
	diagnostics.Reset()
	if status := runMobileExports([]string{javaRoot}, io.Discard, &diagnostics); status != 1 ||
		!strings.HasPrefix(diagnostics.String(), "Some types could not be exported:\n") ||
		!strings.Contains(diagnostics.String(), omittedField) {
		t.Fatalf("omission check returned status %d: %s", status, diagnostics.String())
	}
}

func TestMobileExportPolicyAcceptsFlagSpellingAsLegacyDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	const directory = "-check-noexport"
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "Sdk.java"), []byte("public final class Sdk {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var diagnostics strings.Builder
	if status := runMobileExports([]string{directory}, io.Discard, &diagnostics); status != 0 {
		t.Fatalf("legacy directory returned status %d: %s", status, diagnostics.String())
	}
}

func TestMobileExportPolicyResolvesBoundImports(t *testing.T) {
	sdkRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(sdkRoot, "hotspot"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"settings.go": `package sdk

type Settings struct {
	//gomobile:noexport
	Internal bool
}`,
		"hotspot/selector.go": `package hotspot

import hostSDK "github.com/urnetwork/sdk"

type BoundDirect hostSDK.Settings
type privateForwardAlias = hostSDK.Settings`,
		"hotspot/local.go": `package hotspot

type PublicSettings privateForwardAlias
type Settings struct { Internal bool }
type LocalSettings Settings`,
		"hotspot/shadow.go": `package hotspot

import hostSDK "example.invalid/shadow/sdk"

type UnrelatedSettings hostSDK.Settings`,
	} {
		if err := os.WriteFile(filepath.Join(sdkRoot, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	javaRoot := t.TempDir()
	javaPackage := filepath.Join(javaRoot, "com", "bringyour", "hotspot")
	if err := os.MkdirAll(javaPackage, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSetter := func(typeName string) {
		t.Helper()
		java := "package com.bringyour.hotspot;\npublic final class " + typeName +
			" {\n\tpublic final native void setInternal(boolean v);\n}\n"
		if err := os.WriteFile(filepath.Join(javaPackage, typeName+".java"), []byte(java), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSetter("LocalSettings")
	writeSetter("UnrelatedSettings")

	strictArgs := []string{"-check-noexport", sdkRoot, javaRoot}
	var diagnostics strings.Builder
	if status := runMobileExports(strictArgs, io.Discard, &diagnostics); status != 0 {
		t.Fatalf("unrelated settings returned status %d: %s", status, diagnostics.String())
	}
	writeSetter("BoundDirect")
	writeSetter("PublicSettings")
	if status := runMobileExports(strictArgs, io.Discard, &diagnostics); status != 1 {
		t.Fatalf("bound SDK setters returned status %d: %s", status, diagnostics.String())
	}
	for _, name := range []string{"BoundDirect", "PublicSettings"} {
		want := "generated setter for //gomobile:noexport field hotspot." + name + ".Internal"
		if !strings.Contains(diagnostics.String(), want) {
			t.Errorf("expected %q, got %s", want, diagnostics.String())
		}
	}
	if strings.Count(diagnostics.String(), "generated setter for") != 2 {
		t.Fatalf("unexpected policy diagnostics: %s", diagnostics.String())
	}
}

// The sdk's sources for the kept-accessor tests: DeviceLocalSettings marks
// DisableLimitedWindow, which binds, IdleRefillHold, which gobind skips, and
// HostedProbe, which binds but which the base binding below leaves out so a
// test can plant its accessors. HostedSettings is defined from it.
const testingKeptAccessorSdkSource = "package sdk\n\nimport \"time\"\n\n" +
	"type DeviceLocalSettings struct {\n" +
	"\t// Off by default, as apps keep it.\n" +
	"\t//gomobile:noexport Go-only hosted window policy.\n" +
	"\tDisableLimitedWindow bool `json:\"-\"`\n" +
	"\t//gomobile:noexport Go-only hosted-device refill policy.\n" +
	"\tIdleRefillHold time.Duration `json:\"-\"`\n" +
	"\t//gomobile:noexport Go-only hosted-device probe.\n" +
	"\tHostedProbe bool `json:\"-\"`\n" +
	"\tPublic bool\n" +
	"}\n\n" +
	"type HostedSettings DeviceLocalSettings\n"

// QD-1757's exception, declared as check_android_bind_exceptions.txt declares it.
const testingKeptAccessorExceptions = "# QD-1757 keeps the mobile ABI.\n" +
	"sdk.DeviceLocalSettings.DisableLimitedWindow QD-1757\n"

// The binding's DeviceLocalSettings class as the pinned gobind generates it,
// DisableLimitedWindow's getter on line 4 and its setter on line 5.
func testingKeptAccessorJavaLines() []string {
	return []string{
		"package com.bringyour.sdk;",
		"",
		"public final class DeviceLocalSettings implements Seq.Proxy {",
		"\tpublic final native boolean getDisableLimitedWindow();",
		"\tpublic final native void setDisableLimitedWindow(boolean v);",
		"\t// skipped field DeviceLocalSettings.IdleRefillHold with unsupported type: time.Duration",
		"\tpublic final native boolean getPublic();",
		"\tpublic final native void setPublic(boolean v);",
		"}",
	}
}

// A source tree, its generated Java and the declared exceptions, each in its
// own test directory.
type testingKeptAccessorFixture struct {
	sdkRoot        string
	javaRoot       string
	javaPackage    string
	exceptionsPath string
}

// Writes sdkSource as the sdk package beside an empty hotspot package, the
// binding's DeviceLocalSettings class as javaLines, and the declaration file
// holding exceptions.
func newTestingKeptAccessorFixture(t *testing.T, sdkSource string, javaLines []string, exceptions string) *testingKeptAccessorFixture {
	t.Helper()
	fixture := &testingKeptAccessorFixture{
		sdkRoot:        t.TempDir(),
		javaRoot:       t.TempDir(),
		exceptionsPath: filepath.Join(t.TempDir(), "check_android_bind_exceptions.txt"),
	}
	fixture.javaPackage = filepath.Join(fixture.javaRoot, "com", "bringyour", "sdk")
	testingBuildNoError(t, os.Mkdir(filepath.Join(fixture.sdkRoot, "hotspot"), 0o700))
	testingBuildNoError(t, os.WriteFile(filepath.Join(fixture.sdkRoot, "hotspot", "hotspot.go"), []byte("package hotspot\n"), 0o600))
	testingBuildNoError(t, os.WriteFile(filepath.Join(fixture.sdkRoot, "device_local.go"), []byte(sdkSource), 0o600))
	testingBuildNoError(t, os.MkdirAll(fixture.javaPackage, 0o700))
	fixture.writeClass(t, "DeviceLocalSettings", javaLines)
	testingBuildNoError(t, os.WriteFile(fixture.exceptionsPath, []byte(exceptions), 0o600))
	return fixture
}

// Writes one generated class of the sdk's Java package.
func (self *testingKeptAccessorFixture) writeClass(t *testing.T, className string, lines []string) {
	t.Helper()
	path := filepath.Join(self.javaPackage, className+".java")
	testingBuildNoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
}

// Runs the strict check with the declared exceptions: its exit status, what it
// reported and what it refused.
func (self *testingKeptAccessorFixture) check(t *testing.T) (int, string, string) {
	t.Helper()
	var report, diagnostics strings.Builder
	status := runMobileExports(
		[]string{"-check-noexport", self.sdkRoot, "-noexport-exceptions", self.exceptionsPath, self.javaRoot},
		&report, &diagnostics,
	)
	return status, report.String(), diagnostics.String()
}

// QD-1757's exception passes the binding's two generated accessors of
// DisableLimitedWindow and reports them with the decision, and the same binding
// fails on the setter without the exception.
func TestMobileExportPolicyReportsAndPassesTheKeptAccessors(t *testing.T) {
	fixture := newTestingKeptAccessorFixture(t, testingKeptAccessorSdkSource, testingKeptAccessorJavaLines(), testingKeptAccessorExceptions)
	status, report, diagnostics := fixture.check(t)
	if status != 0 || diagnostics != "" {
		t.Fatalf("the kept accessors returned status %d: %s", status, diagnostics)
	}
	javaClass := filepath.Join("com", "bringyour", "sdk", "DeviceLocalSettings.java")
	for _, want := range []string{
		"exception QD-1757: sdk.DeviceLocalSettings.DisableLimitedWindow is marked //gomobile:noexport, ",
		"getter getDisableLimitedWindow (" + javaClass + ":4)",
		"setter setDisableLimitedWindow (" + javaClass + ":5)",
		"as QD-1757 decided",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q: %q", want, report)
		}
	}
	if strings.Count(report, "\n") != 1 {
		t.Errorf("want one report line, got %q", report)
	}

	var diagnosticsWithout strings.Builder
	status = runMobileExports([]string{"-check-noexport", fixture.sdkRoot, fixture.javaRoot}, io.Discard, &diagnosticsWithout)
	want := javaClass + ":5: generated setter for //gomobile:noexport field sdk.DeviceLocalSettings.DisableLimitedWindow"
	if status != 1 || !strings.Contains(diagnosticsWithout.String(), want) {
		t.Fatalf("without the exception the setter returned status %d, want 1 and %q: %s", status, want, diagnosticsWithout.String())
	}
}

// Beside the exception, a generated setter of another marked field still fails,
// as does DisableLimitedWindow's setter on a type the exception does not name,
// and the exception is still reported.
func TestMobileExportPolicyRefusesAPlantedSetterBesideTheException(t *testing.T) {
	sdkPackage := filepath.Join("com", "bringyour", "sdk")
	for _, c := range []struct {
		className string
		lines     []string
		want      string
	}{
		{
			className: "DeviceLocalSettings",
			lines: slices.Insert(testingKeptAccessorJavaLines(), 8,
				"\tpublic final native boolean getHostedProbe();",
				"\tpublic final native void setHostedProbe(boolean v);",
			),
			want: filepath.Join(sdkPackage, "DeviceLocalSettings.java") +
				":10: generated setter for //gomobile:noexport field sdk.DeviceLocalSettings.HostedProbe",
		},
		{
			className: "HostedSettings",
			lines: []string{
				"package com.bringyour.sdk;",
				"",
				"public final class HostedSettings implements Seq.Proxy {",
				"\tpublic final native boolean getDisableLimitedWindow();",
				"\tpublic final native void setDisableLimitedWindow(boolean v);",
				"}",
			},
			want: filepath.Join(sdkPackage, "HostedSettings.java") +
				":5: generated setter for //gomobile:noexport field sdk.HostedSettings.DisableLimitedWindow",
		},
	} {
		fixture := newTestingKeptAccessorFixture(t, testingKeptAccessorSdkSource, testingKeptAccessorJavaLines(), testingKeptAccessorExceptions)
		fixture.writeClass(t, c.className, c.lines)
		status, report, diagnostics := fixture.check(t)
		if status != 1 {
			t.Errorf("%s's planted setter returned status %d, want 1: %s", c.className, status, diagnostics)
		}
		if !strings.Contains(diagnostics, c.want) || strings.Count(diagnostics, "generated setter for") != 1 {
			t.Errorf("%s's planted setter: want %q alone, got %s", c.className, c.want, diagnostics)
		}
		if !strings.Contains(report, "exception QD-1757: sdk.DeviceLocalSettings.DisableLimitedWindow ") {
			t.Errorf("%s's planted setter: the exception went unreported: %q", c.className, report)
		}
	}
}

// QD-1757 keeps both accessors, so a binding that no longer generates one of
// them, or generates one twice, fails for the owner to revisit the exception.
func TestMobileExportPolicyRefusesTheExceptionWhenTheBindingLosesAnAccessor(t *testing.T) {
	base := testingKeptAccessorJavaLines()
	for _, c := range []struct {
		name  string
		lines []string
		want  string
	}{
		{
			name:  "no getter",
			lines: slices.Delete(slices.Clone(base), 3, 4),
			want:  "no longer generates its getter getDisableLimitedWindow:",
		},
		{
			name:  "no setter",
			lines: slices.Delete(slices.Clone(base), 4, 5),
			want:  "no longer generates its setter setDisableLimitedWindow:",
		},
		{
			name:  "neither",
			lines: slices.Delete(slices.Clone(base), 3, 5),
			want:  "no longer generates its getter getDisableLimitedWindow and no longer generates its setter setDisableLimitedWindow:",
		},
		{
			name:  "the setter twice",
			lines: slices.Insert(slices.Clone(base), 5, base[4]),
			want:  "generates its setter setDisableLimitedWindow 2 times",
		},
	} {
		fixture := newTestingKeptAccessorFixture(t, testingKeptAccessorSdkSource, c.lines, testingKeptAccessorExceptions)
		status, report, diagnostics := fixture.check(t)
		if status != 1 {
			t.Errorf("%s: status %d, want 1: %s", c.name, status, diagnostics)
		}
		for _, want := range []string{
			"QD-1757 keeps both generated accessors of sdk.DeviceLocalSettings.DisableLimitedWindow, and the binding " + c.want,
			"the exception needs the owner's revisit",
		} {
			if !strings.Contains(diagnostics, want) {
				t.Errorf("%s: the refusal lacks %q: %s", c.name, want, diagnostics)
			}
		}
		if strings.Contains(diagnostics, "generated setter for") {
			t.Errorf("%s: a kept setter was refused as a planted one: %s", c.name, diagnostics)
		}
		if report != "" {
			t.Errorf("%s: a lost accessor was reported as kept: %q", c.name, report)
		}
	}
}

// An exception the sources no longer back keeps nothing: its field unmarked,
// gone, or no field of the type the exception names.
func TestMobileExportPolicyRefusesAnExceptionTheSourcesNoLongerBack(t *testing.T) {
	const marker = "\t//gomobile:noexport Go-only hosted window policy.\n"
	const field = "\tDisableLimitedWindow bool `json:\"-\"`\n"
	for _, c := range []struct {
		name       string
		sdkSource  string
		exceptions string
		stale      string
	}{
		{
			name:       "unmarked",
			sdkSource:  strings.Replace(testingKeptAccessorSdkSource, marker, "", 1),
			exceptions: testingKeptAccessorExceptions,
			stale:      "sdk.DeviceLocalSettings.DisableLimitedWindow",
		},
		{
			name:       "removed",
			sdkSource:  strings.Replace(testingKeptAccessorSdkSource, marker+field, "", 1),
			exceptions: testingKeptAccessorExceptions,
			stale:      "sdk.DeviceLocalSettings.DisableLimitedWindow",
		},
		{
			name:       "another type",
			sdkSource:  testingKeptAccessorSdkSource,
			exceptions: testingKeptAccessorExceptions + "sdk.NetworkSpaceValues.DisableLimitedWindow QD-1757\n",
			stale:      "sdk.NetworkSpaceValues.DisableLimitedWindow",
		},
	} {
		if c.sdkSource == testingKeptAccessorSdkSource && c.exceptions == testingKeptAccessorExceptions {
			t.Fatalf("CONTROL FAILED: %s changes neither the sources nor the exceptions", c.name)
		}
		fixture := newTestingKeptAccessorFixture(t, c.sdkSource, testingKeptAccessorJavaLines(), c.exceptions)
		status, _, diagnostics := fixture.check(t)
		want := "QD-1757 keeps the generated accessors of " + c.stale +
			", which the sources no longer declare as a //gomobile:noexport field of a bound type: the exception needs the owner's revisit"
		if status != 1 || !strings.Contains(diagnostics, want) {
			t.Errorf("%s: status %d, want 1 and %q: %s", c.name, status, want, diagnostics)
		}
	}
}

// The declaration file holds exceptions alone: any other line, a field
// declared twice, or no file at all refuses the run before it reads the Java.
func TestMobileExportPolicyRefusesMalformedExceptionDeclarations(t *testing.T) {
	for _, exceptions := range []string{
		"sdk.DeviceLocalSettings.DisableLimitedWindow\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow QD-1757 kept\n",
		"DeviceLocalSettings.DisableLimitedWindow QD-1757\n",
		"com.bringyour.sdk.DeviceLocalSettings.DisableLimitedWindow QD-1757\n",
		"sdk.deviceLocalSettings.DisableLimitedWindow QD-1757\n",
		"sdk.DeviceLocalSettings.disableLimitedWindow QD-1757\n",
		"sdk.DeviceLocalSettings.Disable-LimitedWindow QD-1757\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow qd-1757\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow QD-\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow 1757\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow QD-1757x\n",
		"sdk.DeviceLocalSettings.DisableLimitedWindow QD-1757\nsdk.DeviceLocalSettings.DisableLimitedWindow QD-1758\n",
	} {
		fixture := newTestingKeptAccessorFixture(t, testingKeptAccessorSdkSource, testingKeptAccessorJavaLines(), exceptions)
		status, report, diagnostics := fixture.check(t)
		if status != 1 || !strings.HasPrefix(diagnostics, "Read the kept accessors' exceptions: ") || report != "" {
			t.Errorf("%q returned status %d and report %q: %s", exceptions, status, report, diagnostics)
		}
	}
	fixture := newTestingKeptAccessorFixture(t, testingKeptAccessorSdkSource, testingKeptAccessorJavaLines(), testingKeptAccessorExceptions)
	testingBuildNoError(t, os.Remove(fixture.exceptionsPath))
	if status, _, diagnostics := fixture.check(t); status != 1 || !strings.HasPrefix(diagnostics, "Read the kept accessors' exceptions: ") {
		t.Errorf("a missing declaration returned status %d: %s", status, diagnostics)
	}
}

// The strict check takes its source directory, then the declared exceptions or
// nothing, then the generated sources; any other shape is a usage error.
func TestMobileExportPolicyRejectsMalformedStrictArguments(t *testing.T) {
	for _, args := range [][]string{
		{"-check-noexport", "sdk", "-noexport-exceptions", "java"},
		{"-check-noexport", "sdk", "-noexport-exceptions", "", "java"},
		{"-check-noexport", "sdk", "-noexport-exceptions", "exceptions.txt", ""},
		{"-check-noexport", "", "-noexport-exceptions", "exceptions.txt", "java"},
		{"-check-noexport", "sdk", "-exceptions", "exceptions.txt", "java"},
		{"-noexport-exceptions", "exceptions.txt", "-check-noexport", "sdk", "java"},
		{"-check-noexport", "sdk", "java", "-noexport-exceptions", "exceptions.txt"},
		{"-check-noexport", "", "java"},
		{"-noexport-exceptions", "exceptions.txt", "java"},
	} {
		var diagnostics strings.Builder
		status := runMobileExports(args, io.Discard, &diagnostics)
		if status != 2 || !strings.HasPrefix(diagnostics.String(), "usage: mobileexports ") {
			t.Errorf("%q returned status %d: %s", args, status, diagnostics.String())
		}
	}
}

// Only gobind's one-line native getter declarations name a getter.
func TestMobileGeneratedGetterNames(t *testing.T) {
	for _, c := range []struct {
		line string
		want string
	}{
		{line: "\tpublic final native boolean getDisableLimitedWindow();", want: "getDisableLimitedWindow"},
		{line: "public final native String getName();", want: "getName"},
		{line: "public native byte[] getData() throws Exception;", want: "getData"},
		{line: "public final native void setDisableLimitedWindow(boolean v);", want: ""},
		{line: "public native long sendTimeoutMillis(long v);", want: ""},
		{line: "public static native long getCount();", want: ""},
		{line: "// public final native boolean getDisableLimitedWindow();", want: ""},
		{line: "public final native boolean getDisableLimitedWindow", want: ""},
	} {
		if name := generatedGetterName(c.line); name != c.want {
			t.Errorf("%q: got %q, want %q", c.line, name, c.want)
		}
	}
}

// The declaration beside check_android_bind.sh holds QD-1757's exception alone
// (the owner, 2026-12-08), and the sdk's sources still mark the field it names
// in the binding's view, so a second exception, or a stale one, is a reviewed
// change here before any bind meets it.
func TestAndroidBindCheckDeclaresQd1757sExceptionAlone(t *testing.T) {
	exceptions, err := readMobileNoexportExceptions(filepath.Join("..", "..", "check_android_bind_exceptions.txt"))
	testingBuildNoError(t, err)
	want := []mobileNoexportException{{
		field:     "sdk.DeviceLocalSettings.DisableLimitedWindow",
		decision:  "QD-1757",
		classPath: filepath.Join("sdk", "DeviceLocalSettings.java"),
		getter:    "getDisableLimitedWindow",
		setter:    "setDisableLimitedWindow",
	}}
	if !slices.Equal(exceptions, want) {
		t.Fatalf("declared exceptions %+v, want %+v", exceptions, want)
	}
	setters, err := findMobileNoexportSetters(filepath.Join("..", "..", ".."))
	testingBuildNoError(t, err)
	if field := setters[want[0].classPath][want[0].setter]; field != want[0].field {
		t.Fatalf("the sdk's sources do not mark %s //gomobile:noexport in the binding's view: %q", want[0].field, field)
	}
}

func TestMobileExtenderStringSliceOmissionsAreExplicit(t *testing.T) {
	root := t.TempDir()
	source := strings.Join([]string{
		"// skipped function ExtenderHosts with unsupported parameter or return types",
		"// skipped function ExtenderRootPublicKeys with unsupported parameter or return types",
		"// skipped field NetworkSpaceValues.ExtenderHosts with unsupported type",
		"// skipped field NetworkSpaceValues.ExtenderRootPublicKeys with unsupported type",
	}, "\n")
	if err := os.WriteFile(filepath.Join(root, "NetworkSpaceValues.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("the go-side extender string slices were not accepted: %v", err)
	}
}

// The check accepts gomobile skipping the go-side []string bootstrap DoH lists
// of the network space values; apps reach them through NetworkSpace's
// StringList getters and SetControlDohUrls.
func TestMobileControlDohStringSliceOmissionsAreExplicit(t *testing.T) {
	root := t.TempDir()
	source := `// skipped field NetworkSpaceValues.ControlDohUrlsIpv4 with unsupported type: []string
// skipped field NetworkSpaceValues.ControlDohUrlsIpv6 with unsupported type: []string`
	if err := os.WriteFile(filepath.Join(root, "NetworkSpaceValues.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("the go-side bootstrap DoH string slices were not accepted: %v", err)
	}
}

// The check accepts gomobile skipping the seed bundle's mirrors of the network
// space values, a go-side setting no app screen sets, and only that field.
func TestMobileExtenderSeedMirrorsOmissionIsExplicit(t *testing.T) {
	root := t.TempDir()
	source := "// skipped field NetworkSpaceValues.ExtenderSeedMirrors with unsupported type: []github.com/urnetwork/sdk.ExtenderSeedMirrorValue\n"
	if err := os.WriteFile(filepath.Join(root, "NetworkSpaceValues.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("the go-side seed mirrors were not accepted: %v", err)
	}
	for _, identifier := range []string{
		"ExtenderSeedMirrorValue.Url",
		"NetworkSpace.ImportExtenderSeed",
		"ExtenderViewController.ImportSeed",
		"NetworkSpaceValues.ExtenderSeedMirrorsAndMore",
	} {
		if allowedMobileOmission(identifier) {
			t.Errorf("the omission of %s was accepted", identifier)
		}
	}
}

func TestMobileExtenderStringSlicePolicyDoesNotPrefixMatch(t *testing.T) {
	root := t.TempDir()
	source := "// skipped field NetworkSpaceValues.ExtenderHostsAndMore with unsupported type\n"
	if err := os.WriteFile(filepath.Join(root, "NetworkSpaceValues.java"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err == nil {
		t.Fatal("a similarly named but unreviewed extender omission was accepted")
	}
}

// These internal types are absent under sdk_mobile_bind. A skipped record is
// a source-boundary regression, not a permitted unsupported app declaration.
func TestMobileInternalOmissionsAreRejected(t *testing.T) {
	for _, source := range []string{
		"// skipped field SimProviderConfig.ClientId with unsupported type",
		"// skipped field SimClientConfig.ClientId with unsupported type",
		"// skipped function NewSimProvider with unsupported parameter or return types",
		"// skipped function NewSimClient with unsupported parameter or return types",
		"// skipped field DeviceSubprotocolRequest.ID with unsupported type",
		"// skipped field DeviceSubprotocolRequest.ClientID with unsupported type",
		"// skipped field DeviceSubprotocolRequest.InstanceID with unsupported type",
		"// skipped field DeviceSubprotocolRequest.Destination with unsupported type",
		"// skipped field DeviceSubprotocolResponse.Source with unsupported type",
		"// skipped field DeviceSubprotocolResponse.Protocols with unsupported type",
		"// skipped method RemoteSubprotocol.Query with unsupported parameter or return types",
		"// skipped method RemoteSubprotocol.Receive with unsupported parameter or return types",
		"// skipped method RemoteSubprotocol.Send with unsupported parameter or return types",
	} {
		t.Run(strings.Fields(source)[3], func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "Subprotocol.java"), []byte(source+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := validateMobileExports(root); err == nil {
				t.Fatal("an internal subprotocol declaration was accepted as a mobile omission")
			}
		})
	}
}

func TestMobileSubprotocolPolicyRejectsAdjacentApiLoss(t *testing.T) {
	for _, record := range []struct{ kind, identifier string }{
		{"field", "DeviceSubprotocolRequest.IDAndMore"},
		{"field", "DeviceSubprotocolResponse.ProtocolsAndMore"},
		{"method", "RemoteSubprotocol.SendAndMore"},
		{"field", "DeviceSubprotocolRequestExtra.ID"},
		{"field", "DeviceSubprotocolResponseExtra.Source"},
		{"method", "RemoteSubprotocolExtra.Receive"},
		{"field", "DeviceSubprotocolRequest.Data"},
		{"field", "DeviceSubprotocolResponse.Data"},
		{"method", "RemoteSubprotocol.Close"},
		{"method", "DeviceLocal.EnableSubprotocol"},
		{"method", "DeviceLocal.DisableSubprotocol"},
		{"method", "DeviceLocal.EnabledSubprotocols"},
		{"method", "DeviceLocal.SendSubprotocolBytes"},
		{"method", "DeviceLocal.QuerySubprotocols"},
		{"method", "DeviceLocal.SubprotocolReceivedCount"},
		{"method", "DeviceLocal.SubprotocolStats"},
		{"method", "SubprotocolListener.SubprotocolMessage"},
		{"method", "SubprotocolsQueryCallback.Result"},
		{"field", "SubprotocolStats.Sent"},
	} {
		t.Run(record.identifier, func(t *testing.T) {
			root := t.TempDir()
			source := "// skipped " + record.kind + " " + record.identifier + " with unsupported type\n"
			if err := os.WriteFile(filepath.Join(root, "Subprotocol.java"), []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			err := validateMobileExports(root)
			if err == nil {
				t.Fatal("an unreviewed subprotocol omission was accepted")
			}
			if !strings.Contains(err.Error(), record.identifier) {
				t.Fatalf("unexpected omission was not identified: %v", err)
			}
		})
	}
}

func TestMobilePeerIdentityStorePolicyRejectsAdjacentApiLoss(t *testing.T) {
	for _, identifier := range []string{
		"LocalState.GetPeerClientKeyPinStoreAndMore",
		"LocalStateExtra.GetPeerClientKeyPinStore",
		"AsyncLocalState.GetPeerClientKeyPinStore",
		"LocalState.SetPeerClientKeyPinStore",
		"LocalState.GetDeviceLocalKeyMaterial",
		"LocalState.GetProvideSecretKeys",
	} {
		t.Run(identifier, func(t *testing.T) {
			root := t.TempDir()
			source := "// skipped method " + identifier + " with unsupported parameter or return types\n"
			if err := os.WriteFile(filepath.Join(root, "LocalState.java"), []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			err := validateMobileExports(root)
			if err == nil {
				t.Fatal("an unreviewed local-state omission was accepted")
			}
			if !strings.Contains(err.Error(), identifier) {
				t.Fatalf("unexpected omission was not identified: %v", err)
			}
		})
	}
}

// Native dial signatures remain deliberate omissions on concrete Devices.
func TestMobileSocketNativeOmissionsAreExplicit(t *testing.T) {
	root := t.TempDir()
	lines := []string{}
	for _, typeName := range []string{"DeviceLocal", "DeviceRemote"} {
		for _, method := range []string{"Dial", "DialContext", "DialTls", "DialTlsContext"} {
			lines = append(lines, "// skipped method "+typeName+"."+method+" with unsupported parameter or return types")
		}
	}
	if err := os.WriteFile(filepath.Join(root, "NativeSocket.java"), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateMobileExports(root); err != nil {
		t.Fatalf("native-only concrete dial methods were not accepted: %v", err)
	}
}

// Portable entry points and connection controls cannot inherit Go-only skips.
func TestMobileSocketPortableOmissionsAreRejected(t *testing.T) {
	for _, identifier := range []string{
		"Device.OpenSocket", "DeviceLocal.OpenSocket", "DeviceRemote.OpenSocket",
		"Socket.Read", "Socket.Write", "Socket.Close", "Socket.SetDeadlineMillis",
		"Socket.SetReadDeadlineMillis", "Socket.SetWriteDeadlineMillis",
		"Socket.GetLocalAddr", "Socket.GetRemoteAddr",
		"SocketRead.Data", "SocketRead.Eof", "SocketTLSOptions.SetNextProtos",
	} {
		root := t.TempDir()
		kind := "method"
		if strings.HasPrefix(identifier, "SocketRead.") {
			kind = "field"
		}
		line := "// skipped " + kind + " " + identifier + " with unsupported parameter or return types\n"
		if err := os.WriteFile(filepath.Join(root, "PortableSocket.java"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateMobileExports(root); err == nil {
			t.Errorf("portable socket omission %s was accepted", identifier)
		}
	}
}
