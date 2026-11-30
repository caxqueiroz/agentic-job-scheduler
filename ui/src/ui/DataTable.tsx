import { chakra, Table } from "@chakra-ui/react";
import {
  createSortedRowModel,
  flexRender,
  rowSortingFeature,
  tableFeatures,
  useTable,
  type ColumnDef,
  type RowData,
  type SortingState,
} from "@tanstack/react-table";
import { LuArrowDown, LuArrowUp, LuArrowUpDown } from "react-icons/lu";

import { EmptyState } from "./States";

const features = tableFeatures({
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
});

// DataColumn is a TanStack column definition of DataTable. A column sorts
// only when it sets enableSorting: true (and has an accessor).
export type DataColumn<T extends RowData> = ColumnDef<typeof features, T> & {
  // A number column sets meta: { align: "end" } to right-align header and cells.
  meta?: { align?: "end" };
};

const alignOf = (c: { columnDef: { meta?: unknown } }): "right" | "left" =>
  (c.columnDef.meta as { align?: string } | undefined)?.align === "end" ? "right" : "left";

type Props<T extends RowData> = {
  columns: DataColumn<T>[];
  data: readonly T[];
  // The accessible name of the table.
  caption: string;
  // Shown instead of the table when there are no rows.
  empty: string;
  getRowId: (row: T) => string;
  // Controlled sorting, for a page that keeps it in the URL. Without both,
  // the table keeps its own sort state.
  sorting?: SortingState;
  onSortingChange?: (sorting: SortingState) => void;
};

// DataTable is a table on TanStack Table, in a box that scrolls sideways so a
// wide table never widens the page.
export function DataTable<T extends RowData>({ columns, data, caption, empty, getRowId, sorting, onSortingChange }: Props<T>) {
  // Sorting is off unless a column turns it on.
  const cols = columns.map((c) => ({ enableSorting: false, ...c }) as DataColumn<T>);
  const controlled = sorting !== undefined && onSortingChange !== undefined;
  const table = useTable({
    features,
    columns: cols,
    data,
    getRowId,
    ...(controlled
      ? {
          state: { sorting },
          onSortingChange: (u) => onSortingChange(typeof u === "function" ? u(sorting) : u),
        }
      : {}),
  });

  if (data.length === 0) {
    return <EmptyState>{empty}</EmptyState>;
  }
  return (
    <Table.ScrollArea data-scroll="" borderWidth="1px" borderColor="card.border" rounded="md" bg="card.bg">
      <Table.Root aria-label={caption} size="sm" stickyHeader>
        <Table.Header>
          {table.getHeaderGroups().map((hg) => (
            <Table.Row key={hg.id}>
              {hg.headers.map((h) => {
                const sorted = h.column.getIsSorted();
                const content = h.isPlaceholder ? null : flexRender(h.column.columnDef.header, h.getContext());
                return (
                  <Table.ColumnHeader
                    key={h.id}
                    fontSize="12px"
                    fontWeight="600"
                    color="fg.muted"
                    bg="bg.subtle"
                    h="36px"
                    py="0"
                    textAlign={alignOf(h.column)}
                    aria-sort={sorted === "asc" ? "ascending" : sorted === "desc" ? "descending" : undefined}
                  >
                    {h.column.getCanSort() ? (
                      <chakra.button
                        type="button"
                        display="inline-flex"
                        alignItems="center"
                        gap="1"
                        fontWeight="inherit"
                        cursor="pointer"
                        onClick={h.column.getToggleSortingHandler()}
                      >
                        {content}
                        {sorted === "asc" ? (
                          <LuArrowUp aria-hidden />
                        ) : sorted === "desc" ? (
                          <LuArrowDown aria-hidden />
                        ) : (
                          <LuArrowUpDown aria-hidden />
                        )}
                      </chakra.button>
                    ) : (
                      content
                    )}
                  </Table.ColumnHeader>
                );
              })}
            </Table.Row>
          ))}
        </Table.Header>
        <Table.Body>
          {table.getRowModel().rows.map((row) => (
            <Table.Row key={row.id} bg="transparent" _hover={{ bg: "bg.muted" }}>
              {row.getAllCells().map((cell) => (
                <Table.Cell key={cell.id} h="40px" py="0" fontSize="13px" textAlign={alignOf(cell.column)}>{flexRender(cell.column.columnDef.cell, cell.getContext())}</Table.Cell>
              ))}
            </Table.Row>
          ))}
        </Table.Body>
      </Table.Root>
    </Table.ScrollArea>
  );
}
