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
const { ed25519WebCryptoMayDiffer, verifyEd25519, verifyEd25519Sliced } = await import("../src/lag/feed.ts");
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

test("Ed25519: WebCrypto is left the points edwards25519 finds canonical and not of small order", () => {
  const seen = new Set<string>();
  for (const vector of ofKind(parityVectors, "point", 200)) {
    if (vector.out[0] === "refused") {
      continue;
    }
    const [, order, encoding] = vector.out;
    seen.add(`${order}, ${encoding}`);
    const want = order === "small order" || encoding === "non-canonical";
    assert.equal(ed25519WebCryptoMayDiffer(bytes(vector.in[0])), want, `${vector.in[0]}: ${order}, ${encoding}`);
  }
  assert.deepEqual([...seen].sort(), [
    "not small order, canonical",
    "not small order, non-canonical",
    "small order, canonical",
    "small order, non-canonical",
  ]);
});

// Every Ed25519 vector, of Go's and published, with the message whole.
const ed25519Cases = () => [
  ...ofKind(parityVectors, "ed25519", 150).map((vector) => ({ vector, message: bytes(vector.in[1]) })),
  ...ofKind(parityVectors, "ed25519long", 6).map((vector) => {
    const unit = bytes(vector.in[1]);
    return { vector, message: Uint8Array.from({ length: Number(vector.in[2]) }, (_, i) => unit[i % unit.length]) };
  }),
  ...["sign.input", "wycheproof", "speccheck"].flatMap((kind) =>
    ofKind(publishedVectors, kind, 12).map((vector) => ({ vector, message: bytes(vector.in[1]) })),
  ),
].map(({ vector, message }) => ({
  what: `${vector.kind} ${vector.note ?? ""}: ${vector.in.join(" ").slice(0, 400)}`,
  key: bytes(vector.in[0]),
  message,
  signature: bytes(vector.in.at(-1)!),
  valid: vector.out[0] === "valid",
}));

// Points by TweetNaCl's arithmetic, for the WebCrypto stubs below.
type Point = [Float64Array, Float64Array, Float64Array, Float64Array];
const nacl = tweetnaclPrimitives();
const neutralEncoding = `01${"00".repeat(31)}`;
const groupOrder = (1n << 252n) + 27742317777372353535851937790883648493n;
const fieldPrime = (1n << 255n) - 19n;
const valueOf = (data: Uint8Array) => data.reduceRight((n, b) => (n << 8n) | BigInt(b), 0n);
const littleEndian = (n: bigint) => Uint8Array.from({ length: 32 }, (_, i) => Number((n >> BigInt(8 * i)) & 0xffn));
const newPoint = (): Point => [nacl.gf(), nacl.gf(), nacl.gf(), nacl.gf()];
const encodePoint = (p: Point) => {
  const out = new Uint8Array(32);
  nacl.pack(out, p);
  return hex(out);
};
// -P of the encoding of P, or null when it is no point
const negatedPoint = (encoding: Uint8Array): Point | null => {
  const p = newPoint();
  return nacl.unpackneg(p, encoding) === 0 ? p : null;
};
// [s]P by TweetNaCl's ladder, as its scalarmult does it, leaving P as it was
const multiply = (p: Point, s: Uint8Array): Point => {
  const out = newPoint();
  nacl.set25519(out[1], nacl.gf1);
  nacl.set25519(out[2], nacl.gf1);
  const q = newPoint();
  p.forEach((coordinate, i) => nacl.set25519(q[i], coordinate));
  for (let i = 255; 0 <= i; i -= 1) {
    const b = (s[i >> 3] >> (i & 7)) & 1;
    nacl.cswap(out, q, b);
    nacl.add(q, out);
    nacl.add(out, out);
    nacl.cswap(out, q, b);
  }
  return out;
};
const basePoint = (): Point => {
  const p = newPoint();
  nacl.set25519(p[0], nacl.X);
  nacl.set25519(p[1], nacl.Y);
  nacl.set25519(p[2], nacl.gf1);
  nacl.M(p[3], nacl.X, nacl.Y);
  return p;
};
// whether [L]P is the neutral element, for the point an encoding is of
const ofPrimeOrder = (encoding: Uint8Array) => {
  const p = negatedPoint(encoding);
  return p !== null && encodePoint(multiply(p, littleEndian(groupOrder))) === neutralEncoding;
};
// whether [8]P is, remembered, since the cases share keys and R
const smallOrders = new Map<string, boolean>();
const ofSmallOrder = (encoding: Uint8Array) => {
  let smallOrder = smallOrders.get(hex(encoding));
  if (smallOrder === undefined) {
    const p = negatedPoint(encoding);
    if (p !== null) {
      for (let i = 0; i < 3; i += 1) {
        nacl.add(p, p);
      }
    }
    smallOrder = p !== null && encodePoint(p) === neutralEncoding;
    smallOrders.set(hex(encoding), smallOrder);
  }
  return smallOrder;
};
// whether y, without the sign bit, is p or more
const pastPrime = (encoding: Uint8Array) => fieldPrime <= (valueOf(encoding) & ((1n << 255n) - 1n));

