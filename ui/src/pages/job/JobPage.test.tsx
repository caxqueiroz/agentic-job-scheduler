import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { backend, renderApp, renderPage, specJSON, version } from "../../test/backend";
import { useJobVersion } from "./useJobVersion";

const tabs = ["Overview", "Runs", "Schedule", "Events", "Code", "Versions", "Details"];

describe("job page shell", () => {
  it("redirects /jobs/:name to the overview", async () => {
    renderApp(backend(), "/jobs/digest");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute("href", "/jobs/digest/overview");
  });

  it("lists the seven tabs in order and marks the active one", async () => {
    renderApp(backend(), "/jobs/digest/events");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => l.textContent)).toEqual(tabs);
    expect(links.filter((l) => l.getAttribute("aria-current") === "page").map((l) => l.textContent)).toEqual(["Events"]);
  });

  it("shows the crumbs, the job name and the description of its spec", async () => {
    renderApp(backend(), "/jobs/digest/overview");
    expect(await screen.findByRole("heading", { name: "digest" })).toBeInTheDocument();
    expect(await screen.findByText("Fetch, summarise and publish a digest.")).toBeInTheDocument();
    const crumbs = screen.getByRole("navigation", { name: "breadcrumb" });
    // Label over value: "Job" above the job's name.
    const link = within(crumbs).getByRole("link", { name: "digest" });
    expect(link).toHaveAttribute("href", "/jobs/digest");
    expect(within(crumbs).getByText("Job")).toBeInTheDocument();
    expect(link.closest("li")).toHaveTextContent("Jobdigest");
  });

  it("keeps ?version=2 across the redirect and in the tab links", async () => {
    renderApp(backend(), "/jobs/digest?version=2");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute("href", "/jobs/digest/overview?version=2");
    expect(within(nav).getByRole("link", { name: "Runs" })).toHaveAttribute("href", "/jobs/digest/runs?version=2");
  });

  it("shows page not found for an unknown tab", async () => {
    renderApp(backend(), "/jobs/digest/nope");
    expect(await screen.findByRole("heading", { level: 1, name: "Page not found." })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Job pages" })).not.toBeInTheDocument();
  });

  it("scrolls the tab bar sideways", async () => {
    renderApp(backend(), "/jobs/digest/overview");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    expect(getComputedStyle(nav).overflowX).toBe("auto");
  });

  it("opens a tab as its own page", async () => {
    renderApp(backend(), "/jobs/digest/overview");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    await userEvent.click(within(nav).getByRole("link", { name: "Events" }));
    expect(await screen.findByRole("heading", { name: "Recent events" })).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: "Events" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Overview" })).not.toHaveAttribute("aria-current");
  });
});

function Probe() {
  const { version: v, spec, selected, setSelected } = useJobVersion("digest");
  const { search } = useLocation();
  return (
    <>
      <p>version {v?.version ?? "none"}</p>
      <p>description {spec?.description ?? "none"}</p>
      <p>selected {selected}</p>
      <p>search [{search}]</p>
      <button onClick={() => setSelected(1)}>pick 1</button>
      <button onClick={() => setSelected(0)}>pick latest</button>
    </>
  );
}

describe("useJobVersion", () => {
  const b = () =>
    backend({
      versions: [version("digest", 2), version("digest", 1, { ...specJSON, description: "The first digest." })],
    });
  const at = (path: string) =>
    renderPage(
      b(),
      <Routes>
        <Route path="/jobs/:name" element={<Probe />} />
      </Routes>,
      path,
    );

  it("serves the latest version when the URL has none", async () => {
    at("/jobs/digest");
    expect(await screen.findByText("version 2")).toBeInTheDocument();
    expect(screen.getByText("selected 0")).toBeInTheDocument();
    expect(screen.getByText("description Fetch, summarise and publish a digest.")).toBeInTheDocument();
  });

  it("reads ?version=N and writes it on setSelected, dropping it for 0", async () => {
    at("/jobs/digest?version=1");
    expect(await screen.findByText("version 1")).toBeInTheDocument();
    expect(screen.getByText("selected 1")).toBeInTheDocument();
    expect(screen.getByText("description The first digest.")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "pick latest" }));
    expect(await screen.findByText("version 2")).toBeInTheDocument();
    expect(screen.getByText("search []")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "pick 1" }));
    expect(await screen.findByText("version 1")).toBeInTheDocument();
    expect(screen.getByText("search [?version=1]")).toBeInTheDocument();
  });

  it("has no spec when the version's spec cannot be read", async () => {
    renderPage(
      backend({ versions: [version("digest", 2, { tasks: "broken" })] }),
      <Routes>
        <Route path="/jobs/:name" element={<Probe />} />
      </Routes>,
      "/jobs/digest",
    );
    expect(await screen.findByText("version 2")).toBeInTheDocument();
    expect(screen.getByText("description none")).toBeInTheDocument();
  });
});
