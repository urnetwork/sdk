// The programs of the page, which are too large to be answered over Playwright: Chromium's pipe takes 100 MB, and base64 makes a
// program a third larger. This computer's own server gives them under the site's two names, with a certificate that this browser
// alone takes, by its key: a passkey answers no page that loaded something with a certificate it had to forgive.

import {execFileSync} from "node:child_process";
import {createHash, X509Certificate} from "node:crypto";
import {createReadStream, existsSync, readFileSync, statSync} from "node:fs";
import {createServer} from "node:https";
import {join} from "node:path";

// pathOf is the file of an origin and a path in it, or undefined. The answer is Chromium's arguments, given with it.
export async function serveFiles({directory, origins, pathOf, given}) {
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
  const publicKey = new X509Certificate(readFileSync(certificate)).publicKey.export({type: "spki", format: "der"});
  // Chromium reads the last of a switch alone, so the rules given with it stay in the one
  const rules = "--host-resolver-rules=";
  const names = hosts.map((host) => `MAP ${host}:443 127.0.0.1:${server.address().port}`);
  for (const each of given) if (each.startsWith(rules)) names.push(each.slice(rules.length));
  return [...given.filter((each) => !each.startsWith(rules)), rules + names.join(","),
    "--ignore-certificate-errors-spki-list=" + createHash("sha256").update(publicKey).digest("base64")];
}
