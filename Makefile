# pnpm version comes from package.json "packageManager"; fall back to npx when the local pnpm differs.
PNPM_VERSION := $(shell sed -n 's/.*"packageManager": "pnpm@\([^"]*\)".*/\1/p' package.json)
PNPM ?= $(if $(filter $(PNPM_VERSION),$(shell pnpm --version 2>/dev/null)),pnpm,npx -y pnpm@$(PNPM_VERSION))

.PHONY: dev dev-down test e2e e2e-stack latency lint contracts migrate seed lessons sim sim-sink sim-certs \
	asr-venv facilities content blockaudit retention obs-up dashboards loadtest loadtest-cdn loadtest-ws \
	drill-killswitch drill-legal chaos ios

COMPOSE := docker compose -f infra/docker-compose.yml
DATABASE_URL ?= postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable

# Infra first, then schema and dev seed, then ingest, relay and the simulator.
INFRA := postgres redis redpanda minio
dev:
	$(COMPOSE) up -d --wait $(INFRA)
	$(COMPOSE) --profile init run --rm minio-init
	@DATABASE_URL="$(DATABASE_URL)" ./scripts/migrate.sh
	@$(MAKE) --no-print-directory seed facilities content
	$(COMPOSE) up -d --build --wait

dev-down:
	$(COMPOSE) down

migrate:
	@DATABASE_URL="$(DATABASE_URL)" ./scripts/migrate.sh

seed:
	@if [ -f db/seed/dev.sql ]; then \
		$(COMPOSE) exec -T postgres psql -U squelch -d squelch -v ON_ERROR_STOP=1 < db/seed/dev.sql; \
	fi

contracts:
	@if [ -d packages/contracts ] && [ -f packages/contracts/package.json ]; then \
		$(PNPM) --filter @squelch/contracts generate; \
	else \
		echo "packages/contracts not yet initialized (WP1)"; \
	fi

test:
	@echo "==> Running Go tests"
	@for mod in services/edge services/ingest services/relay services/fusion services/api services/notifier tools/simulator tools/latency tools/loaders tools/loadtest tools/drills infra/observability/check; do \
		if [ -f "$$mod/go.mod" ]; then (cd "$$mod" && go test -short ./...); fi; \
	done
	@(cd packages/contracts/go && go test ./...)
	@(cd packages/edgekit && go test ./...)
	@echo "==> Running Swift contract tests (macOS only)"
	@if command -v swift >/dev/null 2>&1 && [ "$$(uname)" = Darwin ]; then \
		(cd packages/contracts/swift && swift test -q); \
		if [ -f apps/ios/SquelchKit/Package.swift ]; then (cd apps/ios/SquelchKit && swift test -q --filter SquelchCoreTests); fi; \
	fi
	@echo "==> Running Android unit tests (needs JDK 25 + Gradle)"
	@if [ -f apps/android/settings.gradle.kts ] && command -v gradle >/dev/null 2>&1; then \
		(cd apps/android && gradle --quiet testDebugUnitTest); \
	fi
	@echo "==> Running Python tests"
	@if [ -f services/asr/pyproject.toml ]; then \
		if [ ! -x services/asr/.venv/bin/pytest ]; then $(MAKE) --no-print-directory asr-venv; fi; \
		(cd services/asr && .venv/bin/pytest -q); \
	fi
	@echo "==> Running TypeScript tests"
	@if [ -d node_modules ]; then $(PNPM) test; fi

lint:
	@echo "==> Running Go lint"
	@for mod in services/edge services/ingest services/relay services/fusion services/api services/notifier tools/simulator tools/latency tools/loaders tools/loadtest tools/drills infra/observability/check; do \
		if [ -f "$$mod/go.mod" ]; then (cd "$$mod" && go vet ./...); fi; \
	done
	@(cd packages/contracts/go && go vet ./...)
	@(cd packages/edgekit && go vet ./...)
	@echo "==> Running Python lint"
	@if [ -f services/asr/pyproject.toml ]; then \
		if [ ! -x services/asr/.venv/bin/ruff ]; then $(MAKE) --no-print-directory asr-venv; fi; \
		(cd services/asr && .venv/bin/ruff check .); \
	fi
	@echo "==> Content and observability checks"
	@(cd services/api && go run ./cmd/contentload -check -content ../../content -telephony ../../data/telephony.csv)
	@if command -v swiftlint >/dev/null 2>&1 && [ -f apps/ios/.swiftlint.yml ]; then swiftlint --quiet --config apps/ios/.swiftlint.yml apps/ios; fi
	@if [ -f apps/android/settings.gradle.kts ] && command -v gradle >/dev/null 2>&1; then (cd apps/android && gradle --quiet ktlintCheck); fi
	@echo "==> Running TypeScript lint"
	@if [ -d node_modules ]; then $(PNPM) lint; fi

