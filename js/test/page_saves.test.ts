// What ur.io's core can have a person confirm (page_saves.gen.json) is what the core's own source says. The key origin's frame
// is held against that list (mmm's sidecar.ur.io/test), so an old one would hide what the core learned to ask.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const jsDir = fileURLToPath(new URL("..", import.meta.url));
const skip = existsSync(join(jsDir, "../../sidecar/harness_save_facts.go")) ? false : "sidecar is not checked out beside sdk";

test("the list of what the core can have a person confirm is made of the core as it is", { skip }, () => {
  const result = spawnSync("go", ["run", "-mod=readonly", "gen_saves.go", "-check"], { cwd: jsDir, env: { ...process.env, GOWORK: "off" }, encoding: "utf8", timeout: 180000 });
  assert.equal(result.status, 0, `run make generate_saves: ${result.error || ""}${result.stderr}`);
});

test("the list has the lines of what the device signs, and nothing that asks nobody", () => {
  const { saves } = JSON.parse(readFileSync(join(jsDir, "page_saves.gen.json"), "utf8"));
  assert.deepEqual(saves.team_auth_key.alone.map(Object.keys), [["auth_key_lets_in"]]);
  const team = saves.team_change.alone.flatMap(Object.keys);
  for (const act of ["clients_removed", "role_changed", "member_removed", "enclave_admitted"]) assert.ok(team.includes(act), act);
  assert.ok(!team.includes("auth_key_lets_in"), "that goes by a save of its own");
  assert.ok(!("run_prompt" in saves), "a run's prompt asks nobody");
});
