# ajs — Python SDK

Python SDK for the Agentic Job Scheduler. Later tickets add the job
definition layer (`@job`, `@task`, `>>`) and the Temporal task worker.

```bash
uv sync                  # create .venv with dev tools
uv run pytest            # tests
uv run ruff check .      # lint
uv run ruff format .     # format
uv run mypy src          # type check
uv run ajs-worker        # placeholder worker: logs and waits for SIGTERM
```
