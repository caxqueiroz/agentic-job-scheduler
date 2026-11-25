import { useState } from "react";
import { Link, useParams } from "react-router";

import { daysUntil, formatCivilDate, yearOf } from "../civilDate";
import { ErrorBox, Facts, Loading, Section } from "../components";
import { useClients } from "../useSession";
import { useQuery } from "../useQuery";
import { weekendText } from "./calendarText";

// warnDays is how early the page warns that the holiday list runs out.
const warnDays = 60;

function coverageWarning(through: string, today: Date): string | null {
  if (!through) {
    return "No holidays have been entered. Runs on this calendar skip weekends only.";
  }
  if (daysUntil(through, today) < warnDays) {
    return `Holidays are entered only through ${formatCivilDate(through)}. Runs after that ignore holidays.`;
  }
  return null;
}

export function CalendarPage() {
  const name = useParams().name ?? "";
  const { calendars } = useClients();
  const [year, setYear] = useState(() => new Date().getFullYear());
  const cal = useQuery(`calendar:${name}`, () => calendars.getCalendar({ name, year: 0 }));
  const c = cal.data?.calendar;

  const years = new Set<number>([new Date().getFullYear()]);
  for (const h of c?.holidays ?? []) years.add(yearOf(h.date));
  const holidays = (c?.holidays ?? []).filter((h) => yearOf(h.date) === year);
  const warning = c ? coverageWarning(c.holidaysThrough, new Date()) : null;

  return (
    <>
      <p className="crumbs">
        <Link to="/calendars">Calendars</Link> /
      </p>
      <h1>{name}</h1>
      <ErrorBox message={cal.error} />
      <Loading show={cal.loading && !c} />
      {warning && (
        <p role="alert" className="warning">
          {warning}
        </p>
      )}
      {c && (
        <div className="grid">
          <Section title="Calendar">
            <Facts
              items={[
                ["Weekend", weekendText(c.weekendDays)],
                ["Holidays entered through", c.holidaysThrough ? formatCivilDate(c.holidaysThrough) : "not entered"],
              ]}
            />
          </Section>
          <Section title="Holidays">
            <label>
              Year{" "}
              <select value={year} onChange={(e) => setYear(Number(e.target.value))}>
                {[...years]
                  .sort((a, b) => a - b)
                  .map((y) => (
                    <option key={y} value={y}>
                      {y}
                    </option>
                  ))}
              </select>
            </label>
            {holidays.length === 0 ? (
              <p className="muted">No holidays in {year}.</p>
            ) : (
              <table aria-label={`Holidays in ${year}`}>
                <thead>
                  <tr>
                    <th>Date</th>
                    <th>Name</th>
                  </tr>
                </thead>
                <tbody>
                  {holidays.map((h) => (
                    <tr key={h.date}>
                      <td>{formatCivilDate(h.date)}</td>
                      <td>{h.name}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Section>
        </div>
      )}
    </>
  );
}