// the fixed DER prefix of a raw Ed25519 public key
const ed25519Spki = Buffer.from("302a300506032b6570032100", "hex");

// node:crypto's one-shot verify, OpenSSL's equation without the cofactor, as Go
// has it; node refuses small order points there too from 24.19.0, which the
// stubs that use it refuse first, so they answer alike on every node
const opensslAnswer = (key: Uint8Array, message: Uint8Array, signature: Uint8Array) => {
  try {
    return opensslVerify(null, message, createPublicKey({ key: Buffer.concat([ed25519Spki, key]), format: "der", type: "spki" }), signature);
  } catch {
    return false;
  }
};

type Ed25519Answer = (key: Uint8Array, message: Uint8Array, signature: Uint8Array) => boolean;

/** A WebCrypto whose Ed25519 verifies by `answer`, counting what it is asked to verify. */
const webCryptoStub = (answer: Ed25519Answer) => {
  const stub = { asked: 0, subtle: {} as SubtleCrypto };
  stub.subtle = {
    importKey: async (format: string, keyData: Uint8Array, algorithm: { name: string }, extractable: boolean, usages: string[]) => {
      assert.deepEqual([format, algorithm.name, extractable, usages], ["raw", "Ed25519", false, ["verify"]]);
      return { raw: new Uint8Array(keyData) };
    },
    verify: async (algorithm: { name: string }, key: { raw: Uint8Array }, signature: Uint8Array, data: Uint8Array) => {
      assert.equal(algorithm.name, "Ed25519");
      stub.asked += 1;
      return answer(key.raw, new Uint8Array(data), new Uint8Array(signature));
    },
  } as unknown as SubtleCrypto;
  return stub;
};

test("Ed25519: with a WebCrypto that refuses small order points, as node's from 24.19.0, every answer is crypto/ed25519's", async () => {
  // a key or R of small order is refused, and the rest answered as Go
  const refusesSmallOrder: Ed25519Answer = (key, message, signature) =>
    !ofSmallOrder(key) && !ofSmallOrder(signature.subarray(0, 32)) && opensslAnswer(key, message, signature);
  const stub = webCryptoStub(refusesSmallOrder);
  const counts = { differs: 0, toWebCrypto: 0, toTweetnacl: 0 };
  for (const { what, key, message, signature, valid } of ed25519Cases()) {
    // what the verifier must ask WebCrypto: a key and signature of their
    // lengths, S in range, and a key and R that are points of no small order,
    // written canonically, or not points at all
    const toWebCrypto =
      key.length === 32 &&
      signature.length === 64 &&
      valueOf(signature.subarray(32)) < groupOrder &&
      [key, signature.subarray(0, 32)].every((encoding) => !ofSmallOrder(encoding) && !pastPrime(encoding));
    counts[toWebCrypto ? "toWebCrypto" : "toTweetnacl"] += 1;
    counts.differs += refusesSmallOrder(key, message, signature) === valid ? 0 : 1;
    const asked = stub.asked;
    assert.equal(await verifyEd25519(key, message, signature, { subtle: stub.subtle }), valid, what);
    assert.equal(asked < stub.asked, toWebCrypto, `asked WebCrypto: ${what}`);
  }
  // the stub refuses some that Go takes, and the verifier uses it for the most
  assert.ok(19 <= counts.differs && counts.toTweetnacl < counts.toWebCrypto, JSON.stringify(counts));
});

