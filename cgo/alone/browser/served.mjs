// The programs of the page, which are too large to be answered over Playwright: Chromium's pipe takes 100 MB, and base64 makes a
// program a third larger. This computer's own server gives them under the site's two names, with a certificate that this browser
// alone takes, by its key: a passkey answers no page that loaded something with a certificate it had to forgive.

import {execFileSync} from "node:child_process";
import {createHash, X509Certificate} from "node:crypto";
import {createReadStream, existsSync, readFileSync, statSync} from "node:fs";
import {createServer} from "node:https";
import {join} from "node:path";
import {connect} from "node:tls";

const keyHashOf = (certificate) => createHash("sha256").update(certificate.publicKey.export({type: "spki", format: "der"})).digest("base64");
// The key of the certificate that the server at url shows, once Node has verified it by the journeys' authority.
const keyHashAt = (url) => new Promise((resolve, reject) => {
  const {hostname, port} = new URL(url);
  const socket = connect({host: hostname, port: port || 443, servername: hostname}, () => {
    resolve(keyHashOf(socket.getPeerX509Certificate()));
    socket.end();
  });
  socket.on("error", reject);
});

// pathOf is the file of an origin and a path in it, or undefined. servers are ours that Chromium reaches by itself, for the page's
// sockets: it takes the authorities of the system alone, which the journeys' isn't. The answer is Chromium's arguments, given with it.
export async function serveFiles({directory, origins, pathOf, servers, given}) {
  const [key, certificate] = ["key.pem", "certificate.pem"].map((name) => join(directory, name));
  const hosts = origins.map((origin) => new URL(origin).hostname);
  execFileSync("openssl", ["req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-days", "3650", "-subj", "/CN=alone",
    "-addext", "subjectAltName=" + hosts.map((host) => "DNS:" + host).join(","), "-keyout", key, "-out", certificate], {stdio: "pipe"});
  const server = createServer({key: readFileSync(key), cert: readFileSync(certificate)}, (request, response) => {
    const url = new URL(request.url, "https://" + request.headers.host);
    const path = pathOf(url.origin, url.pathname);
    if (!path || !existsSync(path)) return response.writeHead(404).end();
    response.writeHead(200, {"Content-Type": "application/wasm", "Content-Length": statSync(path).size});
    createReadStream(path).pipe(response);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const keys = new Set([keyHashOf(new X509Certificate(readFileSync(certificate))), ...await Promise.all(servers.map(keyHashAt))]);
  // Chromium reads the last of a switch alone, so the rules given with it stay in the one
  const rules = "--host-resolver-rules=";
  const names = hosts.map((host) => `MAP ${host}:443 127.0.0.1:${server.address().port}`);
  for (const each of given) if (each.startsWith(rules)) names.push(each.slice(rules.length));
  return [...given.filter((each) => !each.startsWith(rules)), rules + names.join(","),
    "--ignore-certificate-errors-spki-list=" + [...keys].join(",")];
}
