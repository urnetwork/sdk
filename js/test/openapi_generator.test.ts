import { after, before, test } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// gen_openapi.go against small fixture specs: shared parameters referenced as
// `#/components/parameters/<name>` resolve into the operation, and every
// other parameter $ref is refused with a message naming it.

const jsDir = fileURLToPath(new URL("..", import.meta.url));
const env = { ...process.env, GOWORK: "off", GOMAXPROCS: "2" };
let root = "";
let generator = "";
let goMissing = false;

before(() => {
  root = mkdtempSync(join(tmpdir(), "urnetwork-js-gen-openapi-"));
  generator = join(root, "gen-openapi");
  const result = spawnSync("go", ["build", "-mod=readonly", "-o", generator, "gen_openapi.go"], {
    cwd: jsDir, env, encoding: "utf8", timeout: 180000,
  });
  if ((result.error as NodeJS.ErrnoException | undefined)?.code === "ENOENT") {
    goMissing = true;
    return;
  }
  assert.equal(result.status, 0, `gen_openapi.go: ${result.error || ""}${result.stderr}`);
});
after(() => { if (root) rmSync(root, { recursive: true, force: true }); });

function spec(parameters: string, components: string) {
  return `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /things:
    get:
      operationId: listThings
      security: []
      parameters:
${parameters}
      responses:
        "200":
          description: OK.
          content:
            application/json:
              schema:
                type: object
components:
  parameters:
${components}
  schemas: {}
`;
}

const domain = `    Domain:
      in: query
      name: domain
      required: true
      schema:
        type: string`;

function generate(t: { skip: (message: string) => void }, source: string, sidecar?: string) {
  if (goMissing) {
    t.skip("no go toolchain");
    return null;
  }
  const dir = mkdtempSync(join(root, "case-"));
  mkdirSync(join(dir, "src/generated"), { recursive: true });
  writeFileSync(join(dir, "spec.yml"), source);
  if (sidecar !== undefined) writeFileSync(join(dir, "sidecar.yml"), sidecar);
  const result = spawnSync(generator, ["-spec", "spec.yml", "-sidecar-spec", sidecar === undefined ? "" : "sidecar.yml"], { cwd: dir, env, encoding: "utf8", timeout: 10000 });
  return { dir, result };
}

test("a components/parameters $ref resolves into the operation", t => {
  const run = generate(t, spec(`        - $ref: "#/components/parameters/Domain"`, domain));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.match(client, /path: "\/things", auth: "none", response: "json", query: \["domain"\]/);
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.match(types, /^\s+domain: string;$/m, "a required shared query parameter stays required");
});

