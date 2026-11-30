# Python task worker (ajs worker <module> ...) with the example jobs: the
# SDK's snippets (sdk/python/examples) and the end-to-end examples
# (examples/). Both are portions of the `examples` namespace package.
# Build context: the repository root.
FROM python:3.12-slim
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
WORKDIR /app
COPY sdk/python/pyproject.toml sdk/python/README.md ./
COPY sdk/python/src ./src
RUN pip install --no-cache-dir '.[otel]' && useradd --create-home --uid 10001 worker
COPY sdk/python/examples ./examples
COPY examples ./examples
COPY deploy/fake_slack.py ./deploy/
USER worker
ENTRYPOINT ["ajs"]
CMD ["worker", "examples.e2e"]
