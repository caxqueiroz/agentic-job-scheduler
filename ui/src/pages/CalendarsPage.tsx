import { Code, Text } from "@chakra-ui/react";

import { formatCivilDate } from "../civilDate";
import type { Calendar } from "../gen/ajs/v1/calendar_pb";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState, Loading } from "../ui/States";
import { useClients } from "../useSession";
import { useQuery } from "../useQuery";
import { weekendText } from "./calendarText";

const columns: DataColumn<Calendar>[] = [
  {
    id: "name",
    header: "Name",
    cell: ({ row }) => <AppLink to={`/calendars/${encodeURIComponent(row.original.name)}`}>{row.original.name}</AppLink>,
  },
  { id: "weekend", header: "Weekend", cell: ({ row }) => weekendText(row.original.weekendDays) },
  {
    id: "through",
    header: "Holidays entered through",
    cell: ({ row: { original: c } }) =>
      c.holidaysThrough ? (
        formatCivilDate(c.holidaysThrough)
      ) : (
        <Text as="span" color="fg.muted">
          not entered
        </Text>
      ),
  },
];

// CalendarsPage lists the namespace's business calendars. They are changed
// with the CLI or the API (scope admin); the UI only shows them.
export function CalendarsPage() {
  const { calendars } = useClients();
  const list = useQuery("calendars", () => calendars.listCalendars({ pageSize: 100 }));
  return (
    <>
      <PageHeader title="Calendars">
        <Text color="fg.muted" mt="2">
          Business calendars: weekend days and the holidays your team enters, with <Code>ajs calendar</Code>.
        </Text>
      </PageHeader>
      {list.error && <ErrorState message={list.error} />}
      {list.loading && !list.data ? (
        <Loading />
      ) : (
        list.data && (
          <DataTable
            columns={columns}
            data={list.data.calendars}
            caption="Calendars"
            empty="No calendars yet."
            getRowId={(c) => c.name}
          />
        )
      )}
    </>
  );
}
