.PHONY: init dev stop test test-clean coding-image browser-mcp verify-smoke verify-writable-files backup backup-drill
init:
	@mkdir -p .continuum/coding/registry .continuum/verification .continuum/backups
	@chmod 700 .continuum .continuum/coding .continuum/verification
	@chmod 755 .continuum/coding/registry .continuum/backups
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

verify-writable-files:
	./scripts/verify_writable_files.sh

test-clean:
	@containers=$$(docker ps -a --format '{{.Names}}' | grep -E '^continuum-(integration|more|test|.*preview|.*browser)-' || true); \
	if [ -n "$$containers" ]; then docker rm -f $$containers; else echo "No orphaned Continuum test containers found."; fi

backup:
	python3 scripts/backup_ops.py backup

backup-drill:
	python3 scripts/backup_ops.py drill
