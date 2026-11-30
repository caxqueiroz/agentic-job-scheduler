# UI Foundation Implementation Plan (UI redesign PR 1)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move today's UI onto Chakra UI v3 inside an Airflow-style app shell, with a sidebar, a header, a light/dark theme, ⌘K search and TanStack Query. Every existing feature keeps working, and the e2e flow stays green.

**Architecture:** One provider stack (`src/providers.tsx`) wraps the app: Chakra's system with our status tokens, colour mode, the TanStack QueryClient and the router. It is shared by `main.tsx` and the tests. `AppShell` replaces today's `<header>`. Pages are ported one by one to Chakra components and shared parts (`StatusBadge`, `PageHeader`, `DataTable`, states). `styles.css` is deleted at the end. Routes are lazy-loaded per page. No server change.

**Tech Stack:** React 19, react-router 7, Chakra UI v3 (`@chakra-ui/react`, `@emotion/react`, `next-themes` for colour mode, as Chakra v3's own setup does), `@tanstack/react-query` v5, `@tanstack/react-table` v8, `cmdk`, `react-icons` (the `lu` set). Testing uses Vitest, Testing Library and Playwright.

**Spec:** `docs/superpowers/specs/2026-11-30-ui-redesign-design.md` (Goals 1; Design › UI; Quality; Delivery order item 1).

**Branch / worktree:** `feat/ui-foundation` in `/Users/cq/Dev/agentic-job-scheduler-ui`, from `feat/business-calendars` (df46d75). Run `npm ci` in `ui/` first.

## Global Constraints

- No feature change in this PR. Everything today's UI does still works: approvals, event waits, late badges, failure explanations, logs, calendars, retry, cancel and the timeline/graph views.
- Keep every accessible name the tests and `ui/e2e/flow.spec.ts` use. Examples: label "API token", button "Sign in", text "Namespace:", label "Search", list "Tasks", button "Cancel run", log "Task logs", group "Approval review", label "Comment". The run status badge in the page heading keeps the class `badge`, because e2e uses `h1 .badge`.
- Dependencies are pinned to exact versions (no `^`) for every new package. Use the newest stable release at install time. `npm ci` must work from the committed lockfile.
- Status colours: one palette serves both themes, and every status also has an icon, so colour is never the only signal. The statuses are every `RunStatus` value plus the task statuses the UI shows today (`src/status.ts`).
- Theme: it follows the system setting by default, and a toggle in the header switches light, dark and system. The choice is stored in `localStorage` under `ajs.colorMode`.
- Times show in the browser's time zone with UTC on hover (`title`), as `src/format.ts` does today. Keep its functions.
- Polling: running runs every 5 s, lists every 30 s, nothing on pages about the past. Polling pauses while the tab is hidden.
- First load stays under 500 KB gzip. Routes are split per page with `React.lazy`.
- Basic accessibility: everything works from the keyboard, focus is visible, every control has a label, and contrast is AA in both themes for text and status badges.
- Repo rules: TypeScript strict, `npm run lint`, `npm run typecheck` and `npm test` all clean. Never edit `src/gen`. Synthetic data only in tests.
- Commit trailers: `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc`. Do not push.

## Review Focus

1. **Phone width** (the e2e `phone` project, Pixel 7): the sidebar becomes a drawer opened by a "Menu" button, and wide tables scroll inside their own box instead of the page. Test in Task 3 and the e2e run in Task 7.
2. **Dark mode:** status badges and links stay readable, and no hard-coded light colours are left over from `styles.css`. Test in Task 1 (the token map covers every status in both modes) and Task 7 (e2e dark project).
3. **A token that expires or is revoked mid-session:** the next API call that fails with `unauthenticated` returns to the sign-in page, as today, and does not leave a broken shell. Test in Task 2.
4. **Polling:** it stops when a run finishes and while the tab is hidden, and a slow response for an old page never overwrites the new page's data. Test in Task 2.
5. **⌘K while typing in a text field:** Cmd/Ctrl+K still opens the palette, but plain `k` typed in the "Search" field never does. Test in Task 4.

---

### Task 1: Dependencies, theme and providers

**Files:**
- Modify: `ui/package.json`, `ui/package-lock.json`, `ui/src/main.tsx`
- Create: `ui/src/theme.ts`, `ui/src/providers.tsx`, `ui/src/colorMode.tsx`, `ui/src/theme.test.ts`
- Modify: `ui/src/test/setup.ts` and the shared render helper the tests use (`ui/src/test/backend.tsx` or a new `ui/src/test/render.tsx`)

**Interfaces:**
- Produces: `system` (Chakra `createSystem(defaultConfig, …)`) with semantic tokens `status.<name>.fg`, `status.<name>.bg` and `status.<name>.border` for light and dark. `statusStyle(status: string): { palette: string; icon: IconType; label: string }` in `theme.ts`, which covers every status in `src/status.ts`. Unknown statuses get a neutral style.
- Produces: `<Providers queryClient? router="browser"|"memory" initialEntries?>` in `providers.tsx`, used by `main.tsx` and the tests. `useColorMode(): { mode: "light"|"dark"|"system"; resolved: "light"|"dark"; setMode(m) }` in `colorMode.tsx` (built on `next-themes`, storage key `ajs.colorMode`, class on `<html>`).
- Produces: `renderApp(ui, opts?)` test helper, which renders inside `Providers` with a memory router and a fresh QueryClient with retries off.

- [ ] **Step 1: Write failing tests** in `theme.test.ts`:
  - `statusStyle` returns a palette, icon and label for every status listed in `src/status.ts`, and a neutral style for `"weird"`.
  - The light and dark token values of each status differ in background.
  - `useColorMode` defaults to `system`.
  - `setMode("dark")` puts the `dark` class on `document.documentElement` and stores `dark` under `ajs.colorMode`.
- [ ] **Step 2:** `npm test -- theme` → FAIL (modules missing).
- [ ] **Step 3:** Install the packages (exact versions) and write `theme.ts`, `colorMode.tsx` and `providers.tsx`. Switch `main.tsx` to `<Providers>`. Keep `styles.css` imported for now so the unported pages still look as they do.
- [ ] **Step 4:** `npm test` (whole suite) and `npm run typecheck` → PASS. The existing tests pass unchanged, apart from switching their render helper to `renderApp`.
- [ ] **Step 5: Commit** `feat(ui): chakra ui, theme tokens and colour mode`

### Task 2: Data layer on TanStack Query

**Files:**
- Modify: `ui/src/useQuery.ts`, `ui/src/session.tsx` (only the 401 path, if needed)
- Test: `ui/src/useQuery.test.tsx` (create)

**Interfaces:**
- Consumes: `Providers` (QueryClient).
- Produces: the same exported `useQuery<T>(key: string, fetcher: () => Promise<T>, opts?: { pollMs?: (data: T | undefined) => number | null }): { data; error: string | null; loading: boolean; reload(): void }`. It is now implemented on `@tanstack/react-query`: `queryKey: [key]`, `refetchInterval` from `pollMs` (`null` → `false`), `refetchIntervalInBackground: false`, `retry: false`, and errors through `errorMessage`. Pages do not change in this task. Also export `queryKeys` helpers only if a page needs to invalidate (`reload` covers today's uses).
- Mutations keep their current call sites. After a mutation the page calls `reload()` as today.

- [ ] **Step 1: Write failing tests:**
  - `pollsUntilPollMsReturnsNull` (fake timers: 3 fetches at 5 s, then stops once the data says finished);
  - `pausesWhileHidden` (set `document.visibilityState` to hidden and fire `visibilitychange`: no fetch over 20 s);
  - `oldKeyResponseIsDropped` (key A resolves after key B; data shows B);
  - `reloadRefetches`;
  - `unauthenticatedSignsOut` (the transport answers `unauthenticated` → the sign-in page with label "API token" shows).

  The last one goes in `App.test.tsx` if the session logic lives there.
- [ ] **Step 2:** `npm test -- useQuery` → FAIL on the new behaviour where today's hook differs (at least `reloadRefetches` passes either way; note which fail in the report).
- [ ] **Step 3:** Reimplement the hook.
- [ ] **Step 4:** `npm test` → PASS.
- [ ] **Step 5: Commit** `refactor(ui): useQuery on tanstack query`

### Task 3: App shell and sign-in page

**Files:**
- Create: `ui/src/shell/AppShell.tsx`, `ui/src/shell/Sidebar.tsx`, `ui/src/shell/Header.tsx`, `ui/src/shell/AppShell.test.tsx`
- Modify: `ui/src/App.tsx` (use `AppShell`; restyle `SignIn` with Chakra and keep its labels and texts)

**Interfaces:**
- Produces: `<AppShell session>{routes}</AppShell>`.
  - **Sidebar:** items Jobs (`/jobs`), Runs (`/runs`), Calendars (`/calendars`). Pages that don't exist yet get no item. The active item is shown with `aria-current="page"`. The product name "Agentic Job Scheduler" sits at the top. On narrow screens (below Chakra `md`) the sidebar is a drawer behind an icon button labelled "Menu".
  - **Header:** `Namespace: <strong>{ns}</strong>` (same text as today), the theme toggle (a menu button labelled "Theme" with Light, Dark and System), a "Search" hint button that opens ⌘K (Task 4 wires it; in this task it renders disabled), and a "Sign out" button.

- [ ] **Step 1: Write failing tests** in `AppShell.test.tsx`:
  - The sidebar has links Jobs, Runs and Calendars, and the current route's link has `aria-current="page"`.
  - Choosing Dark in "Theme" sets the `dark` class.
  - "Sign out" returns to sign-in.
  - At a narrow width (mock `matchMedia`), the links are hidden until "Menu" is pressed, and choosing a link closes the drawer.
- [ ] **Step 2:** `npm test -- AppShell` → FAIL.
- [ ] **Step 3:** Implement and wire into `App.tsx`. Remove the old header markup.
- [ ] **Step 4:** `npm test` → PASS.
- [ ] **Step 5: Commit** `feat(ui): app shell with sidebar, header and theme toggle`

### Task 4: ⌘K command palette

**Files:**
- Create: `ui/src/shell/CommandPalette.tsx`, `ui/src/shell/CommandPalette.test.tsx`
- Modify: `ui/src/shell/Header.tsx` (enable the Search button), `ui/src/shell/AppShell.tsx` (mount the palette and the global shortcut)

**Interfaces:**
- Consumes: `useQuery` (jobs list via the existing `ListJobs` call used by `JobsPage`), react-router `useNavigate`.
- Produces: `<CommandPalette open onOpenChange />`. It is a Chakra Dialog holding a `cmdk` list in three groups:
  - **Pages:** Jobs, Runs, Calendars.
  - **Jobs:** every job name, which goes to `/jobs/<name>`.
  - **Runs:** shown only when the input is a full UUID. The item "Open run <first 8 chars>" goes to `/runs/<uuid>`.

  The shortcut is Meta+K or Ctrl+K, and it works even when focus is in an input. Esc closes the palette.

- [ ] **Step 1: Write failing tests:**
  - Ctrl+K opens the dialog (role dialog, name "Search").
  - Typing part of a job name and pressing Enter navigates to the job page.
  - Pasting a UUID shows "Open run 0000000a", and Enter navigates.
  - Esc closes the dialog.
  - Typing `k` in the Jobs page's "Search" field does not open it (Review Focus 5).
  - Meta+K while focused in that field does open it.
- [ ] **Step 2:** `npm test -- CommandPalette` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `npm test` → PASS.
- [ ] **Step 5: Commit** `feat(ui): command palette on cmd-k`

### Task 5: Shared components and list pages

**Files:**
- Create: `ui/src/ui/StatusBadge.tsx`, `ui/src/ui/PageHeader.tsx`, `ui/src/ui/DataTable.tsx`, `ui/src/ui/States.tsx` (`Loading`, `ErrorState`, `EmptyState`), `ui/src/ui/ui.test.tsx`
- Modify: `ui/src/pages/JobsPage.tsx`, `ui/src/pages/RunsPage.tsx`, `ui/src/pages/RunsTable.tsx`, `ui/src/pages/CalendarsPage.tsx`, `ui/src/pages/CalendarPage.tsx`, `ui/src/components.tsx` (move what the new parts replace; delete what becomes unused)

**Interfaces:**
- Produces:
  - `StatusBadge({ status, late? })`: icon and label from `statusStyle`, `className="badge"`, `late` adds the existing "late by …" text.
  - `PageHeader({ title, badge?, actions?, children? })`: renders `h1`.
  - `DataTable<T>({ columns: ColumnDef<T>[]; data: T[]; caption: string; empty: string; getRowId })`: built on TanStack Table. It renders a `<table>` with `aria-label={caption}` inside a horizontally scrolling box. Sorting is off unless a column enables it.
  - `Loading`, `ErrorState({ message, onRetry? })`, `EmptyState({ children })`.

- [ ] **Step 1: Write failing tests** in `ui.test.tsx`:
  - `StatusBadge` shows the label and an icon (`aria-hidden`) for each status, and has class `badge`.
  - `DataTable` renders its caption name, rows and the empty text, and keeps a scroll container.
  - `ErrorState` calls `onRetry`.
- [ ] **Step 2:** `npm test -- ui.test` → FAIL.
- [ ] **Step 3:** Implement. Port the four list pages and `RunsTable` to these parts and Chakra layout (filters in a Chakra `HStack`/`Wrap`, the late filter and others unchanged in behaviour).
- [ ] **Step 4:** `npm test` (the existing `App.test.tsx`, `CalendarsPage.test.tsx` and `JobSchedule.test.tsx` pass, with only class-based queries updated to roles) → PASS.
- [ ] **Step 5: Commit** `feat(ui): shared parts and the list pages on chakra`

### Task 6: Detail pages and their components

**Files:**
- Modify:
  - pages: `ui/src/pages/JobPage.tsx`, `ui/src/pages/RunPage.tsx`, `ui/src/pages/TaskPage.tsx`;
  - components: `ui/src/Approvals.tsx`, `ui/src/FailureView.tsx`, `ui/src/EventWaits.tsx`, `ui/src/TaskLogsView.tsx`, `ui/src/TimelineView.tsx`, `ui/src/GraphView.tsx` (node colours from `statusStyle`, both themes);
  - `ui/src/main.tsx`.
- Delete: `ui/src/styles.css`, plus any CSS import left behind.

**Interfaces:**
- Consumes: Task 5's parts.
- The run page heading is `PageHeader` with `badge={<StatusBadge …/>}`, so `h1 .badge` still matches. The cost line keeps the text "Total cost" next to its value.

- [ ] **Step 1:** Adjust the existing tests (`App.test.tsx`, `FailureView.test.tsx`, `EventWaits.test.tsx`, `TimelineView.test.tsx`) only where they query by class. Add `graphNodesUseStatusColours`: a failed node's style uses the failed status token.
- [ ] **Step 2:** `npm test -- GraphView` → FAIL.
- [ ] **Step 3:** Port. Delete `styles.css`, then run `grep -rn "className=" ui/src --include=*.tsx`. What remains is only `badge` and a class that a library needs; list each in the report.
- [ ] **Step 4:** `npm test`, `npm run lint` and `npm run typecheck` → PASS.
- [ ] **Step 5: Commit** `feat(ui): detail pages on chakra; drop styles.css`

### Task 7: Route splitting, size budget, e2e in both themes, docs

**Files:**
- Modify: `ui/src/App.tsx` (`React.lazy` per page, `Suspense` with `Loading`), `ui/playwright.config.ts` (add project `laptop-dark` with `colorScheme: "dark"`), `ui/e2e/flow.spec.ts` (only where the shell changed its markup, for example opening the phone drawer before clicking a nav link), `ui/package.json` (script `size`), `docs/running-locally.md` (UI section: stack, theme and ⌘K)
- Create: `ui/scripts/check-size.mjs`

**Interfaces:**
- `npm run size` builds, then sums the gzip size of the JS and CSS that `dist/index.html` loads directly (not lazy chunks). It fails above 500 KB, printing the total.

- [ ] **Step 1:** Write `check-size.mjs` and run it before splitting. Record the number.
- [ ] **Step 2:** Add lazy routes, run `npm run size` → PASS (below 500 KB). Record the number.
- [ ] **Step 3:** `make test` at the repo root, and `npm test`, `npm run lint`, `npm run typecheck`, `npm run build` in `ui/` → PASS.
- [ ] **Step 4:** Run the e2e suite (`SMOKE_PROJECT=ajs-ui-$$ bash deploy/smoke.sh up && SMOKE_PROJECT=… bash deploy/smoke.sh e2e`, after `npm run e2e:install`; then `… down`) → every project passes (laptop, laptop-dark, phone).
- [ ] **Step 5: Commit** `feat(ui): route splitting, size budget and dark-mode e2e`
