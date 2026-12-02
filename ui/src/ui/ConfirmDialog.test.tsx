import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";

import { backend, renderPage } from "../test/backend";
import { rootToken } from "../test/style";
import { ConfirmDialog } from "./ConfirmDialog";

function show(onConfirm: () => Promise<void>) {
  const onClose = vi.fn();
  renderPage(
    backend(),
    <ConfirmDialog
      open
      title="Revoke token?"
      body={<>Revoke deploy-bot. Calls with it will fail.</>}
      confirmLabel="Revoke"
      onConfirm={onConfirm}
      onClose={onClose}
    />,
  );
  return { onClose };
}

describe("ConfirmDialog", () => {
  it("shows the title, the body and a red confirm button", async () => {
    show(() => Promise.resolve());
    const dialog = await screen.findByRole("dialog", { name: "Revoke token?" });
    expect(within(dialog).getByText("Revoke deploy-bot. Calls with it will fail.")).toBeInTheDocument();
    const confirm = within(dialog).getByRole("button", { name: "Revoke" });
    // Chakra's colorPalette="red" points the button's palette at the red tokens.
    const solid = getComputedStyle(confirm).getPropertyValue("--chakra-colors-color-palette-solid");
    expect(solid).not.toBe("");
    expect(solid).toBe(rootToken("--chakra-colors-red-solid"));
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeEnabled();
  });

  it("closes once onConfirm resolves", async () => {
    const onConfirm = vi.fn(() => Promise.resolve());
    const { onClose } = show(onConfirm);
    await userEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
  });

  it("shows the error inline and stays open when onConfirm rejects", async () => {
    const onConfirm = vi.fn(() => Promise.reject(new ConnectError("token not found", Code.NotFound)));
    const { onClose } = show(onConfirm);
    await userEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    const dialog = screen.getByRole("dialog", { name: "Revoke token?" });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("token not found");
    expect(onClose).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("button", { name: "Revoke" })).toBeEnabled();
  });

  it("disables both buttons while onConfirm runs, and ignores Cancel meanwhile", async () => {
    let finish = () => {};
    const onConfirm = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)));
    const { onClose } = show(onConfirm);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "Revoke" }));
    const dialog = screen.getByRole("dialog", { name: "Revoke token?" });
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled());
    expect(within(dialog).getByRole("button", { name: /Revoke/ })).toBeDisabled();
    await u.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
    finish();
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
  });

  it("calls onClose on Cancel", async () => {
    const onConfirm = vi.fn(() => Promise.resolve());
    const { onClose } = show(onConfirm);
    await userEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onConfirm).not.toHaveBeenCalled();
  });
});
