COMPOSE ?= docker compose
.PHONY: run build test lint migrate docker-up docker-down docker-logs smoke integration e2e load-test verify acceptance
run:
	go run ./cmd/gateway
build:
	go build ./...
	npm --prefix frontend run build
test:
	go test ./...
	go test -race ./...
lint:
	go vet ./...
	staticcheck ./...
	node scripts/format.mjs
	npm --prefix frontend run lint
migrate:
	go run ./cmd/migrate
docker-up:
	$(COMPOSE) up --build -d
docker-down:
	$(COMPOSE) --profile full down
docker-logs:
	$(COMPOSE) --profile full logs --tail=100 -f
smoke:
	node scripts/smoke.mjs
integration:
	node tests/accept.mjs
e2e:
	npm --prefix frontend test
load-test:
	node scripts/load.mjs
acceptance:
	sh scripts/accept.sh
verify: lint build test
	go mod verify
	govulncheck ./...
	npm --prefix frontend run contract
	npm --prefix frontend audit --audit-level=high
	$(COMPOSE) config --quiet
	$(COMPOSE) -f compose.yaml -f compose.full.yaml --profile full config --quiet
	node tests/cloud.mjs $(COMPOSE)
	kubeconform -strict -summary -kubernetes-version 1.34.0 deployments/kubernetes
	gitleaks dir --redact --no-banner .
	trivy fs --scanners vuln --severity HIGH,CRITICAL --exit-code 1 --skip-dirs frontend/node_modules .
