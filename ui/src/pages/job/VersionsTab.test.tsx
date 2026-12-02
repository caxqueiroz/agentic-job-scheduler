import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { backend, renderPage, specJSON, version } from "../../test/backend";
import { VersionsTab } from "./VersionsTab";

function show(b: ReturnType<typeof backend>, search = "") {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/versions" element={<VersionsTab />} />
    </Routes>,
    `/jobs/digest/versions${search}`,
  );
}

const edited = { ...specJSON, description: "A different description." };
const two = () =>
  backend({ versions: [version("digest", 2, edited), version("digest", 1)] });

describe("VersionsTab", () => {
  it("diffs ?from=1&to=2 with the changed line on both sides and markers", async () => {
    show(two(), "?from=1&to=2");
    const table = await screen.findByRole("table", {
      name: "Differences between version 1 and version 2",
    });
    const rows = within(table).getAllByRole("row");
    const row = rows.find((r) =>
      r.textContent?.includes("A different description."),
    );
    expect(row).toBeDefined();
    expect(row?.textContent).toContain(
      "Fetch, summarise and publish a digest.",
    );
    expect(row?.textContent).toContain("−");
    expect(row?.textContent).toContain("+");
  });

  it("defaults to the previous version against the selected one", async () => {
    show(two());
    expect(
      await screen.findByRole("table", {
        name: "Differences between version 1 and version 2",
      }),
    ).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Compare" })).toHaveValue("1");
    expect(screen.getByRole("combobox", { name: "with" })).toHaveValue("2");
  });

  it("collapses long unchanged runs under Show only changes", async () => {
    show(two(), "?from=1&to=2");
    await screen.findByRole("table", { name: /Differences/ });
    expect(
      screen.getAllByText(/"function": "digest:publish"/).length,
    ).toBeGreaterThan(0);
    await userEvent.click(
      screen.getByRole("checkbox", { name: "Show only changes" }),
    );
    expect(screen.getByText(/… \d+ unchanged lines/)).toBeInTheDocument();
    expect(screen.queryAllByText(/"function": "digest:publish"/)).toHaveLength(
      0,
    );
    expect(
      screen.getAllByText(/A different description\./).length,
    ).toBeGreaterThan(0);
  });

  it("changing a picker updates the URL-backed diff", async () => {
    const b = backend({
      versions: [
        version("digest", 3, edited),
        version("digest", 2),
        version("digest", 1, { name: "digest" }),
      ],
    });
    show(b);
    await screen.findByRole("table", {
      name: "Differences between version 2 and version 3",
    });
    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: "Compare" }),
      "1",
    );
    expect(
      await screen.findByRole("table", {
        name: "Differences between version 1 and version 3",
      }),
    ).toBeInTheDocument();
  });

  it("says so when there is only one version", async () => {
    show(backend({ versions: [version("digest", 1)] }));
    expect(
      await screen.findByText("Only one version so far."),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("combobox", { name: "Compare" }),
    ).not.toBeInTheDocument();
  });

  it("keeps the pickers on every version when an older one is selected", async () => {
    const b = backend({ versions: [3, 2, 1].map((n) => version("digest", n)) });
    show(b, "?version=1");
    const compare = await screen.findByRole("combobox", { name: "Compare" });
    expect(
      screen.queryByText("Only one version so far."),
    ).not.toBeInTheDocument();
    const options = within(compare)
      .getAllByRole("option")
      .map((o) => o.textContent);
    expect(options).toEqual(["3", "2", "1"]);
  });

  it("defaults to the version before the selected one, not the latest", async () => {
    const b = backend({
      versions: [5, 4, 3, 2, 1].map((n) => version("digest", n)),
    });
    show(b, "?version=2");
    expect(
      await screen.findByRole("table", {
        name: "Differences between version 1 and version 2",
      }),
    ).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "with" })).toHaveValue("2");
    expect(
      within(screen.getByRole("combobox", { name: "with" })).getAllByRole(
        "option",
      ),
    ).toHaveLength(5);
  });

  it("compares v1 with v2 when ?version=1 would compare v1 with itself", async () => {
    const b = backend({ versions: [3, 2, 1].map((n) => version("digest", n)) });
    show(b, "?version=1");
    expect(
      await screen.findByRole("table", { name: "Differences between version 1 and version 2" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Compare" })).toHaveValue("1");
    expect(screen.getByRole("combobox", { name: "with" })).toHaveValue("2");
  });

  it("still diffs when one version's spec cannot be parsed", async () => {
    const b = backend({
      versions: [version("digest", 2), version("digest", 1, { tasks: "not a list", note: "old" })],
    });
    show(b, "?from=1&to=2");
    const table = await screen.findByRole("table", { name: "Differences between version 1 and version 2" });
    expect(within(table).getAllByRole("row").some((r) => r.textContent?.includes('"note": "old"'))).toBe(true);
  });
});
