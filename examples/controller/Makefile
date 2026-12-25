.PHONY: help sync format lint typecheck test check integration all

help:
	@echo 'sync         Install the locked environment'
	@echo 'format       Apply safe lint fixes and format'
	@echo 'lint         Check formatting and lint'
	@echo 'typecheck    Run strict mypy'
	@echo 'test         Run pytest'
	@echo 'check        Run lint, typecheck and test'
	@echo 'integration  Exercise the installed wheel and controller against the agent'
	@echo 'all          Run check and integration'

sync:
	uv sync --locked

format:
	uv run --locked ruff check --fix .
	uv run --locked ruff format .

lint:
	uv run --locked ruff format --check .
	uv run --locked ruff check .

typecheck:
	uv run --locked mypy .

test:
	uv run --locked pytest

check: lint typecheck test

integration:
	PYTHON_CLIENT_INTEGRATION=1 go test -count=1 -run '^TestPythonClient$$' ../../acceptance

all: check integration
