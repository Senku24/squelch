// Builds a small language-neutral model (IR) from JSON Schema / OpenAPI 3.0 schemas.
//
// Type IR:
//   { k: "string" | "int" | "number" | "bool" | "datetime" | "json" }
//   { k: "named", name, external? }   external = defined by the OpenAPI output, not this IR
//   { k: "array", of }
//   { k: "literal", value }           a JSON Schema `const` (message discriminators)
//   { k: "enum", values }             inline enum, rendered as a string (or literal union in TS)
// Model IR:
//   { kind: "struct", name, fields: [{ json, type, required, nullable }], meta }
//   { kind: "enum", name, values, meta }
//   { kind: "alias", name, type, meta }

export function pascalCase(name) {
  return String(name)
    .replace(/[^a-zA-Z0-9]+/g, "_")
    .split("_")
    .filter(Boolean)
    .map((p) => p.charAt(0).toUpperCase() + p.slice(1))
    .join("");
}

export function camelCase(name) {
  const p = pascalCase(name);
  return p.charAt(0).toLowerCase() + p.slice(1);
}

function singular(name) {
  if (name.length > 3 && name.endsWith("s") && !name.endsWith("ss")) return name.slice(0, -1);
  return name;
}

function jsonPointer(doc, pointer) {
  if (!pointer || pointer === "/") return doc;
  return pointer
    .replace(/^\//, "")
    .split("/")
    .map((s) => s.replace(/~1/g, "/").replace(/~0/g, "~"))
    .reduce((node, key) => {
      if (node == null || !(key in node)) throw new Error(`Unresolvable JSON pointer ${pointer}`);
      return node[key];
    }, doc);
}

export class ModelBuilder {
  /**
   * @param {(ref: string) => { schema?: object, name: string, external?: boolean }} resolveRef
   */
  constructor(resolveRef) {
    this.resolveRef = resolveRef;
    this.models = new Map();
    this.shapes = new Map();
  }

  list() {
    return [...this.models.values()];
  }

  add(name, schema, meta = {}) {
    if (this.models.has(name)) {
      const prev = this.shapes.get(name);
      if (prev !== JSON.stringify(schema)) throw new Error(`Model name collision: ${name}`);
      if (Object.keys(meta).length) Object.assign(this.models.get(name).meta, meta);
      return this.models.get(name);
    }
    this.shapes.set(name, JSON.stringify(schema));

    if (schema.$ref && Object.keys(schema).every((k) => ["$ref", "title", "description"].includes(k))) {
      const model = { kind: "alias", name, type: this.typeOf(schema, name).type, meta };
      this.models.set(name, model);
      return model;
    }
    if (schema.enum && !schema.properties) {
      const model = { kind: "enum", name, values: schema.enum.filter((v) => v !== null), meta };
      this.models.set(name, model);
      return model;
    }

    const merged = this.mergeAllOf(schema);
    // Reserve the slot before walking fields so nested types are appended after the parent.
    const model = { kind: "struct", name, fields: [], meta };
    this.models.set(name, model);
    const required = new Set(merged.required || []);
    for (const [json, prop] of Object.entries(merged.properties || {})) {
      const { type, nullable } = this.typeOf(prop, `${name}${pascalCase(json)}`);
      model.fields.push({ json, type, required: required.has(json), nullable });
    }
    return model;
  }

  mergeAllOf(schema) {
    if (!schema.allOf) return schema;
    const merged = { type: "object", required: [...(schema.required || [])], properties: { ...(schema.properties || {}) } };
    for (const part of schema.allOf) {
      const resolved = part.$ref ? this.resolveRef(part.$ref).schema : part;
      if (!resolved) throw new Error(`allOf member cannot be resolved: ${part.$ref}`);
      const inner = this.mergeAllOf(resolved);
      merged.required.push(...(inner.required || []));
      Object.assign(merged.properties, inner.properties || {});
    }
    return merged;
  }

  typeOf(p, hint) {
    if (!p) return { type: { k: "json" }, nullable: false };
    if (p.$ref) {
      const target = this.resolveRef(p.$ref);
      if (!target.external) this.add(target.name, target.schema);
      return { type: { k: "named", name: target.name, external: !!target.external }, nullable: p.nullable === true };
    }
    if (p.allOf && p.allOf.length === 1) {
      const inner = this.typeOf(p.allOf[0], hint);
      return { type: inner.type, nullable: inner.nullable || p.nullable === true };
    }

    let nullable = p.nullable === true;
    let types = Array.isArray(p.type) ? [...p.type] : p.type ? [p.type] : [];
    if (types.includes("null")) nullable = true;
    types = types.filter((t) => t !== "null");

    if ("const" in p) return { type: { k: "literal", value: p.const }, nullable };
    if (p.enum) {
      if (p.enum.includes(null)) nullable = true;
      return { type: { k: "enum", values: p.enum.filter((v) => v !== null) }, nullable };
    }

    switch (types[0]) {
      case "string":
        return { type: p.format === "date-time" ? { k: "datetime" } : { k: "string" }, nullable };
      case "integer":
        return { type: { k: "int" }, nullable };
      case "number":
        return { type: { k: "number" }, nullable };
      case "boolean":
        return { type: { k: "bool" }, nullable };
      case "array": {
        const item = this.typeOf(p.items, singular(hint));
        return { type: { k: "array", of: item.type }, nullable };
      }
      case "object":
      default:
        if (p.properties) {
          const name = p.title || hint;
          this.add(name, p);
          return { type: { k: "named", name }, nullable };
        }
        return { type: { k: "json" }, nullable };
    }
  }
}

/** Loads every schema file in contracts/schemas and returns entries with metadata. */
export function loadMessageSchemas(fs, path, schemaDir) {
  const files = fs
    .readdirSync(schemaDir)
    .filter((f) => f.endsWith(".schema.json"))
    .sort();
  const docs = files.map((file) => ({ file, doc: JSON.parse(fs.readFileSync(path.join(schemaDir, file), "utf8")) }));
  const byId = new Map(docs.map(({ doc }) => [doc.$id, doc]));

  const entries = [];
  for (const { file, doc } of docs) {
    const isTopic = file.startsWith("topics.");
    const direction = file.startsWith("ws.client.") ? "client" : "server";
    const push = (schema, extra) => {
      if (!schema.title) throw new Error(`${file}: every message schema needs a "title" (type name)`);
      entries.push({ name: schema.title, schema, meta: isTopic ? { topic: extra } : { ws: direction, wsType: schema.properties?.type?.const } });
    };
    if (doc.title && (doc.type || doc.$ref)) push(doc);
    for (const [key, def] of Object.entries(doc.$defs || {})) push(def, key);
    for (const member of doc.oneOf || []) push(member);
  }

  const resolveRef = (ref) => {
    const [id, frag = ""] = ref.split("#");
    const m = /^\/components\/schemas\/([^/]+)$/.exec(frag);
    if (id === "openapi.json" && m) return { name: m[1], external: true };
    const doc = byId.get(id);
    if (!doc) throw new Error(`Unknown schema $id in $ref: ${ref}`);
    const schema = jsonPointer(doc, frag);
    if (!schema.title) throw new Error(`$ref target needs a "title": ${ref}`);
    return { name: schema.title, schema };
  };

  return { docs, entries, resolveRef };
}

export function buildMessageModels(fs, path, schemaDir) {
  const { entries, resolveRef } = loadMessageSchemas(fs, path, schemaDir);
  const builder = new ModelBuilder(resolveRef);
  for (const e of entries) builder.add(e.name, e.schema, e.meta);
  return builder.list();
}

export function buildOpenApiModels(openapiDoc) {
  const schemas = openapiDoc.components.schemas;
  const builder = new ModelBuilder((ref) => {
    const m = /^#\/components\/schemas\/([^/]+)$/.exec(ref);
    if (!m || !schemas[m[1]]) throw new Error(`Unresolvable OpenAPI $ref ${ref}`);
    return { name: m[1], schema: schemas[m[1]] };
  });
  for (const [name, schema] of Object.entries(schemas)) builder.add(name, schema);
  return builder.list();
}
