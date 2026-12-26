// The browser of a person who has only ur.io, for the journeys of the folder above: a real Chromium with a profile of its
// own, the key origin's frame and its Worker, which holds the sdk and the core, and the site's own client of it. It takes the
// requests that ../app/main.go takes, a line of JSON each, and answers them alike.
//
// The pages of ur.io that would draw the snapshots are not here: this document has the client alone, and does what
// ur.io/react's SidecarProvider.jsx and connection.js do with it. Our load balancer isn't either, so its two headers for the
// key origin and its answers to a preflight are made here.
//
//   URNETWORK_ALONE_APP      the app's config, as ../app has it
//   URNETWORK_ALONE_BROWSER  {playwright, chromium, arguments, key_origin, client, views}: playwright's module, the browser's
//                            program and what it needs here, the staged sidecar.ur.io, the folder of its client, and the sdk's
//                            js/page_views.gen.json

import {existsSync, mkdirSync, readFileSync, writeFileSync} from "node:fs";
import {extname, join} from "node:path";
import {createInterface} from "node:readline";
import {rest} from "./rest.mjs";

const config = JSON.parse(process.env.URNETWORK_ALONE_APP);
const parts = JSON.parse(process.env.URNETWORK_ALONE_BROWSER);
const {chromium} = await import(parts.playwright);
const controllers = JSON.parse(readFileSync(parts.views, "utf8"));
const domain = new URL(config.api_url).host.replace(/^api\./, "");
const pageOrigin = "https://ur." + domain;
const keyOrigin = "https://sidecar." + domain;
const passkeys = join(config.directory, "passkeys.json");
const types = {".html": "text/html", ".js": "text/javascript", ".wasm": "application/wasm"};

const say = (answer) => process.stdout.write(JSON.stringify(answer) + "\n");
const asks = new Map();
let lastAsk = 0;
// Shows a prompt of the platform's, and waits for the person.
const ask = (kind, act, subject) => new Promise((resolve) => {
  lastAsk += 1;
  asks.set(lastAsk, resolve);
  say({ask: {id: lastAsk, kind, act, subject}});
});

mkdirSync(join(config.directory, "profile"), {recursive: true});
const context = await chromium.launchPersistentContext(join(config.directory, "profile"), {executablePath: parts.chromium,
  ignoreHTTPSErrors: true, args: ["--disable-background-networking", "--no-first-run", ...(parts.arguments ?? [])]});

const file = (route, path, headers = {}) => route.fulfill({body: readFileSync(path), contentType: types[extname(path)] ?? "text/plain", headers});
await context.route(pageOrigin + "/**", (route) => {
  const {pathname} = new URL(route.request().url());
  if (pathname === "/member.html") {
    return route.fulfill({contentType: "text/html", headers: {"Content-Security-Policy": `default-src 'none'; script-src 'self'; frame-src ${keyOrigin}`},
      body: '<!doctype html><meta charset="utf-8"><title>ur.io</title><script type="module" src="/member.js"></script>'});
  }
  if (pathname === "/member.js") {
    return route.fulfill({contentType: "text/javascript",
      body: 'import {MemberSidecarClient} from "/sidecar-client.js"; window.MemberSidecarClient = MemberSidecarClient;'});
  }
  const path = join(parts.client, pathname);
  return existsSync(path) && extname(path) === ".js" ? file(route, path) : route.fulfill({status: 404});
});
await context.route(keyOrigin + "/**", (route) => {
  const path = join(parts.key_origin, new URL(route.request().url()).pathname.replace(/\/$/, "/index.html"));
  return existsSync(path) ? file(route, path) : route.fulfill({status: 404});
});
for (const service of ["api", "auth", "evs", "gkm", "sockets", "dns", "compute"]) {
  await context.route(`https://${service}.${domain}/**`, async (route) => {
    const request = route.request();
    const cors = {"Access-Control-Allow-Origin": keyOrigin, "Access-Control-Expose-Headers": "Date, DPoP-Nonce, Retry-After, Sidecar-Tls-Group"};
    const headers = await request.allHeaders();
    if (request.method() === "OPTIONS") {
      return route.fulfill({status: 204, headers: {...cors, "Access-Control-Allow-Methods": "GET, HEAD, POST, PUT, PATCH, DELETE",
        "Access-Control-Allow-Headers": headers["access-control-request-headers"] ?? "", "Access-Control-Max-Age": "600"}});
    }
    for (const name of ["host", "content-length", "connection", "accept-encoding"]) delete headers[name];
    try {
      const response = await fetch(request.url(), {method: request.method(), headers, body: request.postDataBuffer() ?? undefined, redirect: "error"});
      const body = Buffer.from(await response.arrayBuffer());
      const answered = Object.fromEntries(response.headers);
      for (const name of ["transfer-encoding", "content-encoding", "content-length"]) delete answered[name];
      await route.fulfill({status: response.status, headers: {...answered, ...cors, "Sidecar-Tls-Group": "X25519MLKEM768"}, body});
    } catch {
      await route.abort().catch(() => {});
    }
  });
}

