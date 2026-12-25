// @urnetwork/egress: the one-line local egress for agents (DESIGN-COMPUTE
// §51.13). Signed in with an agent key, it starts an HTTP proxy and a SOCKS5
// proxy on localhost whose connections leave through URnetwork, at the key's
// location and under its caps.
//
// It behaves as the Go egress in ../ does (bringyour/egress), flag for flag:
// ../conformance runs both against the same fakes. Node's standard library
// only, so `npx @urnetwork/egress` installs nothing else.
//
// The relay: the local HTTP proxy is a byte pipe to the hosted HTTPS proxy
// (TLS to `<token>.<host>:<port>`, the token in the host name being the
// proxy's only credential); the local SOCKS5 proxy answers SOCKS5 itself and
// opens each connection as a CONNECT through the hosted HTTPS proxy.

import fs from "node:fs";
import http from "node:http";
import https from "node:https";
import net from "node:net";
import tls from "node:tls";
import { parseArgs } from "node:util";
import { timingSafeEqual } from "node:crypto";

export const VERSION = "0.0.0-dev";

const MAX_HEAD_BYTES = 64 << 10;
// An API key is "urn_" and 52 more characters (server session/client_session.go).
const KEY_PATTERN = /urn_[A-Za-z0-9_-]{40,}/;

export class UsageError extends Error {}
export class RefusalError extends Error {}

export function refuseKeyInArgs(args) {
  for (const a of args) {
    const name = a.replace(/^-+/, "");
    if (KEY_PATTERN.test(a) || name === "key" || name.startsWith("key=")) {
      throw new UsageError(
        "the agent key is never read from the command line: set UR_AGENT_KEY, use --key-file, or run in a terminal to be asked for it",
      );
    }
  }
}

function env(name, fallback) {
  return Object.prototype.hasOwnProperty.call(process.env, name) ? process.env[name] : fallback;
}

export function parseConfig(args) {
  refuseKeyInArgs(args);
  let parsed;
  try {
    parsed = parseArgs({
      args,
      strict: true,
      allowPositionals: false,
      options: {
        http: { type: "string", default: env("UR_EGRESS_HTTP", "127.0.0.1:8080") },
        socks: { type: "string", default: env("UR_EGRESS_SOCKS", "127.0.0.1:1080") },
        "listen-any": { type: "boolean", default: false },
        "password-file": { type: "string", default: env("UR_EGRESS_PASSWORD_FILE", "") },
        "key-file": { type: "string", default: env("UR_AGENT_KEY_FILE", "") },
        country: { type: "string", default: env("UR_EGRESS_COUNTRY", "") },
        "location-id": { type: "string", default: env("UR_EGRESS_LOCATION_ID", "") },
        "api-url": { type: "string", default: env("UR_API_URL", "https://api.bringyour.com") },
        "ca-file": { type: "string", default: env("UR_EGRESS_CA_FILE", "") },
        version: { type: "boolean", default: false },
        help: { type: "boolean", short: "h", default: false },
      },
    });
  } catch (e) {
    throw new UsageError(e.message);
  }
  const v = parsed.values;
  let password = env("UR_EGRESS_PASSWORD", "");
  if (v["password-file"]) {
    try {
      password = fs.readFileSync(v["password-file"], "utf8").trim();
    } catch (e) {
      throw new UsageError(`the password file: ${e.message}`);
    }
  }
  return {
    httpAddr: v.http,
    socksAddr: v.socks,
    listenAny: v["listen-any"],
    password,
    keyFile: v["key-file"],
    location: { countryCode: v.country, locationId: v["location-id"] },
    apiUrl: v["api-url"],
    caFile: v["ca-file"],
    version: v.version,
    help: v.help,
  };
}

export function splitHostPort(addr) {
  const m = /^\[([^\]]+)\]:(\d+)$/.exec(addr) || /^([^:]*):(\d+)$/.exec(addr);
  if (!m) {
    throw new UsageError(`"${addr}" is not host:port`);
  }
  return { host: m[1], port: Number(m[2]) };
}

