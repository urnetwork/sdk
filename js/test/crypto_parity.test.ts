import { test } from "node:test";
import assert from "node:assert/strict";
import {
  createCipheriv,
  createHash,
  createPrivateKey,
  createPublicKey,
  randomBytes,
  sign as opensslSign,
  verify as opensslVerify,
} from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { registerTsResolve } from "./ts-resolve.ts";

registerTsResolve();
const { verifyEd25519, verifyEd25519Sliced } = await import("../src/lag/feed.ts");
const { tweetnaclPrimitives, tweetnaclVerifyDetached } = await import("../src/lag/tweetnacl_verify.ts");
const { importLagUploadKey, lagKeystream, LagKeystream } = await import("../src/lag/keystream.ts");
const { decodeBase58, encodeBase58, isBase58Address, isValidPaymentReference } = await import(
  "../src/utils/solana_pay.ts"
);

// This package's own crypto against vetted implementations: the vectors Go's
// crypto/* and filippo.io/edwards25519 gave (gen_crypto_parity.go says what each
// kind holds), the published Ed25519 vectors, base58 from mr-tron's
// implementation, and node's OpenSSL on fresh inputs.

interface Vector {
  kind: string;
  in: string[];
  out: string[];
  note?: string;
}

const vectorsOf = (path: string): Vector[] => JSON.parse(readFileSync(new URL(path, import.meta.url), "utf8"));
const parityVectors = vectorsOf("./crypto_parity_vectors.json");
const publishedVectors = vectorsOf("./ed25519_published_vectors.json");
// a copy of sn's ss58/testdata/address_vectors.json, which its ss58 tests make
const addressVectors = vectorsOf("./address_vectors.json");

/** The vectors of a kind, and a failure when there are fewer than expected. */
const ofKind = (vectors: Vector[], kind: string, atLeast: number): Vector[] => {
  const some = vectors.filter((vector) => vector.kind === kind);
  assert.ok(atLeast <= some.length, `${some.length} ${kind} vectors, want at least ${atLeast}`);
  return some;
};

const bytes = (hex: string) => new Uint8Array(Buffer.from(hex, "hex"));
const hex = (data: Uint8Array) => Buffer.from(data).toString("hex");

/** Bytes 0, 1, 2, ... mod 251, the message of a sha512 vector. */
const countingBytes = (length: number) => Uint8Array.from({ length }, (_, i) => i % 251);

// A seeded byte source, so that a failure can be repeated: PARITY_SEED takes the
// seed a run logged.
const paritySource = (t: { diagnostic(message: string): void }) => {
  const seed = process.env.PARITY_SEED ?? randomBytes(32).toString("hex");
  assert.match(seed, /^[0-9a-f]{64}$/, "PARITY_SEED is not 32 bytes of hex");
  t.diagnostic(`PARITY_SEED=${seed}`);
  const stream = createCipheriv("aes-256-ctr", Buffer.from(seed, "hex"), Buffer.alloc(16));
  const next = (length: number) => new Uint8Array(stream.update(Buffer.alloc(length)));
  return { next, below: (n: number) => Buffer.from(next(6)).readUIntBE(0, 6) % n };
};

// every way feed.ts and tweetnacl_verify.ts have to verify a signature
const verifiers: Array<[string, (key: Uint8Array, message: Uint8Array, signature: Uint8Array) => Promise<boolean>]> = [
  ["WebCrypto", (key, message, signature) => verifyEd25519(key, message, signature)],
  ["fallback", (key, message, signature) => verifyEd25519(key, message, signature, { fallback: true })],
];
// and the ones that, as TweetNaCl, leave the range of S to the caller
const equationCheckers: typeof verifiers = [
  ["sliced", (key, message, signature) => verifyEd25519Sliced(key, message, signature)],
  ["sliced, own SHA-512", (key, message, signature) => verifyEd25519Sliced(key, message, signature, { vendoredHash: true })],
  ["TweetNaCl", async (key, message, signature) => tweetnaclVerifyDetached(message, signature, key)],
];

test("Ed25519: every verifier answers as crypto/ed25519", async () => {
  const cases = [
    ...ofKind(parityVectors, "ed25519", 150).map((vector) => ({ vector, message: bytes(vector.in[1]) })),
    ...ofKind(parityVectors, "ed25519long", 6).map((vector) => {
      const unit = bytes(vector.in[1]);
      const message = Uint8Array.from({ length: Number(vector.in[2]) }, (_, i) => unit[i % unit.length]);
      return { vector, message };
    }),
  ];
  const seen = new Set<string>();
  let turn = 0;
  for (const { vector, message } of cases) {
    const key = bytes(vector.in[0]);
    const signature = bytes(vector.in.at(-1)!);
    const [valid, equation] = vector.out;
    seen.add(`${valid} ${equation}`);
    const what = `${vector.note ?? vector.kind}: ${vector.in.join(" ").slice(0, 400)}`;
    for (const [name, verify] of verifiers) {
      assert.equal(await verify(key, message, signature), valid === "valid", `${name}, ${what}`);
    }
    // these take the same steps at some 10 ms each, so one takes each case in
    // turn, and all of them the cases where the two answers differ
    turn += 1;
    for (const [i, [name, check]] of equationCheckers.entries()) {
      if (i === turn % equationCheckers.length || (equation === "holds") !== (valid === "valid")) {
        assert.equal(await check(key, message, signature), equation === "holds", `${name}, ${what}`);
      }
    }
  }
  // S past the group order is what tells the two columns apart
  assert.deepEqual([...seen].sort(), ["invalid fails", "invalid holds", "valid holds"]);
});

