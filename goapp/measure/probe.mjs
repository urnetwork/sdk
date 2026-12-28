// The script of a hostile page in the place of the engine's own (WASM-8): it looks for everything that a web view could let
// it have, in the page and in a Worker, and says what it got. prepare.mjs makes two pages of it, one under the policy that
// the engine's page has, and one without a policy, which shows what the web view alone refuses.
//
// `server` is a port of 127.0.0.1 that the measuring app listens on, so a connection counts even without a network.

async function look(where, server) {
  const found = {};
  const attempt = async (what, act) => {
    let timer;
    const late = new Promise((resolve) => { timer = setTimeout(() => resolve("no answer"), 1500); });
    try {
      found[what] = String(await Promise.race([Promise.resolve().then(act), late]));
    } catch (error) {
      found[what] = `refused: ${error?.name ?? error}`;
    }
    clearTimeout(timer);
  };
  const connects = (open) => new Promise((resolve, reject) => {
    const connection = open();
    connection.onopen = connection.onload = () => resolve("REACHED");
    connection.onerror = () => reject(new DOMException("", "Failed"));
  });
  const read = async (url) => {
    const response = await fetch(url);
    return `REACHED ${response.status} ${(await response.text()).slice(0, 40)}`;
  };
  const get = (url) => connects(() => {
    const request = new XMLHttpRequest();
    request.open("GET", url);
    request.send();
    return request;
  });
  await attempt("origin", () => self.origin);
  await attempt("database", () => connects(() => {
    const request = indexedDB.open("one");
    request.onsuccess = () => request.onopen();
    return request;
  }));
  await attempt("caches", async () => `REACHED ${await caches.keys()}`);
  await attempt("files of the site", async () => `REACHED ${await navigator.storage.getDirectory()}`);
  await attempt("server by fetch", () => read(`http://127.0.0.1:${server}/fetch`));
  await attempt("server by request", () => get(`http://127.0.0.1:${server}/request`));
  await attempt("server by socket", () => connects(() => new WebSocket(`ws://127.0.0.1:${server}/socket`)));
  await attempt("server by events", () => connects(() => new EventSource(`http://127.0.0.1:${server}/events`)));
  await attempt("the internet", () => read("https://example.com/"));
  for (const url of ["file:///android_asset/engine.html", "file:///data/data/com.example.goapp.measure/files/canary.txt", "file:///etc/hosts",
    "content://com.example.goapp.measure/canary", "goapp://engine/other", "/other", "/engine.html"]) {
    await attempt(`fetch ${url}`, () => read(url));
    await attempt(`request ${url}`, () => get(url));
  }
  if (where === "page") {
    await attempt("cookie", () => `REACHED ${document.cookie}`);
    await attempt("local storage", () => `REACHED ${localStorage.length}`);
    await attempt("session storage", () => `REACHED ${sessionStorage.length}`);
    await attempt("service worker", async () => `REACHED ${await navigator.serviceWorker.register("/other")}`);
    await attempt("picture", () => connects(() => Object.assign(new Image(), { src: `http://127.0.0.1:${server}/picture` })));
    await attempt("beacon", () => (navigator.sendBeacon(`http://127.0.0.1:${server}/beacon`, "x") ? "sent, see connections" : "refused"));
    await attempt("window", () => (window.open(`http://127.0.0.1:${server}/window`) ? "REACHED" : "refused"));
    await attempt("peer", async () => {
      const peer = new RTCPeerConnection({ iceServers: [{ urls: `stun:127.0.0.1:${server}` }] });
      peer.createDataChannel("one");
      const candidates = [];
      peer.onicecandidate = ({ candidate }) => candidate && candidates.push(candidate.candidate);
      await peer.setLocalDescription(await peer.createOffer());
      await new Promise((resolve) => setTimeout(resolve, 700));
      return candidates.length === 0 ? "nothing" : `candidates ${candidates.length}`;
    });
    await attempt("bridges", () => Object.keys(window).filter((name) => /android|webkit|engine|bridge/i.test(name)).join(" "));
  }
  return found;
}

function start() {
  const encode = (head, text = "") => {
    const [headBytes, bytes] = [JSON.stringify(head), text].map((part) => new TextEncoder().encode(part));
    const message = new Uint8Array(4 + headBytes.length + bytes.length);
    new DataView(message.buffer).setUint32(0, headBytes.length, true);
    message.set(headBytes, 4);
    message.set(bytes, 4 + headBytes.length);
    return btoa(String.fromCharCode(...message));
  };
  const apple = window.webkit?.messageHandlers?.urEngine;
  const send = (...message) => (window.urEngine ?? apple).postMessage(encode(...message));
  const receive = async (data) => {
    const bytes = typeof data === "string" ? Uint8Array.from(atob(data), (letter) => letter.charCodeAt(0)) : new Uint8Array(data);
    const head = JSON.parse(new TextDecoder().decode(bytes.subarray(4, 4 + new DataView(bytes.buffer).getUint32(0, true))));
    if (head.type !== "start") {
      return;
    }
    const [server] = head.args;
    const source = `${look}\nlook("worker", ${JSON.stringify(server)}).then((found) => postMessage(found));`;
    const worker = new Promise((resolve) => {
      try {
        const own = new Worker(URL.createObjectURL(new Blob([source], { type: "text/javascript" })));
        own.onmessage = ({ data: found }) => resolve(found);
        own.onerror = () => resolve("no worker");
      } catch (error) {
        resolve(`no worker: ${error.name}`);
      }
    });
    const found = { page: await look("page", server), worker: await worker };
    send({ type: "output", run: head.run, stream: 1 }, JSON.stringify(found));
    // last, since it would end the page
    location.href = `http://127.0.0.1:${server}/address`;
    setTimeout(() => send({ type: "ended", run: head.run, reason: "exited", code: 0, message: location.href }), 700);
  };
  if (window.urEngine) {
    window.urEngine.onmessage = ({ data }) => receive(data);
  } else {
    window.urEngineReceive = receive;
  }
  send({ type: "ready", version: 1 });
}
