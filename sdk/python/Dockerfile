# Python task worker (ajs worker <module>) with the example jobs.
# Build context: sdk/python.
FROM python:3.12-slim
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
WORKDIR /app
COPY pyproject.toml README.md ./
COPY src ./src
RUN pip install --no-cache-dir . && useradd --create-home --uid 10001 worker
COPY examples ./examples
USER worker
ENTRYPOINT ["ajs"]
CMD ["worker", "examples.e2e"]
