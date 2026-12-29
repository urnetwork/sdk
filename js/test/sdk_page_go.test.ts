// The sdk's Go tests that only ur.io's page has: the *_test.go files of the sdk's root whose build line holds for the
// page's build alone (GOOS=js with the tag sidecar_page), run as wasm in Node. Those that a native build has too run there.
// The root's tests don't build for the page as a whole, most of them being native ones without a build line, so the test
// program is built from the product's files and these.
//
// No list of them is kept here: go names the test files that the page's build takes and the other builds of the sdk's
// tests don't. A new one runs from the day it is written, and one that no build takes at all fails. Each test the files
// declare has to have passed by its name.
import {test} from "node:test";
import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {readFileSync, readdirSync} from "node:fs";
import {join} from "node:path";
import {fileURLToPath} from "node:url";
import {runWasmGoTests} from "./sidecarwasm_go_tests.ts";

const sdkDirectory = fileURLToPath(new URL("../..", import.meta.url));
const goCommand = process.env.GO ?? "go";

// The test files of other tests that these use. What such a file holds has to build for the page as well: a fixture that
// both need stands in a file of its own.
const helperPaths = [
  "sidecar_calendars_fixture_test.go",
  "sidecar_storage_status_fixture_test.go",
  "sidecar_view_harness_test.go",
  "sidecar_views_test.go",
];

// The files of the sdk's root on one build, in go's own judgement.
const filesOf = (goos: string, goarch: string, tags: string) => {
  const output = execFileSync(goCommand, [
    "list", "-find", "-tags", tags, "-f", '{{join .GoFiles " "}}|{{join .TestGoFiles " "}}|{{join .XTestGoFiles " "}}', ".",
  ], {cwd: sdkDirectory, env: {...process.env, GOOS: goos, GOARCH: goarch, CGO_ENABLED: "0"}, encoding: "utf8"});
  const [product, tests, outsideTests] = output.trim().split("|").map((paths) => paths.split(" ").filter((path) => path !== ""));
  return {product, tests: [...tests, ...outsideTests]};
};

const testNamesIn = (path: string) => [...readFileSync(join(sdkDirectory, path), "utf8").matchAll(/^func (Test\w*)\(\w+ \*testing\.T\)/gm)].map((match) => match[1]);

test("the tests that only ur.io's page has pass in Node", () => {
  const page = filesOf("js", "wasm", "sidecar_page");
  const others = [["darwin", "arm64"], ["linux", "amd64"], ["windows", "amd64"], ["js", "wasm"]].map(([goos, goarch]) => filesOf(goos, goarch, ""));
  const elsewhere = new Set(others.flatMap((build) => build.tests));
  const pageTests = page.tests.filter((path) => !elsewhere.has(path));

  // a file that names the page's tag and that no build takes would run nowhere, and nobody would see it
  const built = new Set([...page.tests, ...elsewhere]);
  const namesThePage = (path: string) => /^\/\/go:build .*(?<!!)\bsidecar_page\b/m.test(readFileSync(join(sdkDirectory, path), "utf8"));
  assert.deepEqual(readdirSync(sdkDirectory).filter((path) => path.endsWith("_test.go") && !built.has(path) && namesThePage(path)), [], "test files that no build has");

  const names = pageTests.flatMap(testNamesIn);
  assert.notEqual(names.length, 0);
  const {status, output, passed} = runWasmGoTests(sdkDirectory, [...page.product, ...pageTests, ...helperPaths], names, ["sidecar_page"]);
  assert.deepEqual(names.filter((name) => !passed.get(name)), [], output);
  assert.equal(status, 0, output);
});
