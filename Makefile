.PHONY: init dev stop test coding-image
init:
	@mkdir -p .continuum/coding/registry
	@chmod 700 .continuum .continuum/coding
	@chmod 755 .continuum/coding/registry
	@./init-env.sh

dev: init
	docker compose up --build -d

stop:
	docker compose stop

test:
	cd backend && go test ./...
	npm --prefix frontend run check
	npm --prefix runner run check

coding-image:
	docker build -t continuum-coding:local runner
