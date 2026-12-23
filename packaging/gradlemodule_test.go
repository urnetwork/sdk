// SPDX-License-Identifier: MPL-2.0
package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const testPOM = `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>io.ur</groupId><artifactId>urnetwork</artifactId><version>1.2.3</version>
  <properties><maven.compiler.release>17</maven.compiler.release></properties>
  <dependencies><dependency><groupId>net.java.dev.jna</groupId><artifactId>jna</artifactId><version>5.19.1</version></dependency></dependencies>
</project>
`

func gradleModuleFixture(t *testing.T) (string, func() []string) {
	dir := t.TempDir()
	base := filepath.Join(dir, "urnetwork-1.2.3")
	for _, name := range []string{".jar", "-sources.jar", "-javadoc.jar", ".aar", "-android-sources.jar", "-android-javadoc.jar"} {
		textFile(base+name, "the file "+name)
	}
	textFile(base+".pom", testPOM)
	return dir, func() []string { return glob(filepath.Join(dir, "*")) }
}

// The JAR and the AAR have one name. Without the attributes an Android project
// gets the JAR, which holds none of the classes an Android app uses.
func TestMavenPackageNamesItsJvmAndItsAndroidFile(t *testing.T) {
	dir, artifacts := gradleModuleFixture(t)
	writeGradleModule(dir, "1.2.3")
	validateGradleModule(artifacts(), "1.2.3")

	pom := string(read(filepath.Join(dir, "urnetwork-1.2.3.pom")))
	if strings.Count(pom, "published-with-gradle-metadata") != 1 || !strings.Contains(pom, "<modelVersion>4.0.0</modelVersion>") {
		t.Fatalf("Gradle does not look for the module file:\n%s", pom)
	}
	var module gradleModule
	jsonRead(filepath.Join(dir, "urnetwork-1.2.3.module"), &module)
	files := map[string]string{}
	for _, v := range module.Variants {
		if len(v.Files) != 1 {
			t.Fatalf("%s has %d files", v.Name, len(v.Files))
		}
		file := v.Files[0]
		p := filepath.Join(dir, file.URL)
		if file.SHA256 != hash(p) || file.Size != len(read(p)) {
			t.Errorf("%s has not the sum of %s", v.Name, file.Name)
		}
		if v.Attributes["org.gradle.category"] != "library" {
			continue
		}
		key := v.Attributes["org.gradle.jvm.environment"].(string) + " " + v.Attributes["org.jetbrains.kotlin.platform.type"].(string) + " " + v.Attributes["org.gradle.usage"].(string)
		files[key] = file.Name
		// JNA is the desktop library's; an Android app must not get it
		if android := v.Attributes["org.gradle.jvm.environment"] == "android"; android != (len(v.Dependencies) == 0) {
			t.Errorf("%s has the dependencies %v", v.Name, v.Dependencies)
		}
	}
	for key, name := range map[string]string{
		"standard-jvm jvm java-api": "urnetwork-1.2.3.jar", "standard-jvm jvm java-runtime": "urnetwork-1.2.3.jar",
		"android androidJvm java-api": "urnetwork-1.2.3.aar", "android androidJvm java-runtime": "urnetwork-1.2.3.aar",
	} {
		if files[key] != name {
			t.Errorf("%s gets %q, want %s", key, files[key], name)
		}
	}
	if len(files) != 4 || len(module.Variants) != 8 {
		t.Errorf("%d library variants of %d", len(files), len(module.Variants))
	}
}

// Maven Central keeps a version as it was uploaded.
func TestMavenPackageIsRefusedWithoutAllItsParts(t *testing.T) {
	without := func(artifacts []string, ending string) []string {
		left := []string{}
		for _, p := range artifacts {
			if !strings.HasSuffix(p, ending) {
				left = append(left, p)
			}
		}
		return left
	}
	dir, artifacts := gradleModuleFixture(t)
	if panicMessage(func() { validateGradleModule(artifacts(), "1.2.3") }) == "" {
		t.Error("accepted an AAR that no module file names")
	}
	writeGradleModule(dir, "1.2.3")
	for _, ending := range []string{".aar", ".module"} {
		if panicMessage(func() { validateGradleModule(without(artifacts(), ending), "1.2.3") }) == "" {
			t.Errorf("accepted the package without its %s", ending)
		}
	}
	textFile(filepath.Join(dir, "urnetwork-1.2.3.aar"), "another build")
	if failure := panicMessage(func() { validateGradleModule(artifacts(), "1.2.3") }); !strings.Contains(failure, "does not describe") {
		t.Errorf("accepted sums of another file: %q", failure)
	}
	// a desktop package alone, as a build without the Android library makes it
	desktop, _ := gradleModuleFixture(t)
	validateGradleModule([]string{filepath.Join(desktop, "urnetwork-1.2.3.pom"), filepath.Join(desktop, "urnetwork-1.2.3.jar")}, "1.2.3")
}

// Every file of the version lies in the one folder Maven Central knows it by.
func TestMavenUploadHasOneName(t *testing.T) {
	bin := t.TempDir()
	toolScript(t, filepath.Join(bin, "gpg"), `
while [ "$1" != --output ]; do shift; done
printf 'signature\n' > "$2"
`)
	t.Setenv("PATH", bin)
	t.Setenv("SDK_GPG_KEY_ID", "0123456789ABCDEF")
	dir, artifacts := gradleModuleFixture(t)
	writeGradleModule(dir, "1.2.3")
	files := zipFiles(mavenBundle(artifacts(), "1.2.3", t.TempDir()))
	for _, p := range artifacts() {
		name := "io/ur/urnetwork/1.2.3/" + filepath.Base(p)
		for _, ending := range []string{"", ".asc", ".md5", ".sha1", ".asc.sha256"} {
			if len(files[name+ending]) == 0 {
				t.Errorf("the upload lacks %s", name+ending)
			}
		}
	}
	if len(files) != 8*10 {
		t.Errorf("the upload has %d files, want %d", len(files), 8*10)
	}
}
