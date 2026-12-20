// Unit checks of the npm egress; ../conformance runs the whole artifact
// against the fakes (AGENT-24).
import { test } from "node:test";
import assert from "node:assert/strict";
import { checkListen, isLoopback, parseConfig, refuseKeyInArgs, UsageError } from "../egress.js";

const KEY = "urn_testkeytestkeytestkeytestkeytestkeytestkeytestkeyAB";

test("the key is never read from argv", () => {
  for (const args of [["--key", "x"], ["--key=x"], ["-key=x"], [KEY], ["--country", "de", KEY]]) {
    assert.throws(() => refuseKeyInArgs(args), UsageError, String(args));
    assert.throws(() => parseConfig(args), UsageError, String(args));
  }
  assert.doesNotThrow(() => refuseKeyInArgs(["--key-file", "/home/a/urn_key.txt"]));
});

test("loopback addresses", () => {
  for (const a of ["127.0.0.1:1", "127.9.9.9:1", "localhost:1", "[::1]:1"]) assert.ok(isLoopback(a), a);
  for (const a of ["0.0.0.0:1", "[::]:1", "10.0.0.1:1", "example.com:1"]) assert.ok(!isLoopback(a), a);
});

test("no listener beyond localhost without --listen-any and a password", () => {
  const base = { httpAddr: "127.0.0.1:8080", socksAddr: "127.0.0.1:1080", listenAny: false, password: "" };
  assert.doesNotThrow(() => checkListen(base));
  assert.throws(() => checkListen({ ...base, httpAddr: "0.0.0.0:8080" }), /beyond localhost/);
  assert.throws(() => checkListen({ ...base, socksAddr: "[::]:1080", listenAny: true }), /needs a password/);
  assert.throws(() => checkListen({ ...base, httpAddr: "0.0.0.0:8080", password: "pw" }), /--listen-any/);
  assert.doesNotThrow(() => checkListen({ ...base, httpAddr: "0.0.0.0:8080", listenAny: true, password: "pw" }));
  assert.throws(() => checkListen({ ...base, httpAddr: "", socksAddr: "" }), /both proxies are off/);
});
