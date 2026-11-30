import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { backend, renderPage, version } from "../../test/backend";
import { CodeTab } from "./CodeTab";

function show(b: ReturnType<typeof backend>, search = "") {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/code" element={<CodeTab />} />
    </Routes>,
    `/jobs/digest/code${search}`,
  );
}

describe("CodeTab", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("shows the version facts and the formatted spec with line numbers", async () => {
    show(backend());
    expect(
      await screen.findByText(
        /"description": "Fetch, summarise and publish a digest\."/,
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("registry.example/digest:1")).toBeInTheDocument();
    expect(screen.getByText("ab".repeat(32))).toBeInTheDocument();
    expect(screen.getByText("0 6 * * * (UTC)")).toBeInTheDocument();
    expect(screen.getByText("2026-01-02 06:00:00")).toHaveAttribute("title", "2026-01-02 09:00 UTC");
    expect(screen.getByText("Version 2")).toBeInTheDocument();
    expect(screen.getByText("1")).toBeInTheDocument();
  });

  it("shows the selected version", async () => {
    const b = backend({
      versions: [
        version("digest", 2),
        version("digest", 1, { name: "digest", description: "old text" }),
      ],
    });
    show(b, "?version=1");
    expect(await screen.findByText(/old text/)).toBeInTheDocument();
    expect(screen.getByText("Version 1")).toBeInTheDocument();
  });

  it("still shows the raw text when the spec cannot be read", async () => {
    show(
      backend({
        versions: [
          version("digest", 2, { tasks: "not a list", note: "raw-marker" }),
        ],
      }),
    );
    expect(await screen.findByText(/"note": "raw-marker"/)).toBeInTheDocument();
  });

  it("copies the spec and shows Copied", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    show(backend());
    await userEvent.click(await screen.findByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith(
      expect.stringContaining('"name": "digest"'),
    );
    expect(
      await screen.findByRole("button", { name: "Copied" }),
    ).toBeInTheDocument();
  });
});
