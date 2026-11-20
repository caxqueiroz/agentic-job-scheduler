# SQL

- `migrations/`: Postgres schema, managed with [goose](https://github.com/pressly/goose).
  Files are named `NNNNN_description.sql` with `-- +goose Up` and `-- +goose Down`
  sections. Each ticket that changes the schema uses the number range it is
  assigned; the skeleton (AJS-01) adds none.
- `queries/`: query definitions for [sqlc](https://sqlc.dev). Generated Go code
  goes to `gen/db` (do not edit it). Every query on job or run data must be
  scoped by namespace (`WHERE namespace_id = $1 ...`).

Commands, from the repository root:

```bash
make generate                          # buf generate + sqlc generate
DATABASE_URL=postgres://... make migrate-up
DATABASE_URL=postgres://... make migrate-down
```
