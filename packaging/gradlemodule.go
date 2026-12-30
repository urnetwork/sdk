// SPDX-License-Identifier: MPL-2.0
package main

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"strings"
)

// Maven's io.ur:urnetwork is one version with a JAR for desktop JVMs and an AAR
// for Android. Gradle reads which file is for which project from the module file
// beside the POM. Maven doesn't know that file and takes the JAR.

// Gradle looks for a module file only when the POM has this line.
const gradleModuleMarker = "<!-- do_not_remove: published-with-gradle-metadata -->"

type gradleModule struct {
	FormatVersion string          `json:"formatVersion"`
	Component     gradleComponent `json:"component"`
	Variants      []gradleVariant `json:"variants"`
}
type gradleComponent struct {
	Group      string            `json:"group"`
	Module     string            `json:"module"`
	Version    string            `json:"version"`
	Attributes map[string]string `json:"attributes"`
}
type gradleVariant struct {
	Name         string             `json:"name"`
	Attributes   map[string]any     `json:"attributes"`
	Dependencies []gradleDependency `json:"dependencies,omitempty"`
	Files        []gradleFile       `json:"files"`
}
type gradleDependency struct {
	Group   string            `json:"group"`
	Module  string            `json:"module"`
	Version map[string]string `json:"version"`
}
type gradleFile struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int    `json:"size"`
	SHA512 string `json:"sha512"`
	SHA256 string `json:"sha256"`
	SHA1   string `json:"sha1"`
	MD5    string `json:"md5"`
}

type mavenProject struct {
	Properties struct {
		Release int `xml:"maven.compiler.release"`
	} `xml:"properties"`
	Dependencies []struct {
		Group    string `xml:"groupId"`
		Artifact string `xml:"artifactId"`
		Version  string `xml:"version"`
	} `xml:"dependencies>dependency"`
}

func newGradleFile(p string) gradleFile {
	b := read(p)
	name := filepath.Base(p)
	return gradleFile{
		Name: name, URL: name, Size: len(b),
		SHA512: fmt.Sprintf("%x", sha512.Sum512(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b)),
		SHA1: fmt.Sprintf("%x", sha1.Sum(b)), MD5: fmt.Sprintf("%x", md5.Sum(b)),
	}
}

func newGradleModule(dir, version string) gradleModule {
	base := filepath.Join(dir, packageName+"-"+version)
	var pom mavenProject
	must(xml.Unmarshal(read(base+".pom"), &pom))
	require(pom.Properties.Release > 0 && len(pom.Dependencies) > 0, "the POM names no Java release or no dependency")
	dependencies := []gradleDependency{}
	for _, d := range pom.Dependencies {
		require(d.Version != "" && !strings.Contains(d.Version, "$"), "the POM names no version of %s", d.Artifact)
		dependencies = append(dependencies, gradleDependency{d.Group, d.Artifact, map[string]string{"requires": d.Version}})
	}
	module := gradleModule{
		FormatVersion: "1.1",
		Component:     gradleComponent{"io.ur", packageName, version, map[string]string{"org.gradle.status": "release"}},
	}
	for _, platform := range []struct {
		name, environment, kotlin, library, extension, documentation string
		java                                                         int
		dependencies                                                 []gradleDependency
	}{
		{"jvm", "standard-jvm", "jvm", "jar", ".jar", "", pom.Properties.Release, dependencies},
		{"android", "android", "androidJvm", "aar", ".aar", "-android", 0, nil},
	} {
		attributes := func(category string) map[string]any {
			a := map[string]any{
				"org.gradle.category":            category,
				"org.gradle.dependency.bundling": "external",
				"org.gradle.jvm.environment":     platform.environment,
				// An Android plugin that asks for no environment still asks for this one with Kotlin.
				"org.jetbrains.kotlin.platform.type": platform.kotlin,
			}
			return a
		}
		library := newGradleFile(base + platform.extension)
		for _, usage := range []struct{ name, usage string }{{"ApiElements", "java-api"}, {"RuntimeElements", "java-runtime"}} {
			a := attributes("library")
			a["org.gradle.libraryelements"] = platform.library
			a["org.gradle.usage"] = usage.usage
			if platform.java != 0 {
				a["org.gradle.jvm.version"] = platform.java
			}
			module.Variants = append(module.Variants, gradleVariant{platform.name + usage.name, a, platform.dependencies, []gradleFile{library}})
		}
		for _, documentation := range []string{"sources", "javadoc"} {
			a := attributes("documentation")
			a["org.gradle.docstype"] = documentation
			a["org.gradle.usage"] = "java-runtime"
			module.Variants = append(module.Variants, gradleVariant{platform.name + strings.ToUpper(documentation[:1]) + documentation[1:] + "Elements", a, nil,
				[]gradleFile{newGradleFile(base + platform.documentation + "-" + documentation + ".jar")}})
		}
	}
	return module
}

// Writes the module file, and the line in the POM that makes Gradle read it.
func writeGradleModule(dir, version string) {
	base := filepath.Join(dir, packageName+"-"+version)
	pom := string(read(base + ".pom"))
	if !strings.Contains(pom, gradleModuleMarker) {
		require(strings.Count(pom, "<modelVersion>") == 1, "the POM has no single model version")
		textFile(base+".pom", strings.Replace(pom, "<modelVersion>", gradleModuleMarker+"\n  <modelVersion>", 1))
	}
	jsonWrite(base+".module", newGradleModule(dir, version))
}

// The AAR, the module file and the POM's line belong together: without the module
// file an Android project gets the JAR, and Maven Central takes no file later.
func validateGradleModule(artifacts []string, version string) {
	names := map[string]string{}
	for _, p := range artifacts {
		names[filepath.Base(p)] = p
	}
	base := packageName + "-" + version
	aar, module := names[base+".aar"], names[base+".module"]
	pom := names[base+".pom"]
	marked := pom != "" && strings.Contains(string(read(pom)), gradleModuleMarker)
	if aar == "" && module == "" && !marked {
		return
	}
	require(aar != "" && module != "" && marked, "the Android library, the Gradle module file and the POM's line for it are not all there")
	want, err := json.MarshalIndent(newGradleModule(filepath.Dir(module), version), "", "  ")
	must(err)
	require(string(read(module)) == string(want)+"\n", "%s does not describe the files beside it", filepath.Base(module))
}
