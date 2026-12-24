// SPDX-License-Identifier: MPL-2.0
package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func npmPackageVersion() string {
	var source struct{ Version string }
	jsonRead(path("js/package.json"), &source)
	version := env("SDK_PACKAGE_VERSION", env("EXTERNAL_WARP_VERSION", source.Version))
	require(versionPattern.MatchString(version), "invalid npm SDK version")
	return version
}

func packageNpm() {
	var source map[string]any
	jsonRead(path("js/package.json"), &source)
	version := npmPackageVersion()
	out := path("js/release")
	must(os.RemoveAll(out))
	mkdir(filepath.Join(out, "artifacts"))
	temp, cleanup := temporary("urnetwork-npm-package-")
	defer cleanup()
	canonical := filepath.Join(temp, "sdk")
	legacy := filepath.Join(temp, "legacy")
	mkdir(canonical)
	mkdir(legacy)
	for _, name := range []string{"dist", "wasm"} {
		copyTree(path("js", name), filepath.Join(canonical, name), nil)
	}
	re := regexp.MustCompile(`(from\s+["'])(\.[^"']+)(["'])`)
	must(filepath.WalkDir(filepath.Join(canonical, "dist"), func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.HasSuffix(p, ".d.ts") {
			return nil
		}
		content := re.ReplaceAllStringFunc(string(read(p)), func(s string) string {
			m := re.FindStringSubmatch(s)
			target := m[2]
			if exists(filepath.Join(filepath.Dir(p), target+".d.ts")) {
				target += ".js"
			} else if exists(filepath.Join(filepath.Dir(p), target, "index.d.ts")) {
				target += "/index.js"
			}
			return m[1] + target + m[3]
		})
		textFile(p, content)
		return nil
	}))
	for _, name := range []string{"sdk.wasm", "wasm_exec.js"} {
		stat, e := os.Stat(filepath.Join(canonical, "wasm", name))
		must(e)
		require(stat.Size() > 0, "missing WASM runtime")
	}
	npmDocuments(canonical)
	source["name"] = npmScopedName
	source["version"] = version
	delete(source, "scripts")
	delete(source, "devDependencies")
	source["exports"].(map[string]any)["./wasm/*"] = "./wasm/*"
	jsonWrite(filepath.Join(canonical, "package.json"), source)
	exports := map[string]any{}
	for _, entry := range []string{".", "./react"} {
		dir := legacy
		target := npmScopedName
		prefix := "."
		if entry == "./react" {
			dir = filepath.Join(legacy, "react")
			target += "/react"
			prefix = "./react"
		}
		js := "export * from \"" + target + "\";\n"
		if entry == "." {
			js += "export {default} from \"" + target + "\";\n"
		}
		textFile(filepath.Join(dir, "index.js"), js)
		textFile(filepath.Join(dir, "index.d.ts"), js)
		textFile(filepath.Join(dir, "index.cjs"), "module.exports = require(\""+target+"\");\n")
		exports[entry] = map[string]string{"types": prefix + "/index.d.ts", "import": prefix + "/index.js", "require": prefix + "/index.cjs"}
	}
	jsonWrite(filepath.Join(legacy, "package.json"), map[string]any{"name": npmLegacyName, "version": version, "type": "module",
		"description": "Compatibility imports for " + npmScopedName, "license": "MPL-2.0", "main": "./index.cjs", "types": "./index.d.ts",
		"dependencies": map[string]string{npmScopedName: version}, "exports": exports})
	packNpm(out, version, canonical, legacy)
	npmSecondName(func() { packNpmName(canonical, source) })
}

func npmNameOut() string { return path("js/release", packageName) }

// npmNameResult says whether a release has the second npm name, and why not.
type npmNameResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Failed  string `json:"failed,omitempty"`
}

func npmNameResultFile() string { return path("js/release/npm-name.json") }

// Runs a step that makes or checks the second name. A failure leaves no package
// of that name to publish, and its reason for publishNpmNames.
func npmSecondName(step func()) {
	if err := attempt(step); err != nil {
		must(os.RemoveAll(npmNameOut()))
		jsonWrite(npmNameResultFile(), npmNameResult{Name: packageName, Version: npmPackageVersion(), Failed: err.Error()})
		fmt.Printf("WARNING: npm %s has no package: %v\n", packageName, err)
	}
}

// Packs the staged package a second time as `urnetwork`. Its output is apart
// from the first name's, whose files the release checks one by one, because a
// release goes on without the second name.
func packNpmName(stage string, manifest map[string]any) {
	manifest["name"] = packageName
	jsonWrite(filepath.Join(stage, "package.json"), manifest)
	packNpm(npmNameOut(), manifest["version"].(string), stage)
}

// Makes the `urnetwork` package from a published package of the first name:
// the same code, the documents of this checkout and the other name.
func packageNpmName(tarball string) {
	must(os.RemoveAll(npmNameOut()))
	temp, cleanup := temporary("urnetwork-npm-name-")
	defer cleanup()
	for name, data := range tarFiles(tarball) {
		inside, ok := strings.CutPrefix(name, "package/")
		require(ok, "unexpected npm package entry: %s", name)
		write(filepath.Join(temp, inside), data)
	}
	var manifest map[string]any
	jsonRead(filepath.Join(temp, "package.json"), &manifest)
	require(manifest["name"] == npmScopedName, "%s is not %s", filepath.Base(tarball), npmScopedName)
	npmDocuments(temp)
	packNpmName(temp, manifest)
}

func npmDocuments(stage string) {
	for _, name := range []string{"README.md", "LICENSE", "NOTICE"} {
		copyFile(path("js", name), filepath.Join(stage, name))
	}
}