const LOOPBACK = new net.BlockList();
LOOPBACK.addSubnet("127.0.0.0", 8, "ipv4");
LOOPBACK.addAddress("::1", "ipv6");

export function isLoopback(addr) {
  const { host } = splitHostPort(addr);
  if (host === "localhost") return true;
  const kind = net.isIP(host);
  if (kind === 0) {
    // a name other than localhost could resolve anywhere
    return false;
  }
  return LOOPBACK.check(host, kind === 4 ? "ipv4" : "ipv6");
}

// Both listeners stay on localhost unless --listen-any and a password say
// otherwise (AGENT-24 step 2).
export function checkListen(cfg) {
  if (!cfg.httpAddr && !cfg.socksAddr) {
    throw new UsageError("both proxies are off: set --http or --socks");
  }
  for (const addr of [cfg.httpAddr, cfg.socksAddr]) {
    if (!addr || isLoopback(addr)) continue;
    if (!cfg.listenAny) {
      throw new UsageError(
        `${addr} is beyond localhost: add --listen-any and set a password (UR_EGRESS_PASSWORD or --password-file)`,
      );
    }
    if (!cfg.password) {
      throw new UsageError(
        `${addr} is beyond localhost: --listen-any needs a password (UR_EGRESS_PASSWORD or --password-file)`,
      );
    }
  }
}

export async function readKey(keyFile) {
  if (keyFile) {
    let key;
    try {
      key = fs.readFileSync(keyFile, "utf8").trim();
    } catch (e) {
      throw new UsageError(`the key file: ${e.message}`);
    }
    if (!key) throw new UsageError("the key file is empty");
    return key;
  }
  const fromEnv = (process.env.UR_AGENT_KEY || "").trim();
  if (fromEnv) return fromEnv;
  if (process.stdin.isTTY) return promptKey();
  throw new UsageError("no agent key: set UR_AGENT_KEY, use --key-file, or run in a terminal to be asked for it");
}

function promptKey() {
  return new Promise((resolve, reject) => {
    process.stderr.write("Agent key: ");
    const stdin = process.stdin;
    stdin.setRawMode(true);
    stdin.resume();
    let key = "";
    const done = (err) => {
      stdin.setRawMode(false);
      stdin.pause();
      stdin.removeListener("data", onData);
      process.stderr.write("\n");
      if (err) reject(err);
      else if (!key.trim()) reject(new UsageError("no agent key was entered"));
      else resolve(key.trim());
    };
    const onData = (chunk) => {
      for (const c of chunk.toString("utf8")) {
        if (c === "\r" || c === "\n") return done();
        if (c === "\u0003") return done(new UsageError("no agent key was entered"));
        if (c === "\u007f") key = key.slice(0, -1);
        else key += c;
      }
    };
    stdin.on("data", onData);
  });
}

function extraCa(caFile) {
  if (!caFile) return undefined;
  let pem;
  try {
    pem = fs.readFileSync(caFile, "utf8");
  } catch (e) {
    throw new UsageError(`the CA file: ${e.message}`);
  }
  if (!pem.includes("-----BEGIN CERTIFICATE-----")) throw new UsageError("the CA file holds no PEM certificate");
  return [...tls.rootCertificates, pem];
}

// The sign-in. TODO(track A, server branch feat/agents-accounts-1218): agent
// keys add caps, allowed locations, an expiry, revoke and a payment cap to
// today's `urn_` API key; the server enforces them on these requests. When the
// key's allowed locations can be read, refuse a location the key doesn't allow
// here, and default to the key's own. Until then this is the stub: today's
// `urn_` key as a bearer on the api, as Go's APIKeySignIn.
export class ApiKeySignIn {
  constructor({ apiUrl, key, ca }) {
    this.apiUrl = apiUrl;
    this.key = key;
    this.ca = ca;
  }

