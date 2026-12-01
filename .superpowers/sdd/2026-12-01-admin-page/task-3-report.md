# Task 3 report: Admin Tokens tab

Status: done. Tests (945), tsc -b and eslint pass.

Files: ui/src/pages/admin/{TokensTab,NewTokenDialog}.tsx, scopes.ts, TokensTab.test.tsx.
Also edited AdminPage.test.tsx: its "Coming soon" assertion on the Tokens tab now looks for the "New token" button.

Notes:
- Revoke state is the Token object; a test reorders and reloads the list while the confirm is open and checks revokeToken gets the original id.
- NewTokenDialog mounts its body only while open, so the secret leaves the DOM at close (Chakra's exit presence never unmounts in jsdom).
- Added a Refresh button (needed to test reload-while-confirm-open).
- Scope hints sit beside, not inside, the checkbox labels so the accessible name is "Read", "Run" etc.
- Went implementation-first for the tab (the red step was not observed separately).
