import { useState } from "react";
import { Alert, Card, DataList, Field, NativeSelect, SimpleGrid, Text } from "@chakra-ui/react";
import { useParams } from "react-router";

import { daysUntil, formatCivilDate, yearOf } from "../civilDate";
import type { Holiday } from "../gen/ajs/v1/calendar_pb";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState, Loading } from "../ui/States";
import { useClients } from "../useSession";
import { useQuery } from "../useQuery";
import { weekendText } from "./calendarText";

const holidayColumns: DataColumn<Holiday>[] = [
  { id: "date", header: "Date", cell: ({ row }) => formatCivilDate(row.original.date) },
  { id: "name", header: "Name", cell: ({ row }) => row.original.name },
];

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
      <Text color="fg.muted" mb="1">
        <AppLink to="/calendars">Calendars</AppLink> /
      </Text>
      <PageHeader title={name} />
      {cal.error && <ErrorState message={cal.error} onRetry={cal.reload} />}
      {cal.loading && !c && <Loading />}
      {warning && (
        <Alert.Root status="warning" role="alert" mb="4">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{warning}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      {c && (
        <SimpleGrid columns={{ base: 1, lg: 2 }} gap="4" alignItems="start">
          <Card.Root>
            <Card.Header>
              <Card.Title as="h2">Calendar</Card.Title>
            </Card.Header>
            <Card.Body>
              <DataList.Root>
                <DataList.Item>
                  <DataList.ItemLabel>Weekend</DataList.ItemLabel>
                  <DataList.ItemValue>{weekendText(c.weekendDays)}</DataList.ItemValue>
                </DataList.Item>
                <DataList.Item>
                  <DataList.ItemLabel>Holidays entered through</DataList.ItemLabel>
                  <DataList.ItemValue>
                    {c.holidaysThrough ? formatCivilDate(c.holidaysThrough) : "not entered"}
                  </DataList.ItemValue>
                </DataList.Item>
              </DataList.Root>
            </Card.Body>
          </Card.Root>
          <Card.Root>
            <Card.Header>
              <Card.Title as="h2">Holidays</Card.Title>
            </Card.Header>
            <Card.Body gap="3">
              <Field.Root w="40">
                <Field.Label>Year</Field.Label>
                <NativeSelect.Root>
                  <NativeSelect.Field value={year} onChange={(e) => setYear(Number(e.target.value))}>
                    {[...years]
                      .sort((a, b) => a - b)
                      .map((y) => (
                        <option key={y} value={y}>
                          {y}
                        </option>
                      ))}
                  </NativeSelect.Field>
                  <NativeSelect.Indicator />
                </NativeSelect.Root>
              </Field.Root>
              <DataTable
                columns={holidayColumns}
                data={holidays}
                caption={`Holidays in ${year}`}
                empty={`No holidays in ${year}.`}
                getRowId={(h) => h.date}
              />
            </Card.Body>
          </Card.Root>
        </SimpleGrid>
      )}
    </>
  );
}
