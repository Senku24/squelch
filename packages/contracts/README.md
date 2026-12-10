# @squelch/contracts

Generated bindings for `contracts/` (the source of truth). Never edit generated files; change `contracts/` and run `make contracts`.

| Output | From | Tool |
| --- | --- | --- |
| `go/openapi_gen.go` | `contracts/openapi.yaml` | oapi-codegen v2.4.1 (types, chi server, client) |
| `go/messages_gen.go` | `contracts/schemas/*.json` | `scripts/lib/emitters.mjs` (+ `DecodeWsServerMessage`, `TopicPayloads`) |
| `ts/openapi.d.ts` | `contracts/openapi.yaml` | openapi-typescript |
| `ts/messages.ts` | `contracts/schemas/*.json` | `scripts/lib/emitters.mjs` (`WsServerMessage`, `TOPICS`, `TopicPayloads`) |
| `swift/Sources/SquelchContracts/*Gen.swift` | both | `scripts/lib/emitters.mjs` (`Codable` structs, `WsServerMessage` enum) |
| `kotlin/src/main/kotlin/.../*Gen.kt` | both | `scripts/lib/emitters.mjs` (kotlinx.serialization, `WsServerMessageSerializer`) |

Adding a message: add a schema with a `title` to `contracts/schemas/`, a sample to `contracts/examples/`, then `make contracts && make test`. The tests fail if a message type or topic has no sample, if a sample does not validate, or if generated files are stale.

Tests: `pnpm --filter @squelch/contracts test` (schemas + samples + freshness), `go test ./...` in `go/` (strict decode of every sample), `swift test` in `swift/` (macOS).
