import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { backend, renderPage } from "../test/backend";
import { SecretBox } from "./SecretBox";

describe("SecretBox", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("shows the secret once, with the warning, under its label", async () => {
    renderPage(backend(), <SecretBox label="New token secret" secret="ajs_synthetic-secret" />);
    const box = await screen.findByRole("group", { name: "New token secret" });
    expect(within(box).getByText("ajs_synthetic-secret")).toBeInTheDocument();
    expect(within(box).getByText("Copy this now. You won't see it again.")).toBeInTheDocument();
  });

  it("copies the secret and shows Copied", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    renderPage(backend(), <SecretBox label="New token secret" secret="ajs_synthetic-secret" />);
    await userEvent.click(await screen.findByRole("button", { name: "Copy" }));
    expect(writeText).toHaveBeenCalledWith("ajs_synthetic-secret");
    expect(await screen.findByRole("button", { name: "Copied" })).toBeInTheDocument();
  });
});