const page = await context.newPage();
page.on("console", (message) => console.error("page:", message.text()));
page.on("pageerror", (error) => console.error("page:", error.message));
// The person's passkeys: this computer's, kept through a restart, and used only once the person said yes.
const devtools = await context.newCDPSession(page);
await devtools.send("WebAuthn.enable");
const {authenticatorId} = await devtools.send("WebAuthn.addVirtualAuthenticator", {options: {protocol: "ctap2", transport: "internal",
  hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true}});
for (const credential of existsSync(passkeys) ? JSON.parse(readFileSync(passkeys, "utf8")) : []) {
  await devtools.send("WebAuthn.addCredential", {authenticatorId, credential});
}
const keepPasskeys = async () => {
  const {credentials} = await devtools.send("WebAuthn.getCredentials", {authenticatorId});
  writeFileSync(passkeys, JSON.stringify(credentials), {mode: 0o600});
};
devtools.on("WebAuthn.credentialAdded", keepPasskeys);
devtools.on("WebAuthn.credentialAsserted", keepPasskeys);

// As auth/api.js's apiRequest: the site's own calls, with the person's sign-in.
async function api(path, args, credential) {
  const response = await fetch(config.api_url + path, {method: "POST", body: JSON.stringify(args),
    headers: {"Content-Type": "application/json", ...(credential ? {Authorization: "Bearer " + credential} : {})}});
  const text = await response.text();
  const result = text ? JSON.parse(text) : {};
  if (!response.ok || result.error) throw new Error(path + ": " + (result.error?.message ?? response.status));
  return result;
}
const signIn = () => page.evaluate(() => localStorage.getItem("by_jwt"));

let failure = "";
// connection.js, open: the frame over the page's own sign-in.
async function open() {
  await page.goto(pageOrigin + "/member.html");
  await page.waitForFunction(() => !!window.MemberSidecarClient);
  if (!await signIn()) return;
  try {
    const opened = await page.evaluate(async (keyOrigin) => {
      const client = window.member = new window.MemberSidecarClient({document, window, keyOrigin, signIn: () => localStorage.getItem("by_jwt")});
      // One ceremony of the passkey: the person's yes, and the press that it takes (kit/PresenceButtons.jsx).
      window.confirmStep = async (step) => {
        const yes = await window.askPerson("presence", step.save ?? step.ceremony?.operation ?? "", step.subject ?? "");
        if (!yes) {
          client.cancelPresence(step.session_id);
          return {ok: false, code: "cancelled"};
        }
        return new Promise((resolve) => {
          const button = document.createElement("button");
          button.id = "confirm-" + step.session_id;
          button.textContent = "Confirm";
          button.addEventListener("click", (event) => {
            button.remove();
            client.answerPresence(step, event).then(resolve, () => resolve({ok: false, code: "failed"}));
          });
          document.body.append(button);
          window.pressConfirm(button.id);
        });
      };
      client.watchPresence((step) => { if (!step.done) window.confirmStep(step); });
      // pageApprovals.js: what waits for this browser's decision, and the ceremonies that a decision or a first key takes
      window.approvals = [];
      client.addApprovalsListener(({approvals}) => { window.approvals = approvals?.items ?? []; });
      window.confirmed = async (reply) => {
        while (reply.ok && reply.presence_step?.ceremony) reply = await window.confirmStep(reply.presence_step);
        return reply.ok ? "" : reply.code;
      };
      return client.open();
    }, keyOrigin);
    failure = opened.ok === false ? opened.code : "";
  } catch (error) {
    failure = error.message;
  }
}
await page.exposeFunction("askPerson", ask);
await page.exposeFunction("pressConfirm", (id) => { page.click(`[id="${id}"]`).catch(() => {}); });

const request = async (op, fields) => {
  const reply = await page.evaluate(([op, fields]) => window.member.request(op, fields), [op, fields]);
  if (reply?.ok === false) throw new Error(op + ": " + reply.code);
  return reply;
};
const camel = (name) => name[0].toLowerCase() + name.slice(1);
const named = (params, args, what) => {
  if (args.length !== params.length) throw new Error(`${what} takes ${params.length} arguments, not ${args.length}`);
  return Object.fromEntries(params.map(({name}, i) => [name, args[i]]));
};

// The key origin's own sheet with the words, which the page can't press or read.
let sheet = null;
async function frame() {
  const is = (frame) => frame.url().startsWith(keyOrigin + "/v1/");
  for (let i = 0; i < 100 && !page.frames().some(is); i += 1) await page.waitForTimeout(100);
  return page.frames().find(is);
}
const inSheet = {
  SetUp: async (view) => {
    await page.evaluate((view) => {
      window.sheet = window.member.showWords({view, purpose: "start", language: "en", theme: "dark"});
    }, view);
    sheet = await frame();
    await sheet.getByRole("button", {name: "Set up", exact: true}).click();
    return null;
  },
  Words: async () => {
    await sheet.locator("ol li").nth(11).waitFor();
    return sheet.locator("ol li").allTextContents();
  },
  WroteDown: async () => {
    const button = sheet.getByRole("button", {name: "I wrote them down"});
    // a press in the first second after the words came isn't taken
    for (let i = 0; i < 20 && await button.isVisible(); i += 1) {
      await button.click({timeout: 1500}).catch(() => {});
      await page.waitForTimeout(500);
    }
    const {sheet: end} = await page.evaluate(() => window.sheet);
    if (end?.outcome !== "wrote_down") throw new Error("the sheet ended with " + end?.outcome);
    return null;
  },
};

