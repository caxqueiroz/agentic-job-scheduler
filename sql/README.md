# SQL

- `migrations/`: Postgres schema, managed with [goose](https://github.com/pressly/goose).
  Files are named `NNNNN_description.sql` with `-- +goose Up` and `-- +goose Down`
  sections. Each ticket that changes the schema uses the number range it is
  assigned; the skeleton (AJS-01) adds none, the API (AJS-03, range
  00001-00019) adds 00001-00006; business calendars use 00060-00069. `sql/embed.go` embeds them so the API
  (`AJS_MIGRATE=up`) and tests apply them without the source tree.
- `queries/`: query definitions for [sqlc](https://sqlc.dev). Generated Go code
  goes to `gen/db` (do not edit it). Every query on job or run data must be
  scoped by namespace (`WHERE namespace_id = $1 ...`). The exceptions are the
  token lookup by hash (it is how the namespace is found) and the namespaces
  table itself. Composite foreign keys keep every version, run and task run
  in the namespace of its parent.
- Run status writes from the API are conditional on the current status, so
  they never overwrite a terminal status written by the orchestrator.

Commands, from the repository root:

```bash
make generate                          # buf generate + sqlc generate
DATABASE_URL=postgres://... make migrate-up
DATABASE_URL=postgres://... make migrate-down
```
