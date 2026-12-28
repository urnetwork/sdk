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
//                            js/page_views.gen.json. account has the site's own sdk.wasm and what goes with it (account.mjs)

import {existsSync, mkdirSync, mkdtempSync, readFileSync} from "node:fs";
import {extname, join} from "node:path";
import {createInterface} from "node:readline";
import {left} from "./left.mjs";
import {rest} from "./rest.mjs";
import {accountPages} from "./account.mjs";
import {keyOriginSheets} from "./sheets.mjs";
import {serveFiles} from "./served.mjs";

const config = JSON.parse(process.env.URNETWORK_ALONE_APP);
const parts = JSON.parse(process.env.URNETWORK_ALONE_BROWSER);
const {chromium} = await import(parts.playwright);
const controllers = JSON.parse(readFileSync(parts.views, "utf8"));
const domain = new URL(config.api_url).host.replace(/^api\./, "");
// ur.io's own two origins, since a passkey counts for no other name. Every request for them is answered from our files below, and
// nothing of the real site's is asked
const pageOrigin = "https://ur.io";
const keyOrigin = "https://sidecar.ur.io";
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

// A page of another company's that the person goes to by a link of ours: the address that it sends them back to, "" where they left it.
const browse = (address) => new Promise((resolve) => {
  lastAsk += 1;
  asks.set(lastAsk, (yes, back) => resolve(yes && back || ""));
  say({ask: {id: lastAsk, kind: "browser", act: address}});
});

mkdirSync(join(config.directory, "profile"), {recursive: true});
// Chromium has a socket in its folder for passing files, whose path the system takes only up to 108 bytes: a journey's name fills them
const passing = mkdtempSync("/tmp/page-");
const browserArguments = await serveFiles({directory: passing, origins: [pageOrigin, keyOrigin], servers: [config.platform_url, config.api_url], given: parts.arguments ?? [],
  pathOf: (origin, path) => origin === keyOrigin ? join(parts.key_origin, path) : path === "/sdk.wasm" ? parts.account?.sdk : undefined});
const context = await chromium.launchPersistentContext(join(config.directory, "profile"), {acceptDownloads: true, executablePath: parts.chromium,
  env: {...process.env, TMPDIR: passing}, ignoreHTTPSErrors: true, args: ["--disable-background-networking", "--no-first-run", ...browserArguments]});

