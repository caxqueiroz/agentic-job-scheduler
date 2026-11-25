import { Link } from "react-router";

import { formatCivilDate } from "../civilDate";
import { ErrorBox, Loading } from "../components";
import { useClients } from "../useSession";
import { useQuery } from "../useQuery";
import { weekendText } from "./calendarText";

// CalendarsPage lists the namespace's business calendars. They are changed
// with the CLI or the API (scope admin); the UI only shows them.
export function CalendarsPage() {
  const { calendars } = useClients();
  const list = useQuery("calendars", () => calendars.listCalendars({ pageSize: 100 }));
  const items = list.data?.calendars ?? [];
  return (
    <>
      <h1>Calendars</h1>
      <p className="muted">
        Business calendars: weekend days and the holidays your team enters, with <span className="mono">ajs calendar</span>.
      </p>
      <ErrorBox message={list.error} />
      <Loading show={list.loading && !list.data} />
      {list.data && items.length === 0 && <p className="muted">No calendars yet.</p>}
      {items.length > 0 && (
        <table aria-label="Calendars">
          <thead>
            <tr>
              <th>Name</th>
              <th>Weekend</th>
              <th>Holidays entered through</th>
            </tr>
          </thead>
          <tbody>
            {items.map((c) => (
              <tr key={c.name}>
                <td>
                  <Link to={`/calendars/${encodeURIComponent(c.name)}`}>{c.name}</Link>
                </td>
                <td>{weekendText(c.weekendDays)}</td>
                <td>{c.holidaysThrough ? formatCivilDate(c.holidaysThrough) : <span className="muted">not entered</span>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </>
  );
}