test("Ed25519: a WebCrypto that checks the equation with the cofactor, or wants the prime order subgroup, is not used", async () => {
  // [8]([S]B - [k]A - R) is the neutral element
  const cofactored: Ed25519Answer = (key, message, signature) => {
    const minusA = negatedPoint(key);
    const minusR = negatedPoint(signature.subarray(0, 32));
    if (minusA === null || minusR === null || groupOrder <= valueOf(signature.subarray(32))) {
      return false;
    }
    const k = new Uint8Array(createHash("sha512").update(signature.subarray(0, 32)).update(key).update(message).digest());
    nacl.reduce(k);
    const sum = multiply(basePoint(), signature.subarray(32));
    nacl.add(sum, multiply(minusA, k.subarray(0, 32)));
    nacl.add(sum, minusR);
    for (let i = 0; i < 3; i += 1) {
      nacl.add(sum, sum);
    }
    return encodePoint(sum) === neutralEncoding;
  };
  // a key or R with a part of small order is refused
  const primeOrder: Ed25519Answer = (key, message, signature) =>
    ofPrimeOrder(key) && ofPrimeOrder(signature.subarray(0, 32)) && opensslAnswer(key, message, signature);
  // the vectors where the two rules matter: points of mixed order
  const cases = ed25519Cases().filter(({ what }) => /^(ed25519 mixed order|speccheck)/.test(what));
  assert.ok(40 <= cases.length, `${cases.length} cases`);
  for (const [rule, answer] of [
    ["cofactored", cofactored],
    ["prime order", primeOrder],
  ] as const) {
    const stub = webCryptoStub(answer);
    let differs = false;
    for (const { what, key, message, signature, valid } of cases) {
      // one case the rule answers otherwise for is enough, and each costs
      differs ||= answer(key, message, signature) !== valid;
      assert.equal(await verifyEd25519(key, message, signature, { subtle: stub.subtle }), valid, `${rule}: ${what}`);
    }
    assert.ok(differs, `${rule} answers as Go on every case`);
  }
});

test("Ed25519: fresh signatures, whole and changed, verify as OpenSSL verifies them", async (t) => {
  const { next, below } = paritySource(t);
  // the fixed DER prefix of a raw Ed25519 seed
  const pkcs8 = Buffer.from("302e020100300506032b657004220420", "hex");
  const accepted = [0, 0];
  for (let round = 0; round < 60; round += 1) {
    const privateKey = createPrivateKey({ key: Buffer.concat([pkcs8, next(32)]), format: "der", type: "pkcs8" });
    const publicKey = new Uint8Array(createPublicKey(privateKey).export({ format: "der", type: "spki" }).subarray(ed25519Spki.length));
    const message = next(below(700));
    const signature = new Uint8Array(opensslSign(null, message, privateKey));
    // one bit of the key, of the message or of the signature, or none
    const parts = [publicKey, message, signature];
    const part = parts[round % 4];
    if (part !== undefined && 0 < part.length) {
      const bit = below(8 * part.length);
      part[bit >> 3] ^= 1 << (bit & 7);
    }
    const key = createPublicKey({ key: Buffer.concat([ed25519Spki, publicKey]), format: "der", type: "spki" });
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