const file = (route, path, headers = {}) => route.fulfill({body: readFileSync(path), contentType: types[extname(path)] ?? "text/plain", headers});
await context.route(/^https?:\/\/([^/]+\.)?ur\.io[:/]/, (route) => route.abort());
await context.route(pageOrigin + "/**", (route) => {
  const {pathname} = new URL(route.request().url());
  if (pathname === "/member.html") {
    return route.fulfill({contentType: "text/html", headers: {"Content-Security-Policy": `default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; connect-src 'self' https://*.${domain} wss://*.${domain}; frame-src ${keyOrigin}`},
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
  // where a connected service sends the person back to, by nginx's rule (mmm/nginx/nginx.conf.j2)
  const pathname = new URL(route.request().url()).pathname.replace(/^\/(v1\/cloud-return|cb\/[a-z][a-z0-9-]{0,63})$/, "/v1/cloud-return.html");
  const path = join(parts.key_origin, pathname.replace(/\/$/, "/index.html"));
  if (extname(path) === ".wasm") return route.continue();
  return existsSync(path) ? file(route, path) : route.fulfill({status: 404});
});
for (const service of ["api", "auth", "evs", "gkm", "sockets", "dns", "compute"]) {
  await context.route(`https://${service}.${domain}/**`, async (route) => {
    const request = route.request();
    const from = request.headers().origin;
    const cors = {"Access-Control-Allow-Origin": from === pageOrigin ? pageOrigin : keyOrigin, "Access-Control-Expose-Headers": "Date, DPoP-Nonce, Retry-After, Sidecar-Tls-Group"};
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
page.on("crash", () => console.error("page: it crashed"));
context.on("close", () => console.error("page: the browser has ended"));
// its own last lines, which a message to support can take along
const pageLines = ["the page opened"];
page.on("console", (message) => {
  console.error("page:", message.text());
  pageLines.push(message.text());
});
page.on("pageerror", (error) => console.error("page:", error.message));
// what the page asked for and didn't get, without what stands behind the ?
context.on("requestfailed", (request) => console.error("page: no answer:", request.method(), request.url().split("?")[0], request.failure()?.errorText));
context.on("response", (response) => { if (response.status() >= 400) console.error("page:", response.status(), response.request().method(), response.url().split("?")[0]); });
// The person's passkeys are this computer's, and used only once the person said yes.
const {frame, overPage, pressIn, confirmIn, follow, addKey, login, keepPasskeys} = await keyOriginSheets({context, page, keyOrigin, ask,
  passkeys: join(config.directory, "passkeys.json")});

// fetch, which says why nothing answered.
const reach = (url, options) => fetch(url, options).catch((error) => { throw new Error(`${new URL(url).pathname}: ${error.message}: ${error.cause?.code ?? ""} ${error.cause?.message ?? ""}`); });
// As auth/api.js's apiRequest: the site's own calls, with the person's sign-in.
async function api(path, args, credential) {
  const response = await reach(config.api_url + path, {method: "POST", body: JSON.stringify(args),
    headers: {"Content-Type": "application/json", ...(credential ? {Authorization: "Bearer " + credential} : {})}});
  const text = await response.text();
  const result = text ? JSON.parse(text) : {};
  if (!response.ok || result.error) throw new Error(path + ": " + (result.error?.message ?? response.status));
  return result;
}
const signIn = () => page.evaluate(() => localStorage.getItem("by_jwt"));

// The screens whose controllers run in the site's own sdk, by their view.
const accountViews = new Map();
let account;

let failure = "";
// the member client is there: only while the shell is open, as sidecar/section.jsx draws its pages
let isMember = false;
async function open() {
  await page.goto(pageOrigin + "/member.html");
  await page.waitForFunction(() => !!window.MemberSidecarClient);
  isMember = false;
  await followShell(true);
}
let following = Promise.resolve();
const followShell = (ask = false) => (following = following.catch(() => {}).then(async () => {
  const isOpen = !!await signIn() && await account.shellIsOpen(ask);
  if (isOpen === isMember) return;
  isMember = isOpen;
  await account.shellIs(isOpen, accountViews);
  if (isOpen) return openMember();
  await page.evaluate(() => { window.member?.close(); window.member = undefined; });
  views.clear();
  sheet = null;
}));
// connection.js, open: the frame over the page's own sign-in.
async function openMember() {
  try {
    const opened = await page.evaluate(async (keyOrigin) => {
      const client = window.member = new window.MemberSidecarClient({document, window, keyOrigin, signIn: () => localStorage.getItem("by_jwt")});
      // pageApprovals.js: what waits for this browser's decision
      window.approvals = [];
      // connection.js: the person had the page's program start anew
      window.askedAnew = false;
      client.watchMemberAccess((available, restart, asked) => { if (!available && asked) window.askedAnew = true; });
      client.addApprovalsListener(({approvals}) => { window.approvals = approvals?.items ?? []; });
      return client.open();
    }, keyOrigin);
    failure = opened.ok === false ? opened.code : "";
    await follow();
  } catch (error) {
    failure = error.message;
  }
}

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
// Lays the sheet of a set-up that is open, as setup/SetUp.jsx does: the purpose is by what its snapshot says.
const layWords = async (view, purpose) => {
  await page.evaluate(([view, purpose]) => {
    window.sheet = window.member.showWords({view, purpose, language: "en", theme: "dark"});
  }, [view, purpose]);
  sheet = await frame();
};
// What the page's sheet ended with. A press in the first second after a sheet changed isn't taken, so one is pressed until it has moved on.
const sheetEnd = () => page.evaluate(() => window.sheet).then((reply) => reply?.sheet?.outcome ?? "");
const press = (within, name) => pressIn(within.getByRole("button", {name, exact: true}), sheetEnd());
const setUpNow = async (view) => (await request("view_read", {view})).view.snapshot;
const inSheet = {
  SetUp: async (view) => {
    const {own_store: ownStore} = await setUpNow(view);
    await layWords(view, ownStore ? "start_store" : "start");
    await press(sheet, "Set up");
    if (ownStore) {
      const end = await sheetEnd();
      sheet = null;
      if (end !== "started") throw new Error("the sheet ended with " + end);
    }
    return null;
  },
  Words: async (view) => {
    if (!sheet) {
      const {own_store: ownStore, code_id: code, code_only: only, replaces} = await setUpNow(view);
      const store = ownStore ? "_store" : "";
      await layWords(view, code === "unknown" ? "unsure" + store : only ? (replaces ? "replace" : "new") + "_code" + store : "set_up");
      await press(sheet, "Show the words");
    }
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
    sheet = null;
    if (end?.outcome !== "wrote_down") throw new Error("the sheet ended with " + end?.outcome);
    return null;
  },
};

// The key origin's own sheet that takes the person's 12 words (setup/Waiting.jsx, storage/Restore.jsx): true once they are sent,
// false where the sheet says that they aren't right.
const entries = {EnterCode: "waiting", Restore: "restore", GoOn: "go_on"};
async function enterWords(view, purpose, words) {
  await page.evaluate(([view, purpose]) => {
    window.sheet = window.member.enterWords({view, purpose, language: "en", theme: "dark"});
  }, [view, purpose]);
  const entry = await frame();
  await entry.locator("textarea").fill(words);
  const ended = sheetEnd();
  const wrong = entry.locator("#failed:not(:empty)").waitFor({timeout: 60000}).then(() => "wrong", () => "wrong");
  await pressIn(entry.getByRole("button", {name: "Continue", exact: true}), Promise.race([ended, wrong]));
  const outcome = await Promise.race([ended, wrong]);
  if (outcome === "wrong") {
    await press(entry, "Cancel");
    await ended;
    return false;
  }
  if (outcome !== "sent") throw new Error("the sheet ended with " + outcome);
  return true;
}

// The key origin's own sheet that takes what reaches a calendar (settings/AddCalendar.jsx, Typed): "" once it is sent.
async function enterCalendar(view, address, username, password) {
  await page.evaluate((view) => { window.sheet = window.member.enterCalendar({view, language: "en", theme: "dark"}); }, view);
  const entry = await frame();
  for (const [name, text] of [["Server", address], ["Username", username], ["App password", password]]) {
    await entry.getByRole("textbox", {name, exact: true}).fill(text);
  }
  await press(entry, "Continue");
  const end = await sheetEnd();
  if (end !== "sent") throw new Error("the sheet ended with " + end);
  return null;
}

// The page signs its person out of itself, and what this browser holds of their network stays or went before.
async function signedOut() {
  await page.evaluate(() => { window.member.close(); localStorage.clear(); });
  views.clear();
}

// The site's own sign-in with a credential, and what stood under the one before is gone.
async function enter(credential) {
  await page.evaluate((credential) => { window.member?.close(); localStorage.setItem("by_jwt", credential); }, credential);
  views.clear();
  sheet = null;
  await open();
  return true;
}

const views = new Map();
const screens = [];

// areas/settings/Connections.jsx: the page of the service is a link, which the person opens in a tab of its own. It sends them back
// to the key origin in that tab, which gives the answer to the page's Worker.
const visited = new Set();
const signingIn = new Set();
async function signsIn(view) {
  if (signingIn.has(view)) return;
  signingIn.add(view);
  try {
    while (views.has(view)) {
      const {sign_in_address: address, act_id: acts} = (await request("view_read", {view})).view.snapshot;
      if (address && !visited.has(address)) {
        visited.add(address);
        const back = await browse(address);
        if (back) {
          const tab = await context.newPage();
          await tab.goto(back);
          await tab.getByText("You can close this page and go on in ur.io.").waitFor();
          await tab.close();
        }
      } else if (!acts) {
        return;
      }
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  } catch (error) {
    // an address of a sign-in has the sign-in in it
    console.error("the way back from a service:", error.message.split("\n")[0].replace(/\?.*/, ""));
  } finally {
    signingIn.delete(view);
  }
}
let away = null;
const operations = {
  answer: ({view, yes = false, args: [back] = []}) => {
    asks.get(view)?.(yes, back);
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
    return enter(verified.network.by_jwt);
  },
  // the sign-in form of a person who has an account
  sign_in: async ({args: [form]}) => {
    const {network} = await api("/auth/login-with-password", {user_auth: form.address, password: form.password, verify_otp_numeric: true});
    if (!network?.by_jwt) throw new Error("the password signs nobody in");
    return enter(network.by_jwt);
  },
  send_feedback: ({args: [form]}) => account.sendFeedback(form),
  // another of the person's networks, with the sign-in that its page gave
  enter: ({args: [credential]}) => enter(credential),
  // shell/SignOut.jsx with "Remove this browser from my devices" on: what the network's storage here is, or "" once signed out
  sign_out: async ({args: [deleteStorage = false] = []}) => {
    const {storage} = await page.evaluate((deleteStorage) => window.member.removeBrowser({deleteStorage}), deleteStorage).then((reply) => {
      if (!reply.ok) throw new Error("remove_browser: " + reply.code);
      return reply;
    });
    if (storage) return storage.state;
    await signedOut();
    return "";
  },
  // connection.js's snapshot, by the names that the other apps' have
  standing: async () => {
    await followShell();
    if (!isMember) return {state: "closed"};
    if (failure) return {state: "unavailable", reason: failure};
    const {admission} = await page.evaluate(() => window.member.admissionStatus());
    if (admission?.state === "admitted") return {state: "ready", network_start: "started", admission};
    return {state: admission?.state ?? "", reason: admission?.state === "unenrolled" ? "not_paired" : "", network_start: admission?.network_start ?? "", admission};
  },
  // on "site" for a page that has a controller in both programs: the site's sdk lists a Team's people, the Worker changes them
  open: async ({on, name, args = []}) => {
    const controller = camel(name);
    const site = controllers[controller] && on !== "site" ? "" : account.controllerOf?.(name);
    if (site) {
      const view = await account.open(site, args);
      accountViews.set(view, site);
      return view;
    }
    if (!controllers[controller]) throw new Error("the page has no screen " + name);
    // connection.js says whether the browser may start the network, not the journey
    const given = controller === "setUp" && args.length === 0 ? [true] : args;
    const {view} = await request("view_open", {controller, args: named(controllers[controller].params, given, name)});
    views.set(view.id, controller);
    // connection/WorkerComputeBar.jsx: the Worker's balance is read only while the page shows it
    if (controller === "computeBar") await request("view_act", {view: view.id, controller, action: "setOn", args: {on: true}});
    if (controller === "support") {
      // areas/support: the page's own last lines, which the Worker masks
      await request("view_act", {view: view.id, controller, action: "setPageLogs", args: {lines: pageLines.join("\n")}});
    }
    // the Worker names a screen by a text of its own, the journeys by a number
    screens.push(view.id);
    return screens.length;
  },
  read: async ({view}) => accountViews.has(view) ? account.read(view) : (await request("view_read", {view})).view.snapshot,
  act: async ({on, view, name, args = []}) => {
    if (on === "app" && name === "Pair") {
      const {auth_code: code} = await api("/auth/code-create", {uses: 1, duration_minutes: 1}, await signIn());
      const reply = await page.evaluate((code) => window.member.enroll(code), code);
      if (!reply.ok) throw new Error("enroll: " + reply.code);
      return null;
    }
    if (on) throw new Error("the page has no " + on);
    if (accountViews.has(view)) return account.act(view, accountViews.get(view), camel(name), args);
    const controller = views.get(view);
    if (controller === "setUp" && inSheet[name]) return inSheet[name](view);
    if (controller === "calendars" && name === "EnterCalendar") return enterCalendar(view, ...args);
    // a []byte is base64 in a request
    if (entries[name] && ["waiting", "storageRestore"].includes(controller)) {
      return enterWords(view, entries[name], name === "EnterCode" ? Buffer.from(args[0], "base64").toString() : args[0]);
    }
    // areas/storage/capEffect.js: which words the page has under a cap, by the sizes that it shows
    if (controller === "storage" && name === "GetCapEffect") {
      const {part} = (await request("view_read", {view})).view.snapshot;
      const {capEffect} = await import(join(parts.client, "../../ur.io/react/src/app/sidecar/areas/storage/capEffect.js"));
      return capEffect(part, args[0]);
    }
    const action = controllers[controller]?.actions[camel(name)];
    if (!action) throw new Error(`${controller} has no ${name} in the page`);
    const reply = await request("view_act", {view, controller, action: camel(name), args: named(action.params, args, name)});
    if (controller === "connections") signsIn(view);
    return reply.value ?? null;
  },
  // team/useMembership.js: a sheet that asks, and the person's yes or no to what stands there
  decide_sheet: async ({name, args: [args], yes = false}) => {
    let shown = "";
    const outcome = await overPage("showSheet", {sheet: name, args}, async (dialog, ended) => {
      // what a Team's sheet is about stands in its list, and the one of automatic approvals has its explanation once it can be turned on
      await (name === "approvals_auto" ? dialog.locator("button.primary").filter({hasNotText: /^Try again$/}) : dialog.locator("dl")).waitFor();
      shown = await dialog.innerText();
      await pressIn(yes ? dialog.locator("button.primary") : dialog.getByRole("button", {name: "Cancel", exact: true}), ended);
    });
    return {outcome, shown};
  },
  // a login's own sheet, by what it is for: show, rotate or end
  login_sheet: ({name, args: [category, key]}) => login(name, category, key),
  // the invitation's link, which the person copies there
  invite_link: async () => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"], {origin: keyOrigin});
    let link = "";
    await overPage("showSheet", {sheet: "team_link"}, async (dialog, ended) => {
      link = await dialog.locator("code").textContent();
      await pressIn(dialog.getByRole("button", {name: "Copy", exact: true}), ended);
      await pressIn(dialog.getByRole("button", {name: "Done", exact: true}), ended);
    });
    return link;
  },
  // the key origin's sheet for an auth key whose devices nobody is asked about: the person fills it in there, and copies the key
  team_key: async ({args: [{name, role, uses, days}]}) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"], {origin: keyOrigin});
    let key = "";
    await overPage("showSheet", {sheet: "team_key"}, async (dialog, ended) => {
      await dialog.getByLabel("Role of its devices", {exact: true}).selectOption({label: role});
      await dialog.getByLabel("Name", {exact: true}).fill(name);
      await dialog.getByLabel("Devices it lets in", {exact: true}).fill(String(uses));
      await dialog.getByLabel("Expires", {exact: true}).fill(String(days));
      await pressIn(dialog.getByRole("button", {name: "Make the key", exact: true}), ended);
      const made = dialog.locator("code");
      await made.waitFor();
      key = await made.textContent();
      await pressIn(dialog.getByRole("button", {name: "Copy", exact: true}), ended);
      await pressIn(dialog.getByRole("button", {name: "Done", exact: true}), ended);
    });
    return key;
  },
  // bridge/PublishNames.jsx: the secret address of a public name, which the page never has and the person copies there
  name_link: async ({view, args: [key]}) => {
    for (const origin of [keyOrigin, new URL(page.url()).origin]) await context.grantPermissions(["clipboard-read", "clipboard-write"], {origin});
    let link = "";
    await overPage("copyNameLink", {view, key}, async (dialog, ended) => {
      const copy = dialog.getByRole("button", {name: "Copy link", exact: true});
      await copy.and(dialog.locator("button:enabled")).waitFor();
      await copy.click();
      await dialog.getByRole("status").filter({hasText: "Copied"}).waitFor();
      link = await page.evaluate(() => navigator.clipboard.readText());
      await pressIn(dialog.getByRole("button", {name: "Done", exact: true}), ended);
    });
    return link;
  },
  // PORTING-SHARE-NET.md: the code of the invite that a view just made, and another network's code for it
  share_code: async ({view}) => {
    let code = "";
    await overPage("showInviteCode", {view}, async (dialog, ended) => {
      await dialog.locator("p.secret:not(:empty)").waitFor();
      code = await dialog.locator("p.secret").textContent();
      await pressIn(dialog.getByRole("button", {name: "Close", exact: true}), ended);
    });
    return code;
  },
  enter_share_code: async ({view, args: [code]}) => {
    const outcome = await overPage("enterInviteCode", {view}, async (dialog, ended) => {
      await dialog.locator("textarea").fill(code);
      await pressIn(dialog.getByRole("button", {name: "Continue", exact: true}), ended);
    });
    if (outcome !== "sent") throw new Error("the sheet ended with " + outcome);
    return true;
  },
  // storage/storageExport.js, toFiles: each part of the export is a download, and the next one waits for the press after it
  save_export: async ({args: [directory]}) => {
    mkdirSync(directory, {recursive: true});
    for (let start = true, saved = 0; ; start = false) {
      const {code, name} = await page.evaluate(async ([start, number]) => {
        const reply = await window.member.request("storage_export", start ? {start} : {});
        if (!reply.ok) return {code: reply.code};
        const {part, blob} = reply.export;
        if (!part) return {};
        const link = window.part = document.createElement("a");
        link.href = URL.createObjectURL(blob);
        link.download = `ur-storage-${number}.tar`;
        return {name: link.download};
      }, [start, saved + 1]);
      if (code) throw new Error("the export: " + code);
      if (!name) return saved;
      const [download] = await Promise.all([page.waitForEvent("download"), page.evaluate(() => window.part.click())]);
      await download.saveAs(join(directory, name));
      saved += 1;
    }
  },
  // storage/takeoutFiles.js: each file of the copy is a download, and the Worker makes the next one once it is saved
  save_takeout: async ({view, args: [directory]}) => {
    for (let last = "", saved = 0; ;) {
      const {state_id: state, act_id: acts, error_id: error, waiting_file: file} = (await request("view_read", {view})).view.snapshot;
      if (["done", "stopped"].includes(state) || !acts && error) return saved;
      if (!file || file.key === last) {
        await new Promise((resolve) => setTimeout(resolve, 100));
        continue;
      }
      const code = await page.evaluate(async ([key, name]) => {
        const reply = await window.member.request("file_take", {file: key});
        if (!reply.ok) return reply.code;
        const link = window.part = document.createElement("a");
        link.href = URL.createObjectURL(reply.blob);
        link.download = name;
        return "";
      }, [file.key, file.path.split("/").at(-1)]);
      if (code) throw new Error("the copy's file: " + code);
      const [download] = await Promise.all([page.waitForEvent("download"), page.evaluate(() => window.part.click())]);
      await download.saveAs(join(directory, file.path));
      await request("view_act", {view, controller: "takeout", action: "fileSaved", args: {key: file.key}});
      last = file.key;
      saved += 1;
    }
  },
  // storage/Restore.jsx, pick: the saved parts that the person picks, by the one name the Worker has for them
  pick_export: async ({args: [paths]}) => {
    await page.evaluate(() => {
      document.querySelector("#parts")?.remove();
      const input = document.createElement("input");
      Object.assign(input, {id: "parts", type: "file", multiple: true, accept: ".tar"});
      document.body.append(input);
    });
    await page.setInputFiles("#parts", paths);
    const reply = await page.evaluate(() => window.member.putFile({purpose: "store_import",
      files: [...document.querySelector("#parts").files].map((file) => ({file}))}));
    if (!reply.ok) throw new Error("file_put: " + reply.code);
    return reply.file;
  },
  // screens/Profile.jsx
  network_name: async () => {
    const response = await fetch(config.api_url + "/network/user", {headers: {Authorization: "Bearer " + await signIn()}});
    if (!response.ok) throw new Error("/network/user: " + response.status);
    return (await response.json()).network_user.network_name;
  },
  rename_network: async ({args: [name]}) => {
    const response = await fetch(config.api_url + "/network/user/update", {method: "POST", body: JSON.stringify({network_name: name}),
      headers: {"Content-Type": "application/json", Authorization: "Bearer " + await signIn()}});
    if (!response.ok) throw new Error("/network/user/update: " + response.status);
    return (await response.json()).error?.message ?? "";
  },
  // the person goes to another tab, and back
  leave: async ({yes = false}) => {
    if (yes) {
      await page.bringToFront();
      await away?.close();
      away = null;
      await followShell(true);
    } else {
      away = await context.newPage();
      await away.bringToFront();
    }
    return true;
  },
  // the site's shell, by the names that the other apps' has
  shell: async () => {
    await followShell();
    return {open: isMember};
  },
  approvals: async () => ({items: await page.evaluate(() => window.approvals)}),
  // more is what a decision has beside the yes or no, as the number that the person compared for a device
  // The person confirms it in the sheet that the key origin lays then (sheets.mjs)
  decide: ({args: [approvalId, decision, more = {}]}) => page.evaluate(async ([approvalId, decision, more]) => {
    const item = window.approvals.find((item) => item.approval_id === approvalId);
    if (!item) return "gone";
    const {ok, code} = await window.member.decideApproval({approvalId, decision, confirmation: item.confirmation, ...more});
    return ok ? "" : code;
  }, [approvalId, decision, more]),
  add_key: async () => {
    const {ok, code, presence} = await page.evaluate(() => window.member.presenceStatus());
    // it has one, and the page offers no second
    if (ok && presence?.state === "ready") return true;
    if (!ok || presence?.state !== "enroll") throw new Error("the browser makes no key: " + (code ?? presence?.state ?? "unavailable"));
    const outcome = await addKey();
    if (outcome !== "added") throw new Error("the browser makes no key: " + outcome);
    // connection/pageApprovals.js: the card goes on once the network has the key
    for (const end = Date.now() + 120_000; Date.now() < end; await page.waitForTimeout(1000)) {
      const now = await page.evaluate(() => window.member.presenceStatus());
      if (now.ok && now.presence?.state !== "enroll") return true;
    }
    throw new Error("the browser's new key does not count after two minutes");
  },
  // storage/Move.jsx: the first yes to a move loads the program that can move a storage, and the page starts anew with it as
  // connection.js does, its views gone. Answers whether it did: with that program running already, the storage moves.
  starts_anew: async ({view}) => {
    for (const end = Date.now() + 180000; Date.now() < end; await page.waitForTimeout(100)) {
      if (await page.evaluate(() => window.askedAnew)) {
        await page.evaluate(() => { window.member?.close(); window.member = undefined; });
        views.clear();
        sheet = null;
        await openMember();
        return true;
      }
      const {move, act_id: acts} = await request("view_read", {view}).then((reply) => reply.view.snapshot, () => ({}));
      if (!move || acts) continue;
      if (!["new", "offer", "review", "ask"].includes(move.step_id) || !["", "program"].includes(move.blocked_id)) return false;
    }
    throw new Error("the page neither starts anew nor moves the storage");
  },
  close: async ({view}) => {
    if (accountViews.delete(view)) return account.close(view);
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

Object.assign(operations, rest({page, api, apiUrl: config.api_url, signIn, open, request, overPage, confirmIn}),
  left({page, keyOrigin, signIn, request, overPage, pressIn, ask, signedOut}));

// read and standing answer once they are another value than the request's after, or its wait is over.
async function run(request) {
  const operation = operations[request.op];
  if (!operation) throw new Error("no operation " + request.op);
  const end = Date.now() + (request.wait_millis ?? 0);
  const after = JSON.stringify(request.after);
  for (;;) {
    const value = await operation(request);
    if (!["read", "standing", "shell", "approvals"].includes(request.op) || JSON.stringify(value) !== after || end <= Date.now()) return value;
    await page.waitForTimeout(100);
  }
}

account = await accountPages({context, page, parts, config, pageOrigin, signIn, named});
await open();
for await (const line of createInterface({input: process.stdin})) {
  const request = JSON.parse(line);
  // an answer's number is that of what was asked, not of a screen
  if (request.op !== "answer") request.view = screens[request.view - 1] ?? request.view;
  const done = run(request).then((value) => say({id: request.id, value: value ?? null}), (error) => say({id: request.id, error: error.message}));
  if (request.op === "quit") {
    await done;
    process.exit(0);
  }
}
process.exit(3);