  post(path, body) {
    const url = new URL(path.replace(/^\//, ""), this.apiUrl.endsWith("/") ? this.apiUrl : this.apiUrl + "/");
    const data = Buffer.from(JSON.stringify(body));
    const mod = url.protocol === "https:" ? https : http;
    return new Promise((resolve, reject) => {
      const req = mod.request(
        url,
        {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Content-Length": data.length,
            Authorization: `Bearer ${this.key}`,
            "User-Agent": `urnetwork-egress/${VERSION}`,
          },
          ca: this.ca,
          timeout: 60000,
        },
        (res) => {
          const chunks = [];
          let n = 0;
          res.on("data", (c) => {
            n += c.length;
            if (n <= 1 << 20) chunks.push(c);
          });
          res.on("end", () => {
            const status = res.statusCode;
            if (status === 401 || status === 403) {
              return reject(
                new RefusalError(`the api refused the key (HTTP ${status}): it may be revoked, expired or mistyped`),
              );
            }
            if (status === 402) {
              return reject(new RefusalError("the api answered 402: the key's network needs a plan or a top-up for this"));
            }
            if (status !== 200) return reject(new Error(`the api answered HTTP ${status}`));
            try {
              resolve(JSON.parse(Buffer.concat(chunks).toString("utf8")));
            } catch (e) {
              reject(new Error(`the api's answer is not json: ${e.message}`));
            }
          });
          res.on("error", reject);
        },
      );
      req.on("timeout", () => req.destroy(new Error("the api did not answer in time")));
      req.on("error", (e) => reject(e instanceof RefusalError ? e : new Error(`the api did not answer: ${e.message}`)));
      req.end(data);
    });
  }

  async createProxy(location) {
    let state;
    if (location.locationId) {
      state = { location: { connect_location_id: { location_id: location.locationId } } };
    } else if (location.countryCode) {
      state = { country_code: location.countryCode.toLowerCase() };
    } else {
      state = { location: { connect_location_id: { best_available: true } } };
    }
    const result = await this.post("/network/auth-client", {
      description: "egress",
      device_spec: `urnetwork-egress/${VERSION}`,
      proxy_config: { initial_device_state: state },
    });
    const e = result.error;
    if (e) {
      if (e.upgrade_required) {
        throw new RefusalError("the api refused the proxy: the network's plan doesn't allow another one (upgrade_required)");
      }
      if (e.client_limit_exceeded) {
        throw new RefusalError(
          "the api refused the proxy: the network is at its proxy or client limit (client_limit_exceeded); remove one and try again",
        );
      }
      throw new RefusalError(e.message ? `the api refused the proxy: ${e.message}` : "the api refused the proxy");
    }
    const p = result.proxy_config_result;
    if (!p || !p.https_proxy_url) throw new Error("the api created no proxy");
    return { clientId: p.client_id || result.client_id, httpsProxyUrl: p.https_proxy_url };
  }

  async removeProxy(proxy) {
    if (!proxy || !proxy.clientId) return;
    const result = await this.post("/network/remove-client", { client_id: proxy.clientId });
    if (result.error) throw new Error(`the api did not remove the proxy: ${result.error.message}`);
  }
}

function locationText(location) {
  if (location.locationId) return `location ${location.locationId}`;
  if (location.countryCode) return `country ${location.countryCode.toUpperCase()}`;
  return "best available location";
}

// Reads exact byte counts and heads from a socket, then hands the socket on.
class Reader {
  constructor(socket) {
    this.socket = socket;
    this.buffer = Buffer.alloc(0);
    this.waiter = null;
    this.ended = false;
    this.onData = (c) => {
      this.buffer = Buffer.concat([this.buffer, c]);
      this.wake();
    };
    this.onEnd = () => {
      this.ended = true;
      this.wake();
    };
    socket.on("data", this.onData);
    socket.on("end", this.onEnd);
    socket.on("close", this.onEnd);
    socket.resume();
  }

