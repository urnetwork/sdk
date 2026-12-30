// The sdk's Go tests that only a browser has: the *_test.go files of the sdk's root whose build line holds for GOOS=js
// and not for a computer that runs go test. They run as wasm in Node, in two programs: those that only ur.io's page has
// (the tag sidecar_page), and those of the build that sdk.wasm is. Those that a native build has too run there. The
// root's tests don't build for the page as a whole, most of them being native ones without a build line, so each test
// program is built from the product's files and these.
//
// No list of them is kept here: go names the test files that a browser's build takes and the other builds of the sdk's
// tests don't. A new one runs from the day it is written, and one that no build takes at all fails. Each test the files
// declare has to have passed by its name.
import {test} from "node:test";
import assert from "node:assert/strict";
import {readFileSync, readdirSync} from "node:fs";
import {join} from "node:path";
import {fileURLToPath} from "node:url";
import {goPackagesOf, goTestNamesIn, hostBuilds, runWasmGoTests, type GoBuild} from "./sidecarwasm_go_tests.ts";

const sdkDirectory = fileURLToPath(new URL("../..", import.meta.url));

const filesOf = (build: GoBuild) => [...goPackagesOf(sdkDirectory, build, ["."]).values()][0];
const plain = filesOf({target: "js/wasm", tags: ""});
const page = filesOf({target: "js/wasm", tags: "sidecar_page"});
const onHosts = new Set(hostBuilds.flatMap((build) => filesOf(build).tests));

test("a test file for a browser has a build", () => {
  // one that names js or the page's tag and that no build takes would run nowhere, and nobody would see it
  const built = new Set([...plain.tests, ...page.tests, ...onHosts]);
  const namesABrowser = (path: string) => /^\/\/go:build .*(?<!!)\b(js|sidecar_page)\b/m.test(readFileSync(join(sdkDirectory, path), "utf8"));
  assert.deepEqual(readdirSync(sdkDirectory).filter((path) => path.endsWith("_test.go") && !built.has(path) && namesABrowser(path)), []);
});

// Runs the tests that testPaths declare, without those of the files that declare none. helperPaths are the files of other
// tests that these use. What such a file holds has to build for a browser as well: a fixture that both need stands in a
// file of its own.
const passInNode = (tags: string[], product: string[], testPaths: string[], helperPaths: string[]) => {
  const testsIn = (path: string) => goTestNamesIn(join(sdkDirectory, path));
  const names = testPaths.flatMap(testsIn);
  assert.notEqual(names.length, 0);
  const files = new Set([...product, ...testPaths.filter((path) => testsIn(path).length !== 0), ...helperPaths]);
  const {status, output, passed} = runWasmGoTests(sdkDirectory, [...files], names, tags);
  assert.deepEqual(names.filter((name) => !passed.get(name)), [], output);
  assert.equal(status, 0, output);
};

test("the tests that only ur.io's page has pass in Node", () => {
  passInNode(["sidecar_page"], page.product, page.tests.filter((path) => !onHosts.has(path) && !plain.tests.includes(path)), [
    "sidecar_calendars_fixture_test.go",
    "sidecar_storage_status_fixture_test.go",
    "sidecar_view_harness_test.go",
    "sidecar_views_test.go",
  ]);
});

test("the tests that only a browser's sdk.wasm has pass in Node", () => {
  passInNode([], plain.product, plain.tests.filter((path) => !onHosts.has(path)), [
    "credential_fixture_test.go",
    "sidecar_kept_purchases_memory_test.go",
  ]);
});
