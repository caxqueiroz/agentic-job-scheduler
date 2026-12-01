# Task 6: Admin About tab

Status: done.

- `ui/src/pages/admin/AboutTab.tsx`: version and checked time, a 7-row Components table (state, detail, last OK, latency in ms), the workers line with the jobs without workers, and a Task queues table with a copy button per queue and Load more. Health polls every 30 s. Queues come from one `useQuery` per first page with `Promise.allSettled` over that page; a failed lookup shows "—" with the error in its title.
- Shared helpers: `ui/src/ui/health.ts` (healthLabels, state table, healthWord), used by HealthTile, Home Health and the About tab. `ui/src/ui/CopyButton.tsx` moved out of EventsTab and used by both.
- Tests: `AboutTab.test.tsx`, 8 tests, seen failing first. `npm test` 946 passed, `tsc -b` and `eslint .` clean.
- Concern: ui/node_modules was missing, so I ran `npm ci`.
