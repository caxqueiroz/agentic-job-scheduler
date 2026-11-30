import { Button, Field, Flex, Heading, Input, Stack, Text } from "@chakra-ui/react";
import type { Interceptor, Transport } from "@connectrpc/connect";
import { Suspense, useState, type FormEvent } from "react";
import { Route, Routes, useLocation } from "react-router";

import { webTransport } from "./api";
import { lazyPage } from "./chunkReload";
import { AppShell } from "./shell/AppShell";
import { SessionProvider } from "./session";
import { PageBoundary } from "./ui/PageBoundary";
import { Loading } from "./ui/States";
import { useSession, type Session } from "./useSession";

// One chunk per page keeps the first load small.
const CalendarPage = lazyPage(() => import("./pages/CalendarPage").then((m) => m.CalendarPage));
const CalendarsPage = lazyPage(() => import("./pages/CalendarsPage").then((m) => m.CalendarsPage));
const HomePage = lazyPage(() => import("./pages/HomePage").then((m) => m.HomePage));
const JobPage = lazyPage(() => import("./pages/JobPage").then((m) => m.JobPage));
const JobsPage = lazyPage(() => import("./pages/JobsPage").then((m) => m.JobsPage));
const RunPage = lazyPage(() => import("./pages/RunPage").then((m) => m.RunPage));
const RunsPage = lazyPage(() => import("./pages/RunsPage").then((m) => m.RunsPage));
const SchedulesPage = lazyPage(() => import("./pages/SchedulesPage").then((m) => m.SchedulesPage));
const TaskPage = lazyPage(() => import("./pages/TaskPage").then((m) => m.TaskPage));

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
        return session ? <Shell session={session} /> : <SignIn />;
      }}
    </SessionProvider>
  );
}

function Shell({ session }: { session: Session }) {
  const { pathname } = useLocation();
  return (
    <AppShell session={session}>
      <PageBoundary resetKey={pathname}>
        <Suspense fallback={<Loading />}>
          <Routes>
            <Route path="/" element={<HomePage />} />
            <Route path="/jobs" element={<JobsPage />} />
            <Route path="/jobs/:name" element={<JobPage />} />
            <Route path="/runs" element={<RunsPage />} />
            <Route path="/runs/:id" element={<RunPage />} />
            <Route path="/runs/:id/tasks/:taskId" element={<TaskPage />} />
            <Route path="/schedules" element={<SchedulesPage />} />
            <Route path="/calendars" element={<CalendarsPage />} />
            <Route path="/calendars/:name" element={<CalendarPage />} />
            <Route path="*" element={<Text>Page not found.</Text>} />
          </Routes>
        </Suspense>
      </PageBoundary>
    </AppShell>
  );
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
