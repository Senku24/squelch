.PHONY: dev dev-down test e2e lint contracts migrate seed lessons sim sim-sink sim-certs

COMPOSE := docker compose -f infra/docker-compose.yml
DATABASE_URL ?= postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable

dev:
	$(COMPOSE) up -d --wait
	$(COMPOSE) --profile init run --rm minio-init

dev-down:
	$(COMPOSE) down

migrate:
	@for f in db/migrations/*.up.sql; do \
		echo "Applying $$f..."; \
		PGPASSWORD=squelch psql "$(DATABASE_URL)" -v ON_ERROR_STOP=1 -f "$$f" || \
		$(COMPOSE) exec -T postgres psql -U squelch -d squelch -v ON_ERROR_STOP=1 < "$$f"; \
	done

seed:
	@if [ -f db/seed/dev.sql ]; then \
		$(COMPOSE) exec -T postgres psql -U squelch -d squelch -v ON_ERROR_STOP=1 < db/seed/dev.sql; \
	fi

contracts:
	@if [ -d packages/contracts ] && [ -f packages/contracts/package.json ]; then \
		pnpm --filter @squelch/contracts generate; \
	else \
		echo "packages/contracts not yet initialized (WP1)"; \
	fi

test:
	@echo "==> Running Go tests"
	@for mod in services/edge services/ingest services/relay services/fusion services/api services/notifier tools/simulator tools/loaders; do \
		if [ -f "$$mod/go.mod" ]; then (cd "$$mod" && go test ./...); fi; \
	done
	@(cd packages/contracts/go && go test ./...)
	@(cd packages/edgekit && go test ./...)
	@echo "==> Running Swift contract tests (macOS only)"
	@if command -v swift >/dev/null 2>&1 && [ "$$(uname)" = Darwin ]; then \
		(cd packages/contracts/swift && swift test -q); \
	fi
	@echo "==> Running Python tests"
	@if [ -f services/asr/pyproject.toml ]; then \
		(cd services/asr && .venv/bin/pytest -q 2>/dev/null || python3 -m pytest -q); \
	fi
	@echo "==> Running TypeScript tests"
	@if [ -d node_modules ]; then pnpm test; fi

lint:
	@echo "==> Running Go lint"
	@for mod in services/edge services/ingest services/relay services/fusion services/api services/notifier tools/simulator tools/loaders; do \
		if [ -f "$$mod/go.mod" ]; then (cd "$$mod" && go vet ./...); fi; \
	done
	@(cd packages/contracts/go && go vet ./...)
	@(cd packages/edgekit && go vet ./...)
	@echo "==> Running Python lint"
	@if [ -f services/asr/pyproject.toml ] && command -v ruff >/dev/null 2>&1; then \
		(cd services/asr && ruff check .); \
	fi
	@echo "==> Running TypeScript lint"
	@if [ -d node_modules ]; then pnpm lint; fi

# Acceptance scenarios. WP3: every simulator scenario streams its full length over the edge
# protocol to the reference sink (mTLS, CBOR) and is verified frame by frame. Later work packages
# add scenarios that run against the full local stack.
SIM_SPEED ?= 10
SIM_TTS ?= auto
e2e:
	@echo "==> Simulator scenarios (tts=$(SIM_TTS), speed=$(SIM_SPEED)x)"
	@cd tools/simulator && go run . e2e --tts $(SIM_TTS) --speed $(SIM_SPEED) --report-dir ../../.e2e-reports/simulator

# Run one scenario against a local ingest (or `make sim-sink` in another terminal).
SCENARIO ?= normal_tower
sim:
	@cd tools/simulator && go run . run --loop scenarios/$(SCENARIO).yaml

sim-sink:
	@cd tools/simulator && go run . sink

sim-certs:
	@cd tools/simulator && go run . certs --out certs

lessons:
	@if [ -f services/asr/scripts/build_lessons.py ]; then \
		python3 services/asr/scripts/build_lessons.py; \
	else \
		echo "Lesson TTS builder not yet initialized (WP12)"; \
	fi