func packNpm(out, version string, stages ...string) {
	mkdir(filepath.Join(out, "artifacts"))
	inv := inventory{Version: version}
	for _, dir := range stages {
		var packed []struct {
			Filename string `json:"filename"`
		}
		must(json.Unmarshal(output(dir, nil, "npm", "pack", "--ignore-scripts", "--json", "--pack-destination", filepath.Join(out, "artifacts")), &packed))
		require(len(packed) == 1, "npm pack did not produce one artifact")
		p := filepath.Join(out, "artifacts", packed[0].Filename)
		stat, e := os.Stat(p)
		must(e)
		inv.Artifacts = append(inv.Artifacts, artifact{packed[0].Filename, hash(p), stat.Size()})
	}
	jsonWrite(filepath.Join(out, "manifest.json"), inv)
}

func checkNpm() {
	checkNpmPackage(path("js/release"), npmScopedName, npmLegacyName)
	if exists(npmNameOut()) {
		npmSecondName(func() { checkNpmPackage(npmNameOut(), packageName, "") })
	}
}

// Installs the packed files of one name in an empty project and uses its
// entries: ESM, CommonJS, React, the assets and the types. legacy is the
// compatibility package beside it.
func checkNpmPackage(out, name, legacy string) {
	var manifest inventory
	jsonRead(filepath.Join(out, "manifest.json"), &manifest)
	_, artifacts := verifiedFiles(out, manifest.Version, false)
	temp, cleanup := temporary("urnetwork-npm-consumer-")
	defer cleanup()
	textFile(filepath.Join(temp, "package.json"), "{\"private\":true,\"type\":\"module\"}\n")
	command(temp, nil, "npm", append([]string{"install", "--ignore-scripts", "--no-audit", "--no-fund", "--omit=peer"}, artifacts...)...)
	// the peer of the React entry, as the project of a React app has it
	for _, module := range []string{"react", "@types/react", "csstype"} {
		copyTree(path("js/node_modules", module), filepath.Join(temp, "node_modules", module), nil)
	}
	check := strings.NewReplacer("NAME", name, "VERSION", manifest.Version)
	textFile(filepath.Join(temp, "check.mjs"), check.Replace(`import assert from "node:assert/strict";
import canonical, * as sdk from "NAME";
import * as bindings from "NAME/react";
import {createRequire} from "node:module";
const require = createRequire(import.meta.url);
assert.equal(typeof sdk.Conn, "function");
assert.equal(typeof sdk.createDirectSockets, "function");
assert.equal("WebTransport" in sdk, false);
assert.equal(typeof require("NAME").createDirectSockets, "function");
assert.equal(typeof bindings.URNetworkAPIProvider, "function");
assert.equal(typeof require("NAME/react").URNetworkAPIProvider, "function");
for (const entry of ["NAME/client", "NAME/lag"]) {
  assert.ok(Object.keys(await import(entry)).length > 0);
  assert.ok(Object.keys(require(entry)).length > 0);
}
assert.ok(require.resolve("NAME/wasm/sdk.wasm"));
const initialized = await sdk.URNetwork.init();
assert.equal(initialized.isInitialized(), true);
initialized.close();
await new Promise(resolve => setTimeout(resolve, 30));
// Exercise the emitted CommonJS asset URL logic in a separate module instance.
const cjs = await require("NAME").URNetwork.init();
assert.equal(cjs.isInitialized(), true);
cjs.close();
await new Promise(resolve => setTimeout(resolve, 30));
`))
	command(temp, nil, "node", "check.mjs")
	textFile(filepath.Join(temp, "check.ts"), check.Replace(`import {Conn, URNetwork, createDirectSockets, type DeviceRemote, type TCPSocket, type UDPSocket, type UDPMessage} from "NAME";
import {URNetworkAPIProvider} from "NAME/react";
declare const device: DeviceRemote;
const {TCPSocket: TCP, UDPSocket: UDP} = createDirectSockets(device);
const tcp: TCPSocket = new TCP("example.com", 80, {dnsQueryType: "ipv4"});
const udp: UDPSocket = new device.directSockets.UDPSocket({remoteAddress: "example.com", remotePort: 53});
const message: UDPMessage = {data: new Uint8Array([1])};
tcp.opened.then(info => info.readable.getReader({mode: "byob"}).read(new Uint8Array(10)));
udp.opened.then(info => info.writable.getWriter().write(message));
let conn: Conn;
const provider: (props: any) => unknown = URNetworkAPIProvider;
`))
	if legacy != "" {
		check := strings.NewReplacer("NAME", name, "LEGACY", legacy)
		textFile(filepath.Join(temp, "legacy.mjs"), check.Replace(`import assert from "node:assert/strict";
import canonical from "NAME";
import legacy from "LEGACY";
import {createRequire} from "node:module";
const require = createRequire(import.meta.url);
assert.equal(canonical, legacy);
assert.equal(require("NAME").URNetwork, require("LEGACY").URNetwork);
`))
		command(temp, nil, "node", "legacy.mjs")
		textFile(filepath.Join(temp, "legacy.ts"), check.Replace(`import {URNetwork} from "NAME";
import Legacy from "LEGACY";
const same: typeof URNetwork = Legacy;
`))
	}
	sources := glob(filepath.Join(temp, "*.ts"))
	command(temp, nil, path("js/node_modules/.bin/tsc"), append([]string{"--noEmit", "--skipLibCheck", "--target", "ES2022", "--module", "NodeNext", "--moduleResolution", "NodeNext"}, sources...)...)
	markChecked(out)
}