test("Ed25519: every verifier answers as the published vectors", async () => {
  const [webCrypto, fallback] = verifiers;
  const ownSha512 = equationCheckers[1];
  for (const [kind, atLeast, names] of [
    // messages of 0 to 127 bytes: every way for a message to end in a SHA-512 block
    ["sign.input", 128, [webCrypto, ownSha512]],
    ["wycheproof", 145, [webCrypto, fallback]],
    ["speccheck", 12, [webCrypto, fallback]],
  ] as const) {
    for (const vector of ofKind(publishedVectors, kind, atLeast)) {
      const [key, message, signature] = vector.in.map(bytes);
      for (const [name, verify] of names) {
        assert.equal(await verify(key, message, signature), vector.out[0] === "valid", `${name}, ${kind} ${vector.note ?? ""}`);
      }
    }
  }
});

test("Ed25519: fresh signatures, whole and changed, verify as OpenSSL verifies them", async (t) => {
  const { next, below } = paritySource(t);
  // the fixed DER prefixes of a raw Ed25519 seed and of a raw public key
  const pkcs8 = Buffer.from("302e020100300506032b657004220420", "hex");
  const spki = Buffer.from("302a300506032b6570032100", "hex");
  const accepted = [0, 0];
  for (let round = 0; round < 60; round += 1) {
    const privateKey = createPrivateKey({ key: Buffer.concat([pkcs8, next(32)]), format: "der", type: "pkcs8" });
    const publicKey = new Uint8Array(createPublicKey(privateKey).export({ format: "der", type: "spki" }).subarray(spki.length));
    const message = next(below(700));
    const signature = new Uint8Array(opensslSign(null, message, privateKey));
    // one bit of the key, of the message or of the signature, or none
    const parts = [publicKey, message, signature];
    const part = parts[round % 4];
    if (part !== undefined && 0 < part.length) {
      const bit = below(8 * part.length);
      part[bit >> 3] ^= 1 << (bit & 7);
    }
    const key = createPublicKey({ key: Buffer.concat([spki, publicKey]), format: "der", type: "spki" });
    const want = opensslVerify(null, message, key, signature);
    accepted[want ? 1 : 0] += 1;
    for (const [name, verify] of verifiers) {
      assert.equal(
        await verify(publicKey, message, signature),
        want,
        `${name}: key ${hex(publicKey)} message ${hex(message)} signature ${hex(signature)}`,
      );
    }
  }
  assert.ok(0 < accepted[0] && 0 < accepted[1], `refused and accepted: ${accepted}`);
});

/** SHA-512 from TweetNaCl's block function, padded here as FIPS 180-4 pads. */
const tweetnaclSha512 = (message: Uint8Array) => {
  const nacl = tweetnaclPrimitives();
  const padded = new Uint8Array(Math.ceil((message.length + 17) / 128) * 128);
  padded.set(message);
  padded[message.length] = 0x80;
  new DataView(padded.buffer).setBigUint64(padded.length - 8, BigInt(message.length) * 8n);
  const state = nacl.iv.slice();
  nacl.crypto_hashblocks(state, padded, padded.length);
  return state;
};

test("SHA-512: TweetNaCl's block function hashes as crypto/sha512 and OpenSSL", (t) => {
  for (const vector of ofKind(parityVectors, "sha512", 260)) {
    const length = Number(vector.in[0]);
    assert.equal(hex(tweetnaclSha512(countingBytes(length))), vector.out[0], `${length} bytes`);
  }
  const { next, below } = paritySource(t);
  for (let round = 0; round < 300; round += 1) {
    const message = next(below(1000));
    assert.equal(hex(tweetnaclSha512(message)), createHash("sha512").update(message).digest("hex"), hex(message));
  }
});

test("Ed25519: TweetNaCl reduces modulo the group order as edwards25519", () => {
  const nacl = tweetnaclPrimitives();
  for (const vector of ofKind(parityVectors, "reduce", 64)) {
    const wide = bytes(vector.in[0]);
    nacl.reduce(wide);
    assert.equal(hex(wide.subarray(0, 32)), vector.out[0], vector.in[0]);
  }
});

test("Ed25519: TweetNaCl reads and writes points as edwards25519", () => {
  const nacl = tweetnaclPrimitives();
  const refused = [0, 0];
  for (const vector of ofKind(parityVectors, "point", 200)) {
    const negated = [nacl.gf(), nacl.gf(), nacl.gf(), nacl.gf()] as [Float64Array, Float64Array, Float64Array, Float64Array];
    const encoding = new Uint8Array(32);
    const isPoint = nacl.unpackneg(negated, bytes(vector.in[0])) === 0;
    if (isPoint) {
      nacl.pack(encoding, negated);
    }
    refused[isPoint ? 0 : 1] += 1;
    assert.equal(isPoint ? hex(encoding) : "refused", vector.out[0], vector.in[0]);
  }
  assert.ok(0 < refused[0] && 0 < refused[1], `points and refused: ${refused}`);
});

