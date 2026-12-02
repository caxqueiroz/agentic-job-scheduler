import { Button, Field, Flex, Heading, Input, Stack, Text } from "@chakra-ui/react";
import type { Interceptor, Transport } from "@connectrpc/connect";
import { Suspense, useState, type FormEvent } from "react";
import { Navigate, Route, Routes, useLocation, useParams } from "react-router";

import { webTransport } from "./api";
import { lazyPage } from "./chunkReload";
import { AppShell } from "./shell/AppShell";
import { SessionProvider } from "./session";
import { PageBoundary } from "./ui/PageBoundary";
import { Loading, NotFound } from "./ui/States";
import { useSession } from "./useSession";

// One chunk per page keeps the first load small.
const AdminPage = lazyPage(() => import("./pages/admin/AdminPage").then((m) => m.AdminPage));
const CalendarPage = lazyPage(() => import("./pages/CalendarPage").then((m) => m.CalendarPage));
const CalendarsPage = lazyPage(() => import("./pages/CalendarsPage").then((m) => m.CalendarsPage));
const HomePage = lazyPage(() => import("./pages/HomePage").then((m) => m.HomePage));
const InsightsPage = lazyPage(() => import("./pages/InsightsPage").then((m) => m.InsightsPage));
const JobPage = lazyPage(() => import("./pages/job/JobPage").then((m) => m.JobPage));
const JobOverviewTab = lazyPage(() => import("./pages/job/OverviewTab").then((m) => m.OverviewTab));
const JobDetailsTab = lazyPage(() => import("./pages/job/DetailsTab").then((m) => m.DetailsTab));
const JobRunsTab = lazyPage(() => import("./pages/job/RunsTab").then((m) => m.RunsTab));
const JobScheduleTab = lazyPage(() => import("./pages/job/ScheduleTab").then((m) => m.ScheduleTab));
const JobCodeTab = lazyPage(() => import("./pages/job/CodeTab").then((m) => m.CodeTab));
const JobVersionsTab = lazyPage(() => import("./pages/job/VersionsTab").then((m) => m.VersionsTab));
const JobEventsTab = lazyPage(() => import("./pages/job/EventsTab").then((m) => m.EventsTab));
const JobsPage = lazyPage(() => import("./pages/JobsPage").then((m) => m.JobsPage));
const RunPage = lazyPage(() => import("./pages/run/RunPage").then((m) => m.RunPage));
const RunViewRedirect = lazyPage(() => import("./pages/run/RunPage").then((m) => m.RunViewRedirect));
const RunOverview = lazyPage(() => import("./pages/run/RunOverview").then((m) => m.RunOverview));
const TaskPanel = lazyPage(() => import("./pages/run/TaskPanel").then((m) => m.TaskPanel));
const RunsPage = lazyPage(() => import("./pages/RunsPage").then((m) => m.RunsPage));
const SchedulesPage = lazyPage(() => import("./pages/SchedulesPage").then((m) => m.SchedulesPage));

type Props = {
  // Tests pass an in-memory transport; the app talks to the API on its origin.
  makeTransport?: (interceptor: Interceptor) => Transport;
};

export function App({ makeTransport = webTransport }: Props) {
  return (
    <SessionProvider makeTransport={makeTransport}>
      {({ ready, session }) => {
        if (!ready) {
          return <Text color="fg.muted" textAlign="center" p="8">Loading…</Text>;
        }
        return session ? <Shell /> : <SignIn />;
      }}
    </SessionProvider>
  );
}

function Shell() {
  const { pathname } = useLocation();
  return (
    <AppShell>
      <PageBoundary resetKey={pathname}>
        <Suspense fallback={<Loading />}>
          <Routes>
            <Route path="/" element={<HomePage />} />
            <Route path="/jobs" element={<JobsPage />} />
            <Route path="/jobs/:name" element={<JobRedirect />} />
            <Route path="/jobs/:name/grid" element={<JobRedirect pane="grid" />} />
            <Route path="/jobs/:name/graph" element={<JobRedirect pane="graph" />} />
            <Route element={<JobPage />}>
              <Route path="/jobs/:name/overview" element={<JobOverviewTab />} />
              <Route path="/jobs/:name/runs" element={<JobRunsTab />} />
              <Route path="/jobs/:name/schedule" element={<JobScheduleTab />} />
              <Route path="/jobs/:name/code" element={<JobCodeTab />} />
              <Route path="/jobs/:name/versions" element={<JobVersionsTab />} />
              <Route path="/jobs/:name/events" element={<JobEventsTab />} />
              <Route path="/jobs/:name/details" element={<JobDetailsTab />} />
            </Route>
            <Route path="/jobs/:name/*" element={<NotFound />} />
            <Route path="/runs" element={<RunsPage />} />
            <Route path="/runs/:id" element={<RunPage />}>
              <Route index element={<RunOverview />} />
              <Route path="tasks/:taskId" element={<TaskPanel />} />
            </Route>
            <Route path="/runs/:id/:view" element={<RunViewRedirect />} />
            <Route path="/runs/:id/*" element={<NotFound />} />
            <Route path="/schedules" element={<SchedulesPage />} />
            <Route path="/insights" element={<InsightsPage />} />
            <Route path="/calendars" element={<CalendarsPage />} />
            <Route path="/calendars/:name" element={<CalendarPage />} />
            <Route path="/admin" element={<Navigate to="/admin/tokens" replace />} />
            <Route path="/admin/:tab" element={<AdminPage />} />
            <Route path="*" element={<NotFound />} />
          </Routes>
        </Suspense>
      </PageBoundary>
    </AppShell>
  );
}

// JobRedirect sends /jobs/:name (and the old /jobs/:name?version=N) to the
// overview, keeping the query string. The old /jobs/:name/grid and /graph
// become the overview with that left pane (?pane=).
function JobRedirect({ pane }: { pane?: "grid" | "graph" }) {
  const name = useParams().name ?? "";
  const { search } = useLocation();
  const params = new URLSearchParams(search);
  if (pane) params.set("pane", pane);
  const query = params.toString();
  return <Navigate to={{ pathname: `/jobs/${encodeURIComponent(name)}/overview`, search: query ? `?${query}` : "" }} replace />;
}

function SignIn() {
  const { signIn } = useSession();
  const [token, setToken] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    const err = await signIn(token.trim());
    setBusy(false);
    if (err) {
      setError(`Sign-in failed: ${err}`);
    }
  };
  return (
    <Flex as="main" minH="100vh" align="center" justify="center" p="4" bg="bg">
      <Stack gap="6" w="full" maxW="sm">
        <Heading as="h1" size="xl">
          Agentic Job Scheduler
        </Heading>
        <Stack as="form" gap="4" onSubmit={(e: FormEvent) => void submit(e)} p="6" borderWidth="1px" rounded="lg" bg="bg.panel">
          <Field.Root required>
            <Field.Label>
              API token
              <Input
                type="password"
                autoComplete="off"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder="ajs_…"
              />
            </Field.Label>
          </Field.Root>
          <Text color="fg.muted" fontSize="sm">
            The token needs scope read. It is kept in this tab only.
          </Text>
          {error && (
            <Text role="alert" color="fg.error" fontSize="sm">
              {error}
            </Text>
          )}
          <Button type="submit" disabled={busy || token.trim() === ""}>
            Sign in
          </Button>
        </Stack>
      </Stack>
    </Flex>
  );
}