  wake() {
    const w = this.waiter;
    if (w) {
      this.waiter = null;
      w();
    }
  }

  async until(pred) {
    for (;;) {
      const n = pred(this.buffer);
      if (n >= 0) {
        const out = this.buffer.subarray(0, n);
        this.buffer = this.buffer.subarray(n);
        return out;
      }
      if (this.ended) throw new Error("closed");
      await new Promise((resolve) => (this.waiter = resolve));
    }
  }

  exact(n) {
    return this.until((b) => (b.length >= n ? n : -1));
  }

  head() {
    return this.until((b) => {
      const i = b.indexOf("\r\n\r\n");
      if (i >= 0) return i + 4;
      if (b.length > MAX_HEAD_BYTES) throw new Error("head too large");
      return -1;
    });
  }

  // stop reading; return what was read but not taken
  release() {
    this.socket.removeListener("data", this.onData);
    this.socket.removeListener("end", this.onEnd);
    this.socket.removeListener("close", this.onEnd);
    this.socket.pause();
    const rest = this.buffer;
    this.buffer = Buffer.alloc(0);
    return rest;
  }
}

function openUpstream(upstream) {
  return new Promise((resolve, reject) => {
    const options = { host: upstream.host, port: upstream.port, ca: upstream.ca, minVersion: "TLSv1.2" };
    if (!net.isIP(upstream.host)) options.servername = upstream.host;
    const s = tls.connect(options, () => {
      s.removeListener("error", reject);
      resolve(s);
    });
    s.setTimeout(30000, () => s.destroy(new Error("timeout")));
    s.once("error", reject);
  }).then((s) => {
    s.setTimeout(0);
    return s;
  });
}

function pipe(a, b, aRest) {
  a.on("error", () => b.destroy());
  b.on("error", () => a.destroy());
  if (aRest && aRest.length) b.write(aRest);
  a.pipe(b);
  b.pipe(a);
  a.resume();
  b.resume();
}

function passwordMatches(want, got) {
  const a = Buffer.from(want);
  const b = Buffer.from(got);
  return a.length === b.length && timingSafeEqual(a, b);
}

function basicPassword(value) {
  const m = /^\s*basic\s+(\S+)\s*$/i.exec(value);
  if (!m) return null;
  const text = Buffer.from(m[1], "base64").toString("utf8");
  const i = text.indexOf(":");
  return i < 0 ? null : text.slice(i + 1);
}

async function handleHttp(conn, upstream, password, logf) {
  conn.on("error", () => {});
  let first = null;
  if (password) {
    const reader = new Reader(conn);
    let head;
    try {
      conn.setTimeout(30000, () => conn.destroy());
      head = (await reader.head()).toString("latin1");
      conn.setTimeout(0);
    } catch {
      conn.destroy();
      return;
    }
    const lines = head.split("\r\n");
    let authorized = false;
    const kept = [];
    lines.forEach((line, i) => {
      const m = i > 0 && /^proxy-authorization\s*:(.*)$/i.exec(line);
      if (m) {
        const got = basicPassword(m[1]);
        if (got !== null && passwordMatches(password, got)) authorized = true;
        // never forwarded: the password is for this egress only
        return;
      }
      kept.push(line);
    });
    if (!authorized) {
      conn.end(
        'HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm="urnetwork-egress"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n',
      );
      return;
    }
    first = Buffer.concat([Buffer.from(kept.join("\r\n"), "latin1"), reader.release()]);
  } else {
    conn.pause();
  }
  let up;
  try {
    up = await openUpstream(upstream);
  } catch (e) {
    logf(`http: the hosted proxy did not answer: ${e.message}`);
    conn.end("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
    return;
  }
  pipe(conn, up, first);
}

function socksReply(conn, code) {
  conn.write(Buffer.from([5, code, 0, 1, 0, 0, 0, 0, 0, 0]));
}

async function handleSocks(conn, upstream, password, logf) {
  conn.on("error", () => {});
  conn.setTimeout(60000, () => conn.destroy());
  const r = new Reader(conn);
  try {
    const greeting = await r.exact(2);
    if (greeting[0] !== 5) return conn.destroy();
    const methods = await r.exact(greeting[1]);
    const want = password ? 0x02 : 0x00;
    if (!methods.includes(want)) {
      conn.end(Buffer.from([5, 0xff]));
      return;
    }
    conn.write(Buffer.from([5, want]));
    if (password) {
      const h = await r.exact(2);
      if (h[0] !== 1) return conn.destroy();
      await r.exact(h[1]);
      const plen = (await r.exact(1))[0];
      const got = (await r.exact(plen)).toString("utf8");
      if (!passwordMatches(password, got)) {
        conn.end(Buffer.from([1, 1]));
        return;
      }
      conn.write(Buffer.from([1, 0]));
    }
    const req = await r.exact(4);
    if (req[0] !== 5) return conn.destroy();
    let host;
    if (req[3] === 1) {
      host = Array.from(await r.exact(4)).join(".");
    } else if (req[3] === 4) {
      const b = await r.exact(16);
      const parts = [];
      for (let i = 0; i < 16; i += 2) parts.push(b.readUInt16BE(i).toString(16));
      host = parts.join(":");
    } else if (req[3] === 3) {
      const n = (await r.exact(1))[0];
      host = (await r.exact(n)).toString("utf8");
    } else {
      socksReply(conn, 0x08);
      return conn.end();
    }
    const port = (await r.exact(2)).readUInt16BE(0);
    if (req[1] !== 1) {
      // BIND and UDP ASSOCIATE are not carried
      socksReply(conn, 0x07);
      return conn.end();
    }
    const target = net.isIP(host) === 6 ? `[${host}]:${port}` : `${host}:${port}`;
    let up;
    try {
      up = await openUpstream(upstream);
    } catch (e) {
      logf(`socks5: the hosted proxy did not answer: ${e.message}`);
      socksReply(conn, 0x01);
      return conn.end();
    }
    up.on("error", () => {});
    up.write(`CONNECT ${target} HTTP/1.1\r\nHost: ${target}\r\n\r\n`);
    const ur = new Reader(up);
    let status;
    try {
      const head = (await ur.head()).toString("latin1");
      status = head.split("\r\n")[0].split(" ")[1];
    } catch {
      socksReply(conn, 0x01);
      up.destroy();
      return conn.end();
    }
    if (status !== "200") {
      socksReply(conn, status === "502" || status === "504" ? 0x04 : status === "403" || status === "407" ? 0x05 : 0x01);
      up.destroy();
      return conn.end();
    }
    socksReply(conn, 0x00);
    conn.setTimeout(0);
    const upRest = ur.release();
    if (upRest.length) conn.write(upRest);
    pipe(conn, up, r.release());
  } catch {
    conn.destroy();
  }
}

function listen(server, addr) {
  const { host, port } = splitHostPort(addr);
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(port, host, () => {
      server.removeListener("error", reject);
      resolve(server.address());
    });
  });
}

