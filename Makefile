.PHONY: help build run format check check-go check-gofmt check-python check-scripts
.PHONY: test test-go test-python race integration all check-release

# uv updates one shared workspace environment, even with different projects.
.NOTPARALLEL:

projects := python examples/controller examples/workload

help:
	@echo 'build          Build ./remote-agent for this host without cgo'
	@echo 'run            Build and serve in developer mode'
	@echo 'format         Apply safe Ruff fixes and format Python and Go sources'
	@echo 'check          Run static checks and tests'
	@echo 'check-go       Check Go formatting, modules, vet and fix suggestions'
	@echo 'check-gofmt    Check Go formatting only'
	@echo 'check-python   Run Ruff and mypy on the client, examples and scripts'
	@echo 'check-scripts  Run Ruff and mypy on release scripts only'
	@echo 'test           Run Go and Python tests'
	@echo 'test-go        Run Go tests including acceptance'
	@echo 'test-python    Run client and example tests'
	@echo 'race           Run Go tests with the race detector (needs a C compiler)'
	@echo 'integration    Test the installed Python wheel against the agent'
	@echo 'all            Run check, race and integration'
	@echo 'check-release  Check release scripts and assembly (needs a clean checkout)'

build:
	CGO_ENABLED=0 go build -o ./remote-agent ./cmd/remote-agent

run: build
	exec ./remote-agent serve --dev

format:
	gofmt -w .
	set -e; for project in $(projects); do \
		uv run --locked --directory "$$project" ruff check --fix .; \
		uv run --locked --directory "$$project" ruff format .; \
	done
	uv run --locked --project python ruff check --fix scripts
	uv run --locked --project python ruff format scripts

check: check-go check-python test

check-go: check-gofmt
	go mod tidy -diff
	go vet ./...
	go fix -newexpr=false -diff ./...

# gofmt succeeds even when it lists files that need formatting.
check-gofmt:
	@unformatted="$$(gofmt -l .)" || exit 1; \
	if [ -n "$$unformatted" ]; then \
		printf 'Not formatted with gofmt:\n%s\n' "$$unformatted"; \
		gofmt -d .; \
		exit 1; \
	fi

check-python: check-scripts
	set -e; for project in $(projects); do \
		uv run --locked --directory "$$project" ruff format --check .; \
		uv run --locked --directory "$$project" ruff check .; \
		uv run --locked --directory "$$project" mypy .; \
	done

check-scripts:
	uv run --locked --project python ruff format --check scripts
	uv run --locked --project python ruff check scripts
	uv run --locked --project python mypy scripts

test: test-go test-python

test-go:
	go test ./...

# Separate pytest runs keep same-named test modules from colliding.
test-python:
	set -e; for project in $(projects); do \
		uv run --locked --directory "$$project" pytest; \
	done

race:
	CGO_ENABLED=1 go test -race ./...

integration:
	PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -run '^TestPythonClient$$' ./acceptance

all: check race integration

check-release: check-scripts
	uv run --locked --project python pytest scripts