# Acceptance scenarios (needs ffmpeg; the edge daemon also needs libopus). WP3: every simulator scenario streams its full length over the edge
# protocol to the reference sink (mTLS, CBOR) and is verified frame by frame. Later work packages
# add scenarios that run against the full local stack.
SIM_SPEED ?= 10
SIM_TTS ?= auto
e2e:
	@echo "==> Simulator scenarios (tts=$(SIM_TTS), speed=$(SIM_SPEED)x)"
	@cd tools/simulator && go run . e2e --tts $(SIM_TTS) --speed $(SIM_SPEED) --report-dir ../../.e2e-reports/simulator
	@echo "==> Edge daemon against the simulator's raw radio input (WP4)"
	@cd services/edge && SQUELCH_SIM_TTS=$(SIM_TTS) SQUELCH_EDGE_E2E_SPEED=$(SIM_SPEED) go test -count=1 ./e2e/

# Acceptance against the real stack (Postgres, Redis, Redpanda, MinIO). WP5: ingest runs in-process and
# the simulator plays receiver_drop through it (C2: exact backfill, offline within 60 s). WP6/WP7: API,
# fusion and their database/Kafka tests.
e2e-stack:
	$(COMPOSE) up -d --wait $(INFRA)
	$(COMPOSE) --profile init run --rm minio-init
	@DATABASE_URL="$(DATABASE_URL)" ./scripts/migrate.sh
	@$(MAKE) --no-print-directory seed facilities content
	@echo "==> Stopping compose ingest/simulator: the e2e ingest must own the scenario feeds"
	@$(COMPOSE) stop simulator ingest >/dev/null 2>&1 || true
	@echo "==> Ingest against the local stack (receiver_drop, speed $(SIM_SPEED)x)"
	@cd services/ingest && INGEST_E2E=1 INGEST_E2E_SPEED=$(SIM_SPEED) SQUELCH_SIM_TTS=$(SIM_TTS) go test -count=1 -v ./e2e/
	@echo "==> Fusion against the local stack (WP7: block list never stored or published, adsb.lol outage)"
	@cd services/fusion && FUSION_E2E=1 FUSION_TEST_DATABASE_URL="$(DATABASE_URL)" DATABASE_URL="$(DATABASE_URL)" \
		KAFKA_BROKERS=localhost:19092 go test -race -count=1 ./...
	@echo "==> API against Postgres + Redpanda (A1, A3-A6, L2, webhooks, outbox, positions WebSocket, aircraft, search)"
	@cd services/api && API_TEST_DATABASE_URL="$(DATABASE_URL)" API_TEST_KAFKA_BROKERS=localhost:19092 go test -race -count=1 ./...