function addrText(a) {
  return a.family === "IPv6" || a.family === 6 ? `[${a.address}]:${a.port}` : `${a.address}:${a.port}`;
}

// Run signs in, creates the hosted proxy, serves both local proxies until
// `stopped` resolves, then removes the hosted proxy.
export async function run(cfg, { signIn, ca, logf, ready, stopped }) {
  checkListen(cfg);
  const servers = [];
  const closeAll = () => servers.forEach((s) => s.close());
  let httpServer = null;
  let socksServer = null;
  const bound = {};
  const handlers = {};
  try {
    if (cfg.httpAddr) {
      httpServer = net.createServer({ pauseOnConnect: true }, (c) => handlers.http(c));
      servers.push(httpServer);
      bound.http = addrText(await listen(httpServer, cfg.httpAddr));
    }
    if (cfg.socksAddr) {
      socksServer = net.createServer((c) => handlers.socks(c));
      servers.push(socksServer);
      bound.socks = addrText(await listen(socksServer, cfg.socksAddr));
    }
  } catch (e) {
    closeAll();
    throw e;
  }
  let proxy;
  try {
    proxy = await signIn.createProxy(cfg.location);
  } catch (e) {
    closeAll();
    throw e;
  }
  const removeProxy = async () => {
    try {
      await signIn.removeProxy(proxy);
    } catch (e) {
      logf(
        `the hosted proxy was not removed (${e.message}); it is removed after about 30 days unused, or remove it at ur.io/app/proxies`,
      );
    }
  };
  let upstream;
  try {
    const u = new URL(proxy.httpsProxyUrl);
    if (u.protocol !== "https:" || !u.hostname) throw new Error();
    upstream = { host: u.hostname.replace(/^\[|\]$/g, ""), port: Number(u.port || 443), ca };
  } catch {
    closeAll();
    await removeProxy();
    throw new Error("the api gave a proxy address the egress can't use");
  }
  const password = cfg.password || "";
  handlers.http = (c) => handleHttp(c, upstream, password, logf);
  handlers.socks = (c) => handleSocks(c, upstream, password, logf);
  if (ready) ready(bound);
  await stopped;
  closeAll();
  await removeProxy();
}

