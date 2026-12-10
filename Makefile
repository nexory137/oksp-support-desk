REPEATS ?= 30
WARMUP ?= 5
VUS ?= 10
DURATION ?= 1m
DATASET ?= local
RESET ?= 0
OP ?= all

.PHONY: up down logs build seed-demo seed-small seed-work seed-counts k6-smoke k6-baseline k6-load k6-profile test-unit test

up:
	docker compose up --build -d

down:
	docker compose down

logs:
	docker compose logs app db

build:
	docker compose build app

seed-demo:
	docker compose run --rm --build --entrypoint /usr/local/bin/seed-demo app

seed-small:
	docker compose run --rm --build -e "RESET=$(RESET)" --entrypoint /usr/local/bin/seed app small

seed-work:
	docker compose run --rm --build -e "RESET=$(RESET)" --entrypoint /usr/local/bin/seed app work

seed-counts:
	docker compose run --rm --build --entrypoint /usr/local/bin/seed app counts

k6-smoke:
	docker compose run --rm -e MODE=smoke -e "DATASET=$(DATASET)" k6

k6-baseline:
	docker compose run --rm -e MODE=baseline -e "DATASET=$(DATASET)" -e "REPEATS=$(REPEATS)" -e "WARMUP=$(WARMUP)" k6

k6-load:
	docker compose run --rm -e MODE=load -e "DATASET=$(DATASET)" -e "VUS=$(VUS)" -e "DURATION=$(DURATION)" k6

k6-profile:
	powershell -NoProfile -ExecutionPolicy Bypass -File perf/profile.ps1 -Dataset "$(DATASET)" -Repeats "$(REPEATS)" -Warmup "$(WARMUP)" -Operation "$(OP)"

test-unit:
	go test -count=1 -v ./internal/service ./internal/seed

test:
	docker compose -f compose.test.yaml up --abort-on-container-exit --exit-code-from tests