# WP5 air-to-ear latency gate (contracts/relay.md §5) against the running stack (`make dev`):
# simulator (host, real time, beeps) -> ingest :7443 -> relay :8088 -> headless LL-HLS player
# behind the 4G throttle. Pauses the compose simulator (same receiver; ingest allows one owner per
# feed) and restarts it afterwards. Exit 0 = p50 < 3 s and p95 < 6 s. Report: .latency/.
# Needs libopus (brew install opus / libopus-dev) and ffmpeg (beep encoding).
LATENCY_FEED ?= 0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b
LATENCY_SCENARIO ?= normal_tower
LATENCY_DURATION ?= 120s
LATENCY_BEEP_EVERY ?= 5s
LATENCY_THROTTLE ?= 4g
LATENCY_WARMUP ?= 10
LATENCY_INGEST_URL ?= wss://localhost:7443/v1/edge
RELAY_ORIGIN ?= http://localhost:8088
URL_SIGNING_KEY_CURRENT ?= dev-url-signing-key-current-change-me
LATENCY_DIR := $(CURDIR)/.latency
latency:
	@mkdir -p $(LATENCY_DIR) && rm -f $(LATENCY_DIR)/beeps.jsonl
	@cd tools/simulator && go build -o $(LATENCY_DIR)/simulator .
	@cd tools/latency && go build -o $(LATENCY_DIR)/latency ./cmd/latency
	@restart=; if [ -n "$$($(COMPOSE) ps -q simulator 2>/dev/null)" ]; then \
		echo "==> Pausing the compose simulator"; $(COMPOSE) stop simulator >/dev/null && restart=1; fi; \
	(cd tools/simulator && exec $(LATENCY_DIR)/simulator run --loop --speed 1 --target "$(LATENCY_INGEST_URL)" \
		--beep-every $(LATENCY_BEEP_EVERY) --beep-feed $(LATENCY_FEED) --beep-log $(LATENCY_DIR)/beeps.jsonl \
		scenarios/$(LATENCY_SCENARIO).yaml 2>$(LATENCY_DIR)/simulator.log) & sim=$$!; \
	trap 'kill $$sim 2>/dev/null; wait $$sim 2>/dev/null; [ -n "$$restart" ] && $(COMPOSE) start simulator >/dev/null' EXIT INT TERM; \
	echo "==> Simulator beeping on $(LATENCY_FEED) every $(LATENCY_BEEP_EVERY); warming up $(LATENCY_WARMUP)s"; \
	sleep $(LATENCY_WARMUP); \
	echo "==> Playing $(RELAY_ORIGIN) for $(LATENCY_DURATION) (throttle: $(LATENCY_THROTTLE))"; \
	URL_SIGNING_KEY_CURRENT="$(URL_SIGNING_KEY_CURRENT)" $(LATENCY_DIR)/latency --origin $(RELAY_ORIGIN) --feed $(LATENCY_FEED) \
		--beep-log $(LATENCY_DIR)/beeps.jsonl --duration $(LATENCY_DURATION) --throttle $(LATENCY_THROTTLE) \
		--report $(LATENCY_DIR)/report.json --metrics $(LATENCY_DIR)/air_to_ear.prom

# Run one scenario against a local ingest (or `make sim-sink` in another terminal).
SCENARIO ?= normal_tower
sim:
	@cd tools/simulator && go run . run --loop scenarios/$(SCENARIO).yaml

sim-sink:
	@cd tools/simulator && go run . sink

sim-certs:
	@cd tools/simulator && go run . certs --out certs

PYTHON ?= python3.14
asr-venv:
	$(PYTHON) -m venv services/asr/.venv && services/asr/.venv/bin/pip install -q -e "services/asr[dev]"

# iOS app build for the simulator (needs Xcode + XcodeGen).
ios:
	cd apps/ios && xcodegen generate && xcodebuild -project Squelch.xcodeproj -scheme Squelch -destination 'generic/platform=iOS Simulator' build

lessons:
	@if [ ! -x services/asr/.venv/bin/python ]; then $(MAKE) --no-print-directory asr-venv; fi
	services/asr/.venv/bin/python services/asr/scripts/build_lessons.py $(ARGS)

# Facility geometry for AutoSwitch (WP11); run after `make migrate`.
facilities:
	@cd services/api && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/facilities -dir ../../data/facilities

# Lessons, stamps and airline telephony into Postgres (WP12).
content:
	@cd services/api && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/contentload -content ../../content -telephony ../../data/telephony.csv

# WP15: block-list audit (exit 1 if a blocked aircraft is stored anywhere) and a forced retention pass.
blockaudit:
	@cd services/api && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/blockaudit $(ARGS)
retention:
	@cd services/api && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/retention -force

# WP15 observability, load, drills and chaos (see infra/observability, tools/loadtest, tools/drills, tools/chaos).
obs-up:
	$(COMPOSE) --profile observability up -d
dashboards:
	python3 infra/observability/grafana/gen_dashboards.py
loadtest-cdn:
	@cd tools/loadtest && go run ./cmd/loadtest cdn $(ARGS)
loadtest-ws:
	@cd tools/loadtest && go run ./cmd/loadtest ws $(ARGS)
loadtest: loadtest-cdn loadtest-ws
drill-killswitch:
	@cd tools/drills && go run ./cmd/drill killswitch $(ARGS)
drill-legal:
	@cd tools/drills && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/drill legal $(ARGS)
chaos:
	tools/chaos/all.sh
