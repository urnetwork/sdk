// Makes engine.html, the one file that a web engine loads: the page's script and the Worker's source in it, and a policy
// that lets nothing else run and nothing connect (sidecar DESIGN-COMPUTE.md section 58, CO-194). Every app carries this
// file as it is.
//
//   node goapp/build.mjs          writes it
//   node goapp/build.mjs --check  fails when it isn't what the sources give
//
// The Worker's source lies in the page as text and becomes a blob, since a page of an opaque origin can't load a Worker by
// address. The policy names the page's script by its hash. A Worker of a blob has the policy of the page that made it.

import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const IMPORT = /^import \{ ([^}]+) \} from "\.\/([a-z]+)\.mjs";$/;
const EXPORT = /^export (?:class|const|function) ([A-Za-z0-9_]+)/;

const read = (name) => readFileSync(new URL(`${name}.mjs`, import.meta.url), "utf8");

// One module as an expression that answers its exports, so that no name of it meets another's.
function wrap(name) {
  const names = [];
  const lines = read(name).split("\n").map((line) => {
    const imported = IMPORT.exec(line);
    if (imported) {
      return `const { ${imported[1]} } = modules.${imported[2]};`;
    }
    const exported = EXPORT.exec(line);
    if (exported) {
      names.push(exported[1]);
      return line.slice("export ".length);
    }
    if (/^(import|export)\b/.test(line)) {
      throw new Error(`${name}.mjs: a form of import or export that build.mjs doesn't know: ${line}`);
    }
    return line;
  });
  return `modules.${name} = (() => {\n${lines.join("\n")}return { ${names.join(", ")} };\n})();\n`;
}

const bundle = (names, tail) => `"use strict";\nconst modules = {};\n${names.map(wrap).join("")}${tail}`;

const workerSource = bundle(["wasi", "module", "loops", "pipe", "bridge", "message", "worker"], `
const engine = new modules.worker.EngineWorker((buffer) => self.postMessage(buffer, [buffer]), { endsLate: self.name === "endsLate" });
self.onmessage = ({ data }) => engine.receive(data);
`);

const pageSource = bundle(["message", "page"], `
const workerUrl = URL.createObjectURL(new Blob([document.getElementById("worker").textContent], { type: "text/javascript" }));
modules.page.connect(window, (name = "") => new Worker(workerUrl, { name }));
`);

export function buildEngine() {
  for (const source of [workerSource, pageSource]) {
    if (source.includes("</script") || source.includes("<!--")) {
      throw new Error("a source would end its own script element");
    }
  }
  const hash = createHash("sha256").update(pageSource).digest("base64");
  const policy = [
    "default-src 'none'",
    `script-src 'sha256-${hash}' 'wasm-unsafe-eval' blob:`,
    "worker-src blob:",
    "connect-src 'none'",
    "base-uri 'none'",
    "form-action 'none'",
  ].join("; ");
  return `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${policy}">
<title>Go apps</title>
</head>
<body>
<script type="text/plain" id="worker">${workerSource}</script>
<script>${pageSource}</script>
</body>
</html>
`;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const target = new URL("engine.html", import.meta.url);
  const engine = buildEngine();
  if (!process.argv.includes("--check")) {
    writeFileSync(target, engine);
  } else if (readFileSync(target, "utf8") !== engine) {
    console.error("goapp/engine.html is not what its sources give: run node goapp/build.mjs");
    process.exit(1);
  }
}
