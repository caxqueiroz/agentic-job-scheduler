import type { Interceptor, Transport } from "@connectrpc/connect";
import { useState, type FormEvent } from "react";
import { Navigate, NavLink, Route, Routes } from "react-router";

import { webTransport } from "./api";
import { CalendarPage } from "./pages/CalendarPage";
import { CalendarsPage } from "./pages/CalendarsPage";
import { JobPage } from "./pages/JobPage";
import { JobsPage } from "./pages/JobsPage";
import { RunPage } from "./pages/RunPage";
import { RunsPage } from "./pages/RunsPage";
import { TaskPage } from "./pages/TaskPage";
import { SessionProvider } from "./session";
import { useSession, type Session } from "./useSession";

type Props = {
  // Tests pass an in-memory transport; the app talks to the API on its origin.
  makeTransport?: (interceptor: Interceptor) => Transport;
};

export function App({ makeTransport = webTransport }: Props) {
  return (
    <SessionProvider makeTransport={makeTransport}>
      {({ ready, session }) => {
        if (!ready) {
          return <p className="muted center">Loading…</p>;
        }
        return session ? <Shell session={session} /> : <SignIn />;
      }}
    </SessionProvider>
  );
}

function Shell({ session }: { session: Session }) {
  const { signOut } = useSession();
  return (
    <>
      <header className="top">
        <span className="brand">Agentic Job Scheduler</span>
        <nav>
          <NavLink to="/jobs">Jobs</NavLink>
          <NavLink to="/runs">Runs</NavLink>
          <NavLink to="/calendars">Calendars</NavLink>
        </nav>
        <span className="namespace" title="Namespace of your token">
          Namespace: <strong>{session.namespace}</strong>
        </span>
        <button type="button" className="link" onClick={signOut}>
          Sign out
        </button>
      </header>
      <main>
        <Routes>
          <Route path="/" element={<Navigate to="/jobs" replace />} />
          <Route path="/jobs" element={<JobsPage />} />
          <Route path="/jobs/:name" element={<JobPage />} />
          <Route path="/runs" element={<RunsPage />} />
          <Route path="/runs/:id" element={<RunPage />} />
          <Route path="/runs/:id/tasks/:taskId" element={<TaskPage />} />
          <Route path="/calendars" element={<CalendarsPage />} />
          <Route path="/calendars/:name" element={<CalendarPage />} />
          <Route path="*" element={<p>Page not found.</p>} />
        </Routes>
      </main>
    </>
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
    <main className="signin">
      <h1>Agentic Job Scheduler</h1>
      <form onSubmit={(e) => void submit(e)} className="card">
        <label>
          API token
          <input
            type="password"
            autoComplete="off"
            value={token}
            onChange={(e) => setToken(e.target.value)}
            placeholder="ajs_…"
            required
          />
        </label>
        <p className="muted">The token needs scope read. It is kept in this tab only.</p>
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <button type="submit" disabled={busy || token.trim() === ""}>
          Sign in
        </button>
      </form>
    </main>
  );
}
