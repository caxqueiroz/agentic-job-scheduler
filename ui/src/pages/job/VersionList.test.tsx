import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { backend, job, renderPage, version } from "../../test/backend";
import { rgb } from "../../test/style";
import { VersionList } from "./VersionList";

describe("VersionList", () => {
  it("styles the other versions as links and the selected one as the current version", async () => {
    renderPage(backend(), <VersionList name="digest" selected={2} onSelect={() => {}} />, "/");
    const other = await screen.findByRole("button", { name: "v1" });
    const selected = screen.getByRole("button", { name: "v2" });
    await waitFor(() => expect(selected).toHaveAttribute("aria-current", "true"));
    expect(getComputedStyle(other).color).toBe(rgb("#1D4ED8"));
    expect(getComputedStyle(other).textDecorationLine).toBe("none");
    expect(getComputedStyle(selected).color).not.toBe(rgb("#1D4ED8"));
    expect(getComputedStyle(selected).fontWeight).toBe("700");
    expect(selected.parentElement).toHaveTextContent("v2 2026-01-02 06:00:00");
  });

  it("pages through more versions than fit on one page and selects one", async () => {
    const versions = Array.from({ length: 60 }, (_, i) => version("digest", 60 - i));
    const onSelect = vi.fn();
    renderPage(backend({ jobs: [job("digest", 60)], versions }), <VersionList name="digest" selected={60} onSelect={onSelect} />, "/");
    expect(await screen.findByRole("button", { name: "v60" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "v11" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "v10" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Older versions" }));
    await userEvent.click(await screen.findByRole("button", { name: "v1" }));
    expect(onSelect).toHaveBeenCalledWith(1);
    expect(screen.queryByRole("button", { name: "Older versions" })).not.toBeInTheDocument();
  });
});