test("a JSON pointer escape in the component name resolves", t => {
  const slashed = `    a/b:
      in: query
      name: slashed
      schema:
        type: integer`;
  const run = generate(t, spec(`        - $ref: "#/components/parameters/a~1b"`, slashed));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  assert.match(readFileSync(join(run.dir, "src/generated/client.ts"), "utf8"), /query: \["slashed"\]/);
  assert.match(readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8"), /^\s+slashed\?: number;$/m);
});

test("an operation parameter overrides a referenced one with the same (in, name)", t => {
  const run = generate(t, spec(`        - $ref: "#/components/parameters/Domain"
        - in: query
          name: domain
          schema:
            type: integer`, domain));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.match(types, /^\s+domain\?: number;$/m);
  assert.doesNotMatch(types, /^\s+domain: string;$/m);
});

const refused: Array<[string, string, string, RegExp]> = [
  ["a $ref outside components/parameters", `        - $ref: "#/components/schemas/Domain"`, domain,
    /parameter \$ref "#\/components\/schemas\/Domain" is not supported/],
  ["a $ref that does not resolve", `        - $ref: "#/components/parameters/Missing"`, domain,
    /parameter \$ref "#\/components\/parameters\/Missing" does not resolve/],
  ["a $ref to another $ref", `        - $ref: "#/components/parameters/Alias"`, `${domain}
    Alias:
      $ref: "#/components/parameters/Domain"`,
    /parameter \$ref "#\/components\/parameters\/Alias" resolves to another \$ref/],
];

for (const [name, parameters, components, message] of refused) {
  test(`${name} is refused`, t => {
    const run = generate(t, spec(parameters, components));
    if (!run) return;
    assert.notEqual(run.result.status, 0);
    assert.match(run.result.stderr + run.result.stdout, message);
    assert.match(run.result.stderr + run.result.stdout, /GET \/things/, "the error names the operation");
  });
}

// A PDF download (/pay/gift/cards.pdf) is a binary body like an image: the
// client answers it with a Blob.
test("an application/pdf response is a Blob", t => {
  const run = generate(t, `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /cards.pdf:
    get:
      operationId: getCardsPdf
      security: []
      responses:
        "200":
          description: The cards.
          content:
            application/pdf:
              schema:
                type: string
                format: binary
components:
  schemas: {}
`);
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.match(client, /getCardsPdf\(options\?: RequestOptions\): Promise<Blob>/);
  assert.match(client, /path: "\/cards\.pdf", auth: "none", response: "blob"/);
});

function schemeSpec(security: string, schemes: string) {
  return `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /mine:
    get:
      operationId: getMine
      security:
${security}
      responses:
        "200":
          description: OK.
components:
  securitySchemes:
${schemes}
  schemas: {}
`;
}

const networkJwtScheme = `    NetworkJwtAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT`;

// A NetworkJwtAuth route (GET /account/networks, AN-12) takes the network
// sign-in alone: the same Authorization: Bearer header the configured token
// fills, which the server refuses when it holds an API key or a client JWT.
test("a NetworkJwtAuth operation attaches the configured bearer", t => {
  const run = generate(t, schemeSpec(`        - NetworkJwtAuth: []`, networkJwtScheme));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.match(client, /path: "\/mine", auth: "bearer", response: "none"/);
});

// A scheme the generator does not know is refused, never read as public.
test("an unknown security scheme is refused", t => {
  const run = generate(t, schemeSpec(`        - MysteryAuth: []`, `    MysteryAuth:
      type: http
      scheme: bearer`));
  if (!run) return;
  assert.notEqual(run.result.status, 0);
  assert.match(run.result.stderr + run.result.stdout, /GET \/mine: unknown security scheme "MysteryAuth"/);
});

// A team IdP's SCIM resources (/scim/v2/{networkId}/Users) are JSON declared as
// application/scim+json: the body is typed from its schema like a JSON body,
// and the runtime sends it with that media type (body "scim").
test("an application/scim+json body is a typed JSON body sent as SCIM", t => {
  const run = generate(t, `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /scim/v2/{networkId}/Users:
    post:
      operationId: scimUserCreate
      security: []
      parameters:
        - name: networkId
          in: path
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/scim+json:
            schema:
              type: object
              properties:
                userName:
                  type: string
      responses:
        "201":
          description: Created.
components:
  schemas: {}
`);
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.match(client, /scimUserCreate\(params: T\.Operations\["scimUserCreate"\]\["params"\], body: T\.Operations\["scimUserCreate"\]\["requestBody"\], options\?: RequestOptions\): Promise<void>/);
  assert.match(client, /path: "\/scim\/v2\/\{networkId\}\/Users", auth: "none", body: "scim", response: "none"/);
  assert.match(types, /^\s+userName\?: string;$/m);
});

// The client is the public api, as ur.io publishes the spec: an operation
// marked x-internal (on itself or on its path item) is left out, and so is
// every schema nothing published reaches. A schema a published operation
// reaches in any way stays: through another schema, a component response or
// parameter, or a pointer spelled out in its prose.
function jsonContent(ref: string) {
  return `          content:
            application/json:
              schema:
                $ref: "#/components/schemas/${ref}"`;
}

function surfaceSpec(marker = "true", pathMarker = "true") {
  return `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /public:
    get:
      operationId: getPublic
      description: "Its error is a #/components/schemas/ReachedThroughProse."
      security: []
      parameters:
        - $ref: "#/components/parameters/Cursor"
      responses:
        "200":
          description: OK.
${jsonContent("PublicResult")}
        "403":
          $ref: "#/components/responses/Refused"
  /mixed:
    get:
      operationId: getMixed
      security: []
      responses:
        "200":
          description: OK.
${jsonContent("Shared")}
    post:
      operationId: postMixed
      x-internal: ${marker}
      security: []
      requestBody:
        required: true
${jsonContent("InternalArgs").replace(/^ {2}/gm, "")}
      responses:
        "200":
          description: OK.
${jsonContent("InternalResult")}
  /internal-path:
    x-internal: ${pathMarker}
    parameters:
      - name: hidden
        in: query
        schema:
          $ref: "#/components/schemas/InternalPathParam"
    get:
      operationId: getInternalPath
      security: []
      responses:
        "200":
          description: OK.
${jsonContent("InternalPathResult")}
    post:
      operationId: postInternalPath
      security: []
      responses:
        "204":
          description: Done.
components:
  parameters:
    Cursor:
      in: query
      name: cursor
      schema:
        $ref: "#/components/schemas/CursorValue"
  responses:
    Refused:
      description: Refused.
${jsonContent("ReachedThroughResponse").replace(/^ {4}/gm, "")}
  schemas:
    PublicResult:
      type: object
      properties:
        shared:
          $ref: "#/components/schemas/Shared"
    Shared:
      type: object
      properties:
        nested:
          $ref: "#/components/schemas/SharedNested"
    SharedNested:
      type: object
      properties:
        a:
          type: string
    CursorValue:
      type: string
    ReachedThroughResponse:
      type: object
      properties:
        reason:
          type: string
    ReachedThroughProse:
      type: object
      properties:
        reason:
          type: string
    InternalArgs:
      type: object
      properties:
        nested:
          $ref: "#/components/schemas/InternalNested"
        shared:
          $ref: "#/components/schemas/Shared"
    InternalNested:
      type: object
      properties:
        secret_counter:
          type: integer
    InternalResult:
      type: object
      properties:
        ok:
          type: boolean
    InternalPathParam:
      type: string
    InternalPathResult:
      type: object
      properties:
        ok:
          type: boolean
    Unused:
      type: object
      properties:
        never:
          type: string
`;
}

const clientMethods = (client: string) => [...client.matchAll(/^ {2}(\w+)\(.*\): Promise</gm)].map(match => match[1]);
const declared = (types: string) =>
  [...types.matchAll(/^export (?:interface|type) (\w+)/gm)].map(match => match[1]).filter(name => !name.startsWith("Operation"));

test("x-internal operations, and the schemas only they reach, are left out of the client", t => {
  const run = generate(t, surfaceSpec());
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.deepEqual(clientMethods(client), ["getPublic", "getMixed"]);
  for (const hidden of ["postMixed", "getInternalPath", "postInternalPath", "/internal-path", "InternalArgs", "InternalResult", "InternalPathResult"]) {
    assert.ok(!client.includes(hidden), `client.ts names ${hidden}`);
    assert.ok(!types.includes(hidden), `openapi.ts names ${hidden}`);
  }
  assert.ok(!types.includes("secret_counter"), "a schema only an x-internal operation reaches, through another, is left out");
  assert.ok(!types.includes("hidden"), "a path-level parameter of an x-internal path is left out");
  assert.deepEqual(declared(types), [
    "PublicResult", "Shared", "SharedNested", "CursorValue", "ReachedThroughResponse", "ReachedThroughProse",
  ]);
  assert.match(run.result.stdout, /2 operations, 6 schemas; left out 3 x-internal operations and 6 schemas nothing published reaches/);
});

test("an x-internal: false operation is published, and a schema nothing reaches is not", t => {
  const run = generate(t, surfaceSpec("false", "false"));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.deepEqual(clientMethods(client), ["getPublic", "getMixed", "postMixed", "getInternalPath", "postInternalPath"]);
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.ok(!declared(types).includes("Unused"), "a schema nothing reaches is left out");
  assert.ok(declared(types).includes("InternalPathParam"), "a published path's path-level parameter reaches its schema");
  assert.ok(declared(types).includes("InternalNested"), "a published operation reaches a schema through another");
});

for (const [where, marker, pathMarker, message] of [
  ["an operation", `"true"`, "true", /POST \/mixed: x-internal at line \d+ is not a boolean/],
  ["an operation", "yes", "true", /POST \/mixed: x-internal at line \d+ is not a boolean/],
  ["a path item", "true", `"true"`, /\/internal-path: x-internal at line \d+ is not a boolean/],
  ["a path item", "true", "[true]", /\/internal-path: x-internal at line \d+ is not a boolean/],
] as const) {
  test(`a non-boolean x-internal (${where === "a path item" ? pathMarker : marker}) on ${where} is refused`, t => {
    const run = generate(t, surfaceSpec(marker, pathMarker));
    if (!run) return;
    assert.notEqual(run.result.status, 0, "an unreadable marker must not publish the route");
    assert.match(run.result.stderr + run.result.stdout, message);
  });
}

// A header the spec marks `x-request-option` (the idempotency key) is a
// per-call header, not an input of the operation: the method keeps the
// arguments it had without it, and its doc comment says to send it in
// options.headers. The marker is refused anywhere but on an optional header.
const keyOption = ({ location = "header", required = "false", marker = "true" } = {}) => `      in: ${location}
      name: Idempotency-Key
      required: ${required}
      x-request-option: ${marker}
      description: A synthetic key, sent per call.
      schema:
        type: string`;

function optionSpec(option: string) {
  return `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
paths:
  /things:
    post:
      operationId: createThing
      security: []
      parameters:
        - $ref: "#/components/parameters/Key"
      requestBody:
        required: true
${jsonContent("ThingArgs").replace(/^ {2}/gm, "")}
      responses:
        "200":
          description: OK.
${jsonContent("ThingResult")}
components:
  parameters:
    Key:
${option}
  schemas:
    ThingArgs:
      type: object
      properties:
        name:
          type: string
    ThingResult:
      type: object
      properties:
        id:
          type: string
`;
}

test("an x-request-option header leaves the method's arguments as they were, and its doc says to send it in options.headers", t => {
  const run = generate(t, optionSpec(keyOption()));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.match(client, /^ {2}createThing\(body: T\.ThingArgs, options\?: RequestOptions\): Promise<T\.ThingResult> \{$/m);
  assert.match(client, /path: "\/things", auth: "none", body: "json", response: "json" \},$/m);
  assert.doesNotMatch(client, /header: \[/);
  assert.match(client, /Optional header `Idempotency-Key`, sent per call in `options\.headers`\.\n {3}\*\n {3}\* A synthetic key, sent per call\./);
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.match(types, /^ {2}createThing: \{\n {4}params: never;$/m);
});

for (const [name, option, message] of [
  ["on a required header", keyOption({ required: "true" }), /POST \/things: parameter "Idempotency-Key": x-request-option marks an optional header only/],
  ["on a query parameter", keyOption({ location: "query" }), /POST \/things: parameter "Idempotency-Key": x-request-option marks an optional header only/],
  ["that is not a boolean", keyOption({ marker: `"true"` }), /POST \/things: parameter "Idempotency-Key": x-request-option at line \d+ is not a boolean/],
] as const) {
  test(`an x-request-option ${name} is refused`, t => {
    const run = generate(t, optionSpec(option));
    if (!run) return;
    assert.notEqual(run.result.status, 0, "a marker the generator cannot honor must not change a signature");
    assert.match(run.result.stderr + run.result.stdout, message);
  });
}

// the two specs of record as fixtures: one operation each that the client has,
// one of the second that a sidecar calls at a host of its own, and a schema
// both files hold
function pairSpec({ path = "/things", id = "listThings", marks = "", shared = "string", extra = "" } = {}) {
  return `openapi: "3.1.0"
info:
  title: fixture
  version: "1.0.0"
security: []
paths:
  ${path}:
    get:
      operationId: ${id}
${marks}      responses:
        "200":
          description: OK.
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Shared"
${extra}components:
  schemas:
    Shared:
      type: object
      properties:
        id:
          type: ${shared}
`;
}
const marked = "      x-js-client: true\n";
const ownHost = `  /own-host:
    servers:
      - url: https://own.example
    get:
      operationId: readOwnHost
      responses:
        "200":
          description: OK.
`;

test("of sidecar.yml the client has the operations marked x-js-client, after its own", t => {
  const run = generate(t, pairSpec(), pairSpec({ path: "/keys", id: "listKeys", marks: marked, extra: ownHost }));
  if (!run) return;
  assert.equal(run.result.status, 0, run.result.stderr);
  const client = readFileSync(join(run.dir, "src/generated/client.ts"), "utf8");
  assert.deepEqual([...client.matchAll(/\{ id: "(\w+)"/g)].map(match => match[1]), ["listThings", "listKeys"]);
  const types = readFileSync(join(run.dir, "src/generated/openapi.ts"), "utf8");
  assert.equal([...types.matchAll(/^export interface Shared /gm)].length, 1);
});

for (const [name, sidecar, message] of [
  ["a path both specs have", pairSpec({ id: "listKeys", marks: marked }), /\/things is in both specs/],
  ["a shared schema that differs", pairSpec({ path: "/keys", id: "listKeys", marks: marked, shared: "integer" }), /components\/schemas\/Shared differs between the two specs/],
  ["no operation for the client", pairSpec({ path: "/keys", id: "listKeys" }), /marks no operation x-js-client/],
  ["a marker that is not a boolean", pairSpec({ path: "/keys", id: "listKeys", marks: `      x-js-client: "true"\n` }), /GET \/keys: x-js-client at line \d+ is not a boolean/],
  ["the client's operation at another host", pairSpec({ path: "/keys", id: "listKeys", marks: marked, extra: ownHost.replace("readOwnHost\n", "readOwnHost\n" + marked) }), /\/own-host is x-js-client at a server of its own/],
] as const) {
  test(`the generator refuses ${name}`, t => {
    const run = generate(t, pairSpec(), sidecar);
    if (!run) return;
    assert.notEqual(run.result.status, 0);
    assert.match(run.result.stderr, message);
  });
}
