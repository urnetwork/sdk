// The sdk's view controllers in ur.io's page Worker (sidecar §18.10): the table of what the page may open and ask is the
// sdk's source and the reviewed list, gen_views.go refuses what the list does not account for, and cmd/sidecarwasm's Go
// tests of the component run as wasm in Node.
import {spawnSync} from "node:child_process";
import {mkdtempSync, rmSync, writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {after, before, test} from "node:test";
import {fileURLToPath} from "node:url";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
let directory = "";
let generator = "";

before(() => {
  directory = mkdtempSync(join(tmpdir(), "page-views-"));
  generator = join(directory, "gen-views");
  const built = spawnSync(process.env.GO ?? "go", ["build", "-o", generator, "gen_views.go"], {cwd: jsDirectory, encoding: "utf8"});
  assert.equal(built.status, 0, built.stderr);
});

after(() => rmSync(directory, {recursive: true, force: true}));

const generate = (...args: string[]) => spawnSync(generator, ["-check", ...args], {cwd: jsDirectory, encoding: "utf8"});

test("the page's table of view controllers is up to date", () => {
  const {status, stderr} = generate();
  assert.equal(status, 0, stderr);
});

test("each action of a controller the page may open is accounted for", () => {
  const listed = ["loadNewer", "loadOlder", "refresh", "search", "setAtNewest", "setEnabled"];
  for (const [views, refusal] of [
    [{memory: {unversioned: listed.slice(1)}}, /memory: loadNewer names no version, revision or digest/],
    [{memory: {unversioned: [...listed, "erase"]}}, /memory: erase names what the person saw/],
    [{memory: {unversioned: [...listed, "forgetEverything"]}}, /memory: forgetEverything is listed/],
    [{memory: {unversioned: listed.slice(1), left_out: {loadOther: "gone"}}}, /memory: loadOther is listed/],
    [{memories: {unversioned: []}}, /no OpenMemoriesViewController/],
    [{memory: {unreviewed: listed}}, /unknown field/],
    [{memory: {unversioned: listed, frame: {words: "a secret"}}}, /memory: words is listed/],
  ] as const) {
    const path = join(directory, "views.json");
    writeFileSync(path, JSON.stringify(views));
    const {status, stderr} = generate("-views", path);
    assert.equal(status, 1);
    assert.match(stderr, refusal);
  }
});

const names = [
  "TestPageControllersOpenActAndClose",
  "TestPageControllersRefuseWhatTheirTableDoesNotName",
  "TestPageControllersPushEachChangeOnce",
  "TestPageControllersEndWithTheirMember",
  "TestPageControllersAreBoundedAndEndAtSignOut",
  "TestPageControllersKeepTheFramesActionsFromThePage",
  "TestPageControllersOpenBeforeTheAdmissionOnlyWhatIsMarked",
  "TestPageControllersHarnessThread",
  "TestPageControllersSessionThreadReadsTheWorkersCore",
  "TestPageControllersOfTheTableOpen",
  "TestPageControllerPresenceTellsThePageItsCeremonyAndItsEnd",
  "TestPageControllerPresenceWithoutAKeyHasNoCheck",
  "TestPageControllerPresenceGivenAtOpeningAsksAtTheAct",
  "TestPageControllersSetUpStartsInTheFrameAlone",
];

test("the page Worker opens, asks, tells and ends a member's view controllers", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${output}`);
  }
  assert.equal(status, 0, output);
});

// The tag gives the test a Harness of its own to set, which no build of the page has.
test("the page Worker reads a run's plan from its Harness", {timeout: 900000}, () => {
  const name = "TestPageControllersPlanReadsTheWorkersHarness";
  const {status, output, passed} = runSidecarWasmGoTests([name], ["sidecar_testhooks"], "sidecar_page");
  assert.ok(passed.get(name), `${name} did not pass on the sidecar_page leg:\n${output}`);
  assert.equal(status, 0, output);
});
