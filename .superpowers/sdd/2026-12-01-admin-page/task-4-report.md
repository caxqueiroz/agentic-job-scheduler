# Task 4 report: Admin Webhooks tab

Status: DONE. Files: ui/src/pages/admin/{WebhooksTab,NewWebhookDialog}.tsx, WebhooksTab.test.tsx (12 tests).

- Table lists every job webhook (ListWebhooks jobName ""), job links to /jobs/<name>/events, kind Runs / Event: x, Copy per path, Delete via ConfirmDialog (target kept as whole object, not row index).
- New webhook dialog: filter + select job (listJobs, up to 500 names), event name validated with ^[a-z][a-z0-9_]{0,62}$, replace warning for run and event webhooks, SecretBox, Done.
- Secret lives only in dialog state; body renders only while open, so it is dropped immediately on close (jsdom keeps the closed Chakra dialog shell mounted, so a plain unmountOnExit was not enough).
- Placeholder option reads "Select a job" so "Pick a job" is only the validation error.
- backend.tsx not touched. npm test (950), tsc -b, eslint all pass.