const views = new Map();
const operations = {
  answer: ({view, yes = false}) => {
    asks.get(view)?.(yes);
    asks.delete(view);
    return true;
  },
  sign_up: async ({args: [form]}) => {
    const made = await api("/auth/network-create", {user_name: form.name, network_name: form.network_name, user_auth: form.address,
      password: form.password, terms: true, verify_use_numeric: true});
    return made.network.network_id;
  },
  verify: async ({args: [form]}) => {
    const verified = await api("/auth/verify", {user_auth: form.address, verify_code: form.code});
    await page.evaluate((credential) => localStorage.setItem("by_jwt", credential), verified.network.by_jwt);
    await open();
    return true;
  },
  // connection.js's snapshot, by the names that the other apps' have
  standing: async () => {
    if (failure) return {state: "unavailable", reason: failure};
    const {admission} = await page.evaluate(() => window.member.admissionStatus());
    if (admission?.state === "admitted") return {state: "ready", network_start: "started", admission};
    return {state: admission?.state ?? "", reason: admission?.state === "unenrolled" ? "not_paired" : "", network_start: admission?.network_start ?? "", admission};
  },
  open: async ({name, args = []}) => {
    const controller = camel(name);
    if (!controllers[controller]) throw new Error("the page has no screen " + name);
    // connection.js says whether the browser may start the network, not the journey
    const given = controller === "setUp" && args.length === 0 ? [true] : args;
    const {view} = await request("view_open", {controller, args: named(controllers[controller].params, given, name)});
    views.set(view.id, controller);
    return view.id;
  },
  read: async ({view}) => (await request("view_read", {view})).view.snapshot,
  act: async ({on, view, name, args = []}) => {
    if (on === "app" && name === "Pair") {
      const {auth_code: code} = await api("/auth/code-create", {uses: 1, duration_minutes: 1}, await signIn());
      const reply = await page.evaluate((code) => window.member.enroll(code), code);
      if (!reply.ok) throw new Error("enroll: " + reply.code);
      return null;
    }
    if (on) throw new Error("the page has no " + on);
    const controller = views.get(view);
    if (controller === "setUp" && inSheet[name]) return inSheet[name](view);
    const action = controllers[controller]?.actions[camel(name)];
    if (!action) throw new Error(`${controller} has no ${name} in the page`);
    const reply = await request("view_act", {view, controller, action: camel(name), args: named(action.params, args, name)});
    return reply.value ?? null;
  },
  approvals: async () => ({items: await page.evaluate(() => window.approvals)}),
  decide: ({args: [approvalId, decision]}) => page.evaluate(async ([approvalId, decision]) => {
    const item = window.approvals.find((item) => item.approval_id === approvalId);
    if (!item) return "gone";
    return window.confirmed(await window.member.decideApproval({approvalId, decision, confirmation: item.confirmation}));
  }, [approvalId, decision]),
  add_key: async () => {
    const code = await page.evaluate(async () => {
      const {ok, code, presence} = await window.member.presenceStatus();
      if (!ok || presence?.state !== "enroll") return code ?? presence?.state ?? "unavailable";
      return window.confirmed(await window.member.enrollPresence(presence));
    });
    if (code) throw new Error("the browser makes no key: " + code);
    return true;
  },
  close: async ({view}) => {
    views.delete(view);
    await request("view_close", {view});
    return true;
  },
  quit: async () => {
    await keepPasskeys();
    await context.close();
    return true;
  },
};

Object.assign(operations, rest({page, api, signIn, open, request}));

// read and standing answer once they are another value than the request's after, or its wait is over.
async function run(request) {
  const operation = operations[request.op];
  if (!operation) throw new Error("no operation " + request.op);
  const end = Date.now() + (request.wait_millis ?? 0);
  const after = JSON.stringify(request.after);
  for (;;) {
    const value = await operation(request);
    if (!["read", "standing", "approvals"].includes(request.op) || JSON.stringify(value) !== after || end <= Date.now()) return value;
    await page.waitForTimeout(100);
  }
}

await open();
for await (const line of createInterface({input: process.stdin})) {
  const request = JSON.parse(line);
  const done = run(request).then((value) => say({id: request.id, value: value ?? null}), (error) => say({id: request.id, error: error.message}));
  if (request.op === "quit") {
    await done;
    process.exit(0);
  }
}
process.exit(3);
