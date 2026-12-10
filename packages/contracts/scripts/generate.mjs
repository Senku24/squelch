// Regenerates every language binding from contracts/ (the source of truth).
//
//   contracts/openapi.yaml   -> Go (oapi-codegen: types, chi server, client), TypeScript (openapi-typescript),
//                               Swift + Kotlin models (lib/emitters.mjs)
//   contracts/schemas/*.json -> WebSocket and topic types for Go, TypeScript, Swift, Kotlin (lib/emitters.mjs)
//
// Output must be byte-for-byte stable: CI runs `make contracts && git diff --exit-code`.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { load as loadYaml } from "js-yaml";
import { buildMessageModels, buildOpenApiModels } from "./lib/model.mjs";
import { emitGo, emitKotlinMessages, emitKotlinOpenApi, emitSwiftMessages, emitSwiftOpenApi, emitTypeScript } from "./lib/emitters.mjs";

// Pinned so every machine and CI produce identical output.
const OAPI_CODEGEN_VERSION = "v2.9.0";
const OAPI_CODEGEN_PKG = "github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const pkgRoot = path.resolve(__dirname, "..");
const repoRoot = path.resolve(pkgRoot, "../..");
const openapiPath = path.join(repoRoot, "contracts/openapi.yaml");
const schemaDir = path.join(repoRoot, "contracts/schemas");

const openapiDoc = loadYaml(fs.readFileSync(openapiPath, "utf8"));
const messageModels = buildMessageModels(fs, path, schemaDir);
const openapiModels = buildOpenApiModels(openapiDoc);

function write(rel, content) {
  const file = path.join(pkgRoot, rel);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content.endsWith("\n") ? content : `${content}\n`);
  return file;
}

function oapiCodegen(args) {
  // Prefer an installed binary of the pinned version; otherwise `go run` the pinned module.
  const candidates = [process.env.OAPI_CODEGEN, path.join(process.env.HOME || "", "go/bin/oapi-codegen"), "oapi-codegen"].filter(Boolean);
  for (const bin of candidates) {
    try {
      const v = execFileSync(bin, ["--version"], { encoding: "utf8" });
      if (v.includes(OAPI_CODEGEN_VERSION)) return execFileSync(bin, args, { stdio: "ignore" });
    } catch {
      // try the next candidate
    }
  }
  // stdout only carries the "OpenAPI 3.1 not fully supported" notice; the code goes to the -o file.
  return execFileSync("go", ["run", `${OAPI_CODEGEN_PKG}@${OAPI_CODEGEN_VERSION}`, ...args], { stdio: ["ignore", "ignore", "inherit"], cwd: path.join(pkgRoot, "go") });
}

function generateGo() {
  const apiOut = path.join(pkgRoot, "go/openapi_gen.go");
  oapiCodegen(["-package", "contracts", "-generate", "types,chi-server,client", "-o", apiOut, openapiPath]);
  const msgs = write("go/messages_gen.go", emitGo(messageModels));
  execFileSync("gofmt", ["-w", msgs]);
}

function generateTypeScript() {
  const bin = path.join(pkgRoot, "../openapi-ts/node_modules/.bin/openapi-typescript");
  execFileSync(bin, [openapiPath, "-o", path.join(pkgRoot, "ts/openapi.d.ts")], { stdio: ["ignore", "ignore", "inherit"] });
  write("ts/messages.ts", emitTypeScript(messageModels));
}

function generateSwift() {
  write("swift/Sources/SquelchContracts/OpenAPIGen.swift", emitSwiftOpenApi(openapiModels));
  write("swift/Sources/SquelchContracts/MessagesGen.swift", emitSwiftMessages(messageModels));
}

function generateKotlin() {
  const dir = "kotlin/src/main/kotlin/com/squelch/contracts";
  write(`${dir}/OpenAPIGen.kt`, emitKotlinOpenApi(openapiModels));
  write(`${dir}/MessagesGen.kt`, emitKotlinMessages(messageModels));
}

// Remove outputs of the previous generator layout.
for (const stale of [
  "go/events_gen.go",
  "ts/events.ts",
  "swift/Sources/SquelchContracts/WebSocketGen.swift",
  "kotlin/src/main/kotlin/com/squelch/contracts/WebSocketGen.kt",
]) {
  fs.rmSync(path.join(pkgRoot, stale), { force: true });
}

generateGo();
generateTypeScript();
generateSwift();
generateKotlin();
console.log(`contracts: ${openapiModels.length} OpenAPI models, ${messageModels.length} message models generated.`);
