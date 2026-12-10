.PHONY: dev dev-down test e2e lint contracts migrate seed lessons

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
	@echo "==> Running Python lint"
	@if [ -f services/asr/pyproject.toml ] && command -v ruff >/dev/null 2>&1; then \
		(cd services/asr && ruff check .); \
	fi
	@echo "==> Running TypeScript lint"
	@if [ -d node_modules ]; then pnpm lint; fi

e2e:
	@if [ -d tests/e2e ]; then \
		echo "Running E2E acceptance suite..."; \
		$(COMPOSE) up -d --wait; \
	else \
		echo "tests/e2e not yet initialized"; \
	fi

lessons:
	@if [ -f services/asr/scripts/build_lessons.py ]; then \
		python3 services/asr/scripts/build_lessons.py; \
	else \
		echo "Lesson TTS builder not yet initialized (WP12)"; \
	fi
