// Contract tests: every sample payload in contracts/examples validates against contracts/schemas,
// every message type and topic has a sample, known-bad payloads are rejected, and the generated
// bindings are up to date with the schemas.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { load as loadYaml } from "js-yaml";
import { buildMessageModels, buildOpenApiModels, loadMessageSchemas } from "../scripts/lib/model.mjs";
import { emitKotlinMessages, emitKotlinOpenApi, emitSwiftMessages, emitSwiftOpenApi, emitTypeScript } from "../scripts/lib/emitters.mjs";

const pkgRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = path.resolve(pkgRoot, "../..");
const schemaDir = path.join(repoRoot, "contracts/schemas");
const examplesDir = path.join(repoRoot, "contracts/examples");

const openapiDoc = loadYaml(fs.readFileSync(path.join(repoRoot, "contracts/openapi.yaml"), "utf8"));
const { docs, entries } = loadMessageSchemas(fs, path, schemaDir);

const ajv = new Ajv2020({ allErrors: true, strict: true, strictTypes: false });
addFormats(ajv);
// OpenAPI annotations that are not JSON Schema keywords; `components` lets refs like
// openapi.json#/components/schemas/Event resolve inside the wrapped document.
for (const keyword of ["components", "example"]) ajv.addKeyword({ keyword });
ajv.addSchema({ $id: "openapi.json", components: toJsonSchema(openapiDoc.components) });
for (const { doc } of docs) ajv.addSchema(doc);

/** OpenAPI 3.0 `nullable: true` -> JSON Schema `type: [T, "null"]` (and null in enums). */
function toJsonSchema(node) {
  if (Array.isArray(node)) return node.map(toJsonSchema);
  if (!node || typeof node !== "object") return node;
  const out = {};
  for (const [k, v] of Object.entries(node)) if (k !== "nullable") out[k] = toJsonSchema(v);
  if (node.nullable === true) {
    if (typeof out.type === "string") out.type = [out.type, "null"];
    if (Array.isArray(out.enum) && !out.enum.includes(null)) out.enum = [...out.enum, null];
    if (out.$ref) return { anyOf: [{ $ref: out.$ref }, { type: "null" }] };
  }
  return out;
}

function validatorFor(entry) {
  const doc = docs.find(({ doc }) => doc === entry.schema || Object.values(doc.$defs || {}).includes(entry.schema) || (doc.oneOf || []).includes(entry.schema));
  const { doc: root } = doc;
  if (root === entry.schema) return ajv.getSchema(root.$id);
  const defKey = Object.entries(root.$defs || {}).find(([, v]) => v === entry.schema)?.[0];
  if (defKey) return ajv.getSchema(`${root.$id}#/$defs/${defKey.replace(/~/g, "~0").replace(/\//g, "~1")}`);
  const idx = root.oneOf.indexOf(entry.schema);
  return ajv.getSchema(`${root.$id}#/oneOf/${idx}`);
}

const server = new Map(entries.filter((e) => e.meta.ws === "server").map((e) => [e.meta.wsType, validatorFor(e)]));
const client = new Map(entries.filter((e) => e.meta.ws === "client").map((e) => [e.meta.wsType, validatorFor(e)]));
const topics = new Map(entries.filter((e) => e.meta.topic).map((e) => [e.meta.topic, validatorFor(e)]));

const readJson = (file) => JSON.parse(fs.readFileSync(file, "utf8"));
const jsonFiles = (dir) =>
  fs
    .readdirSync(dir)
    .filter((f) => f.endsWith(".json"))
    .sort()
    .map((f) => path.join(dir, f));

function assertValid(validate, payload, label) {
  assert.ok(validate, `no schema for ${label}`);
  const ok = validate(payload);
  assert.ok(ok, `${label}: ${ajv.errorsText(validate.errors)}`);
}

test("every schema has a validator", () => {
  assert.ok(server.size >= 10, "server message schemas");
  assert.equal(client.size, 6, "client message schemas");
  assert.equal(topics.size, 12, "topic schemas");
  for (const [k, v] of [...server, ...client, ...topics]) assert.equal(typeof v, "function", k);
});