const USAGE = `egress: an HTTP and a SOCKS5 proxy on localhost, leaving through URnetwork.

The agent key is read from UR_AGENT_KEY, from --key-file (or UR_AGENT_KEY_FILE),
or from the terminal; never from the command line.

  --http ADDR          the HTTP proxy's address (default 127.0.0.1:8080; empty: off)
  --socks ADDR         the SOCKS5 proxy's address (default 127.0.0.1:1080; empty: off)
  --listen-any         allow addresses beyond localhost; needs a password
  --password-file F    a file holding the local password (or UR_EGRESS_PASSWORD)
  --key-file F         a file holding the agent key
  --country CC         exit in this country, by its two-letter code
  --location-id ID     exit at this location id
  --api-url URL        the URnetwork api (default https://api.bringyour.com)
  --ca-file F          extra CA certificates (PEM) to trust for the api and the hosted proxy
  --version            print the version
`;

export async function main(args) {
  const logf = (m) => process.stderr.write(`egress: ${m}\n`);
  let cfg;
  try {
    cfg = parseConfig(args);
    if (cfg.help) {
      process.stderr.write(USAGE);
      return 0;
    }
    if (cfg.version) {
      process.stderr.write(`urnetwork-egress ${VERSION}\n`);
      return 0;
    }
    // check the addresses before the key is used, so a refused start creates nothing
    checkListen(cfg);
  } catch (e) {
    logf(e.message);
    return 2;
  }
  let key;
  let ca;
  try {
    key = await readKey(cfg.keyFile);
    ca = extraCa(cfg.caFile);
  } catch (e) {
    logf(e.message);
    return 2;
  }
  const signIn = new ApiKeySignIn({ apiUrl: cfg.apiUrl, key, ca });
  let stop;
  const stopped = new Promise((resolve) => (stop = resolve));
  process.once("SIGINT", stop);
  process.once("SIGTERM", stop);
  try {
    await run(cfg, {
      signIn,
      ca,
      logf,
      stopped,
      ready: (b) => {
        if (b.http) logf(`HTTP proxy on http://${b.http}`);
        if (b.socks) logf(`SOCKS5 proxy on socks5h://${b.socks}`);
        logf(`leaving through URnetwork, ${locationText(cfg.location)}; Ctrl-C stops and removes the hosted proxy`);
      },
    });
  } catch (e) {
    logf(e.message);
    return e instanceof RefusalError ? 3 : 1;
  }
  return 0;
}
