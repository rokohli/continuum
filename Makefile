.PHONY: init dev stop test coding-image browser-mcp verify-smoke
init:
	@mkdir -p .continuum/coding/registry .continuum/verification
	@chmod 700 .continuum .continuum/coding .continuum/verification
	@chmod 755 .continuum/coding/registry
	@./init-env.sh

dev: init
	@REV=$${CONTINUUM_REVISION:-$$(git rev-parse --short HEAD 2>/dev/null || echo dev)}; \
	BUILD_TIME=$${CONTINUUM_BUILD_TIME:-$$(date -u +%Y-%m-%dT%H:%M:%SZ)}; \
	CONTINUUM_REVISION="$$REV" CONTINUUM_BUILD_TIME="$$BUILD_TIME" docker compose up --build -d

stop:
	docker compose stop

test:
	cd backend && go test ./...
	npm --prefix frontend run check
	npm --prefix runner run check

coding-image:
	docker build -t continuum-coding:local runner

browser-mcp:
	python3 scripts/setup_browser_mcp.py

verify-smoke:
	./scripts/verify_live.sh