test("server WebSocket examples validate", () => {
  const seen = new Set();
  for (const file of jsonFiles(examplesDir)) {
    const payload = readJson(file);
    seen.add(payload.type);
    assertValid(server.get(payload.type), payload, path.basename(file));
  }
  assert.deepEqual([...server.keys()].filter((t) => !seen.has(t)), [], "server message types without an example");
});

test("client WebSocket examples validate", () => {
  const seen = new Set();
  for (const file of jsonFiles(path.join(examplesDir, "client"))) {
    const payload = readJson(file);
    seen.add(payload.type);
    assertValid(client.get(payload.type), payload, `client/${path.basename(file)}`);
    assertValid(ajv.getSchema("ws-client"), payload, `client/${path.basename(file)} (oneOf)`);
  }
  assert.deepEqual([...client.keys()].filter((t) => !seen.has(t)), [], "client message types without an example");
});

test("topic examples validate", () => {
  const seen = new Set();
  for (const file of jsonFiles(path.join(examplesDir, "topics"))) {
    const topic = path.basename(file, ".json");
    seen.add(topic);
    assertValid(topics.get(topic), readJson(file), `topics/${topic}`);
  }
  assert.deepEqual([...topics.keys()].filter((t) => !seen.has(t)), [], "topics without an example");
});

test("invalid payloads are rejected", () => {
  const highlight = readJson(path.join(examplesDir, "highlight.json"));
  const caption = readJson(path.join(examplesDir, "caption.json"));
  const raw = readJson(path.join(examplesDir, "topics/positions.raw.json"));
  const cases = [
    ["highlight with upper-case icao24", server.get("highlight"), { ...highlight, icao24: "A4C2F1" }],
    ["highlight score above 1", server.get("highlight"), { ...highlight, score: 1.2 }],
    ["highlight missing icao24 (must be explicit null)", server.get("highlight"), (({ icao24, ...rest }) => rest)(highlight)],
    ["caption without words", server.get("caption"), (({ words, ...rest }) => rest)(caption)],
    ["caption with bad feed_id", server.get("caption"), { ...caption, feed_id: "not-a-uuid" }],
    ["position from a non-permitted ADS-B source", topics.get("positions.raw"), { ...raw, source: "opensky" }],
    ["topic payload with future schema_version", topics.get("positions.raw"), { ...raw, schema_version: 2 }],
    ["subscribe with a 3-number bbox", client.get("subscribe"), { type: "subscribe", channel: "bbox", bbox: [1, 2, 3] }],
  ];
  for (const [label, validate, payload] of cases) assert.equal(validate(payload), false, `${label} should be rejected`);
});

test("a null highlight (no anchor) is valid", () => {
  const highlight = readJson(path.join(examplesDir, "highlight.json"));
  assertValid(server.get("highlight"), { ...highlight, icao24: null }, "highlight icao24=null");
});

test("generated TypeScript, Swift and Kotlin bindings are up to date", () => {
  const messages = buildMessageModels(fs, path, schemaDir);
  const api = buildOpenApiModels(openapiDoc);
  const expected = {
    "ts/messages.ts": emitTypeScript(messages),
    "swift/Sources/SquelchContracts/OpenAPIGen.swift": emitSwiftOpenApi(api),
    "swift/Sources/SquelchContracts/MessagesGen.swift": emitSwiftMessages(messages),
    "kotlin/src/main/kotlin/com/squelch/contracts/OpenAPIGen.kt": emitKotlinOpenApi(api),
    "kotlin/src/main/kotlin/com/squelch/contracts/MessagesGen.kt": emitKotlinMessages(messages),
  };
  for (const [rel, content] of Object.entries(expected)) {
    const onDisk = fs.readFileSync(path.join(pkgRoot, rel), "utf8");
    assert.equal(onDisk, content.endsWith("\n") ? content : `${content}\n`, `${rel} is stale; run make contracts`);
  }
});
