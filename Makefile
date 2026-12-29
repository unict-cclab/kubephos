CLUSTER_LENS_VERSION := $(shell awk '/^[[:space:]]*ClusterLensVersion[[:space:]]*=/ {gsub(/"/, "", $$3); print $$3}' internal/managedcomponents/components.go)
MON_AGENT_VERSION := $(shell awk '/^[[:space:]]*MonAgentVersion[[:space:]]*=/ {gsub(/"/, "", $$3); print $$3}' internal/managedcomponents/components.go)
MENTAT_VERSION := $(shell awk '/^[[:space:]]*MentatVersion[[:space:]]*=/ {gsub(/"/, "", $$3); print $$3}' internal/managedcomponents/components.go)
NODE_BENCH_VERSION := $(shell awk '/^[[:space:]]*NodeBenchVersion[[:space:]]*=/ {gsub(/"/, "", $$3); print $$3}' internal/managedcomponents/components.go)

DEV_COMPOSE = docker compose --env-file deploy/dev.env -f compose.yaml -f compose.dev.yaml

.PHONY: up down ps logs build test managed-component-images cluster-lens-image mon-agent-image mentat-image node-bench-image simulator-image doctor migrate

up: build
	$(DEV_COMPOSE) up -d --wait --wait-timeout 300

down:
	$(DEV_COMPOSE) down

ps:
	$(DEV_COMPOSE) ps

logs:
	$(DEV_COMPOSE) logs -f app worker migrate

build: managed-image-archives simulator-image
	docker build --build-arg VERSION=dev -t kubephos:dev .
	docker image prune --force --filter label=io.kubephos.component

test: simulator-image
	python3 -m unittest discover -s scripts -p 'test_*.py'
	node --test components/cluster-lens/tests/*.test.cjs
	go test ./...
	cd components/cluster-lens/backend && go test ./...
	cd components/mon-agent && go test ./...
	cd components/mentat && go test ./...
	cd components/node-bench && go test ./...
	docker run --rm --network none --read-only --tmpfs /tmp -v "$(CURDIR)/simulator/engine/tests:/app/tests:ro" --entrypoint python kubephos:dev-simulator -m unittest tests.test_simulator
	npm --prefix frontend test

managed-component-images: cluster-lens-image mon-agent-image mentat-image node-bench-image

cluster-lens-image:
	docker build -t kubephos/cluster-lens:$(CLUSTER_LENS_VERSION) components/cluster-lens

mon-agent-image:
	docker build -t kubephos/mon-agent:$(MON_AGENT_VERSION) components/mon-agent

mentat-image:
	docker build -t kubephos/mentat:$(MENTAT_VERSION) components/mentat

node-bench-image:
	docker build -t kubephos/node-bench:$(NODE_BENCH_VERSION) components/node-bench

simulator-image:
	docker build -t kubephos:dev-simulator simulator/engine

doctor:
	$(DEV_COMPOSE) exec app kubephos doctor

migrate:
	$(DEV_COMPOSE) run --rm migrate update

.PHONY: managed-image-archives
managed-image-archives: managed-component-images
	mkdir -p managed-images
	docker image save -o managed-images/cluster-lens-$(CLUSTER_LENS_VERSION).tar kubephos/cluster-lens:$(CLUSTER_LENS_VERSION)
	docker image save -o managed-images/mon-agent-$(MON_AGENT_VERSION).tar kubephos/mon-agent:$(MON_AGENT_VERSION)
	docker image save -o managed-images/mentat-$(MENTAT_VERSION).tar kubephos/mentat:$(MENTAT_VERSION)
	docker image save -o managed-images/node-bench-$(NODE_BENCH_VERSION).tar kubephos/node-bench:$(NODE_BENCH_VERSION)