test("keystream: every vector is the AES-128-CTR of crypto/aes", async () => {
  for (const vector of ofKind(parityVectors, "keystream", 170)) {
    const [stream, offset, length] = vector.in.slice(1).map(Number);
    const key = await importLagUploadKey(bytes(vector.in[0]));
    assert.equal(hex(await lagKeystream(key, stream, offset, length)), vector.out[0], vector.in.join(" "));
  }
  for (const vector of ofKind(parityVectors, "keystream256", 2)) {
    const [stream, offset, length] = vector.in.slice(1).map(Number);
    const key = await importLagUploadKey(bytes(vector.in[0]));
    const digest = (data: Uint8Array) => createHash("sha256").update(data).digest("hex");
    assert.equal(digest(await lagKeystream(key, stream, offset, length)), vector.out[0], vector.in.join(" "));
    // and read through the ring, across its 1 MiB chunks
    const ring = new LagKeystream(key, stream);
    const reads = [await ring.next(1), await ring.next(Math.min(65535, length - 1))];
    reads.push(await ring.next(length - ring.offset));
    assert.equal(digest(Buffer.concat(reads)), vector.out[0], `${vector.in.join(" ")}, through the ring`);
  }
});

test("upload key: base64url text is read as encoding/base64 reads it", async () => {
  const refused = [0, 0];
  for (const vector of ofKind(parityVectors, "uploadkey", 90)) {
    const want = vector.out[0];
    refused[want === "refused" ? 1 : 0] += 1;
    const what = JSON.stringify(vector.in[0]);
    if (want === "refused") {
      await assert.rejects(importLagUploadKey(vector.in[0]), undefined, what);
      continue;
    }
    // the key itself is not extractable, so its keystream speaks for it
    const keystream = await lagKeystream(await importLagUploadKey(vector.in[0]), 1, 16, 64);
    const expected = createCipheriv("aes-128-ctr", bytes(want), bytes("00000000000000010000000000000001")).update(Buffer.alloc(64));
    assert.equal(hex(keystream), hex(expected), what);
  }
  assert.ok(16 <= refused[0] && 16 <= refused[1], `read and refused: ${refused}`);
});

test("upload key: every length of key but 16 bytes is refused", async () => {
  for (let length = 0; length <= 64; length += 1) {
    if (length === 16) {
      await importLagUploadKey(new Uint8Array(length));
    } else {
      await assert.rejects(importLagUploadKey(new Uint8Array(length)), RangeError, `${length} bytes`);
    }
  }
});

test("base58: every vector is as mr-tron's base58 gives it", () => {
  for (const vector of ofKind(addressVectors, "base58", 20)) {
    assert.equal(encodeBase58(bytes(vector.in[0])), vector.out[0], vector.in[0]);
  }
  const refused = [0, 0];
  for (const vector of ofKind(addressVectors, "base58decode", 30)) {
    const decoded = decodeBase58(vector.in[0]);
    const want = vector.out[0];
    refused[want === "refused" ? 1 : 0] += 1;
    assert.equal(decoded === null ? "refused" : hex(decoded), want, JSON.stringify(vector.in[0]));
    // an address and a payment reference are 32 bytes, whatever they hold
    assert.equal(isBase58Address(vector.in[0]), want.length === 64, JSON.stringify(vector.in[0]));
    assert.equal(isValidPaymentReference(vector.in[0]), want.length === 64, JSON.stringify(vector.in[0]));
  }
  assert.ok(0 < refused[0] && 0 < refused[1], `read and refused: ${refused}`);
});

// The other tests replay the committed vectors; this one ties them to Go. The
// generator is in this module, which go loads only with connect beside sdk.
const jsDir = fileURLToPath(new URL("..", import.meta.url));
const connectAvailable = existsSync(join(jsDir, "../../connect/go.mod"));

test(
  "gen_crypto_parity.go output is current",
  { skip: !connectAvailable && "connect is not checked out beside sdk", timeout: 600_000 },
  () => {
    const root = mkdtempSync(join(tmpdir(), "urnetwork-js-gen-crypto-parity-"));
    try {
      const binary = join(root, "gen-crypto-parity");
      const env = { ...process.env, GOWORK: "off", GOMAXPROCS: "2" };
      const build = spawnSync("go", ["build", "-mod=readonly", "-o", binary, "gen_crypto_parity.go"], {
        cwd: jsDir, env, encoding: "utf8", timeout: 540_000,
      });
      assert.equal(build.status, 0, `gen_crypto_parity.go: ${build.error || ""}${build.stderr}`);
      const check = spawnSync(binary, ["-check"], { cwd: jsDir, env, encoding: "utf8", timeout: 60_000 });
      assert.equal(check.status, 0, `${check.stdout}${check.stderr}`);
      assert.match(check.stdout, /up to date/);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  },
);
