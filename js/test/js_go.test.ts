// The Go tests of the js module that only a browser's build has, run as wasm in Node: those of sdk.wasm's calls
// (*_wasm_test.go beside main.go), and those of cmd/sidecarwasm that no other test here names. go test on a computer runs
// none of them, and says nothing about it.
//
// No list of them is kept here: go names each package's test files on each of a browser's builds, and what a computer's
// build has too runs there. A new test runs from the day it is written. One that a file here names, as
// sidecarwasm_store.test.ts names the store's, runs from that file, beside the words that say what it is for.
import {test} from "node:test";
import assert from "node:assert/strict";
import {readFileSync, readdirSync} from "node:fs";
import {basename, join, relative} from "node:path";
import {fileURLToPath} from "node:url";
import {goPackagesOf, goTestNamesIn, hostBuilds, runWasmGoTests, type GoBuild} from "./sidecarwasm_go_tests.ts";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const testDirectory = join(jsDirectory, "test");

// The builds that a browser gets, ur.io's page before the extension, each with the ones that tests alone have. A test
// runs on the first that has it.
const browserBuilds: GoBuild[] = [
  "", "sidecar_page", "sidecar_http", "sidecar_page,sidecar_testhooks", "sidecar_http,sidecar_testhooks",
  "sidecar_page,sidecar_page_whole,sidecar_testhooks",
].map((tags) => ({target: "js/wasm", tags}));
// What starts a real browser and the parts it runs in it, which skip themselves in Node.
const browserDrivers = [join(testDirectory, "sidecarwasm_opfs_chromium.mjs"), join(jsDirectory, "cmd", "sidecarwasm", "leg_page_chrome_test.go")];
const browserDriverBuild: GoBuild = {target: "darwin/arm64", tags: "sidecar_tls_group_chrome"};

const testFilesOf = (build: GoBuild) => {
  const packages = goPackagesOf(jsDirectory, build, ["./..."]);
  return new Map([...packages].map(([directory, files]) => [directory, files.tests.map((path) => join(directory, path))]));
};
const onHosts = new Set(hostBuilds.flatMap((build) => [...testFilesOf(build).values()].flat()));
const inBrowsers = browserBuilds.map((build) => ({build, packages: testFilesOf(build)}));
const namedHere = new Set(readdirSync(testDirectory)
  .filter((path) => path.endsWith(".test.ts") && path !== basename(import.meta.filename))
  .flatMap((path) => [...readFileSync(join(testDirectory, path), "utf8").matchAll(/"(Test\w+)"/g)].map((match) => match[1])));
const inDrivers = browserDrivers.map((path) => readFileSync(path, "utf8")).join("\n");

test("each Go test file of the js module has a build that runs it", () => {
  const built = new Set([...onHosts, ...inBrowsers.flatMap(({packages}) => [...packages.values()].flat()), ...[...testFilesOf(browserDriverBuild).values()].flat()]);
  const directories = new Set(inBrowsers.flatMap(({packages}) => [...packages.keys()]));
  const paths = [...directories].flatMap((directory) => readdirSync(directory).filter((path) => path.endsWith("_test.go")).map((path) => join(directory, path)));
  assert.deepEqual(paths.filter((path) => !built.has(path)), []);
});

const taken = new Set<string>();
for (const {build, packages} of inBrowsers) {
  for (const [directory, paths] of packages) {
    const where = `./${relative(jsDirectory, directory)}`;
    const names = paths.filter((path) => !onHosts.has(path)).flatMap(goTestNamesIn)
      .filter((name) => !taken.has(`${where} ${name}`) && !(where === "./cmd/sidecarwasm" && namedHere.has(name)));
    names.forEach((name) => taken.add(`${where} ${name}`));
    if (names.length === 0) {
      continue;
    }
    test(`the Go tests of ${where} that no other file runs pass in Node, built with ${build.tags || "no tags"}`, () => {
      const {status, output, passed} = runWasmGoTests(jsDirectory, [where], names, build.tags === "" ? [] : build.tags.split(","), 30);
      const inABrowser = (name: string) => output.includes(`--- SKIP: ${name} `) && new RegExp(`\\b${name}\\b`).test(inDrivers);
      assert.deepEqual(names.filter((name) => !passed.get(name) && !inABrowser(name)), [], output);
      assert.equal(status, 0, output);
    });
  }
}
