import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, renderApp, renderPage, token } from "../../test/backend";
import { TokensTab } from "./TokensTab";

function fake() {
  return backend({
    scopes: [Scope.ADMIN],
    tokenId: "t-admin",
    tokenName: "admin-ui",
    tokens: [
      token("t-ci", "ci", { scopes: [Scope.RUN] }),
      token("t-old", "old", {
        scopes: [Scope.READ],
        revokedAt: timestampFromMs(1000),
      }),
      token("t-admin", "admin-ui", { scopes: [Scope.ADMIN] }),
    ],
  });
}

// clickOutside presses outside the open dialog. A modal dialog sets
// pointer-events: none on the page behind it, which userEvent refuses to
// click through, so fire the events directly.
async function clickOutside() {
  await act(async () => {
    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);
    fireEvent.click(document.body);
    await new Promise((r) => setTimeout(r, 50));
  });
}

function show(b: ReturnType<typeof backend>) {
  return renderPage(b, <TokensTab />, "/admin/tokens");
}

describe("TokensTab", () => {
  it("lists active tokens, marks the current one, and shows revoked on request", async () => {
    show(fake());
    const table = await screen.findByRole("table", { name: "Tokens" });
    expect(within(table).getByText("ci")).toBeInTheDocument();
    expect(within(table).getByText("admin-ui")).toBeInTheDocument();
    expect(within(table).getByText("This token")).toBeInTheDocument();
    expect(within(table).getByText("Run")).toBeInTheDocument();
    expect(within(table).getByText("Admin")).toBeInTheDocument();
    expect(within(table).queryByText("old")).toBeNull();

    await userEvent.click(
      screen.getByRole("checkbox", { name: "Show revoked" }),
    );
    expect(within(table).getByText("old")).toBeInTheDocument();
    expect(within(table).getByText("Revoked")).toBeInTheDocument();
  });

  it("has a Status column with Active and Revoked badges, none in the name cell", async () => {
    show(fake());
    const table = await screen.findByRole("table", { name: "Tokens" });
    expect(
      within(table).getByRole("columnheader", { name: "Status" }),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("checkbox", { name: "Show revoked" }),
    );
    const rowOf = (name: string) =>
      within(table)
        .getAllByRole("row")
        .find((r) => within(r).queryByText(name, { selector: "span" }))!;
    expect(within(rowOf("ci")).getByText("Active")).toBeInTheDocument();
    expect(within(rowOf("old")).getByText("Revoked")).toBeInTheDocument();
    const cells = within(rowOf("old")).getAllByRole("cell");
    expect(within(cells[0]!).queryByText("Revoked")).toBeNull();
  });

  it("is a panel titled Tokens with Refresh and Show revoked in it", async () => {
    show(fake());
    const refresh = await screen.findByRole("button", { name: /Refresh/ });
    const section = screen
      .getByRole("heading", { name: "Tokens" })
      .closest("section")!;
    expect(within(section).getByRole("button", { name: /Refresh/ })).toBe(
      refresh,
    );
    expect(
      within(section).getByRole("checkbox", { name: "Show revoked" }),
    ).toBeInTheDocument();
  });

  it("counts the name limit in UTF-8 bytes", async () => {
    const b = fake();
    show(b);
    await userEvent.click(
      await screen.findByRole("button", { name: /New token/ }),
    );
    const dlg = await screen.findByRole("dialog", { name: "New token" });
    // 101 two-byte characters: 101 characters, 202 bytes.
    await userEvent.type(within(dlg).getByLabelText("Name"), "é".repeat(101));
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    expect(
      await within(dlg).findByText("At most 200 bytes"),
    ).toBeInTheDocument();
    expect(b.createToken).not.toHaveBeenCalled();
  });

  it("validates the new token form", async () => {
    show(fake());
    await userEvent.click(
      await screen.findByRole("button", { name: /New token/ }),
    );
    const dlg = await screen.findByRole("dialog", { name: "New token" });
    expect(within(dlg).getByRole("checkbox", { name: "Read" })).toBeChecked();
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    expect(
      await within(dlg).findByText("Name is required"),
    ).toBeInTheDocument();

    await userEvent.type(within(dlg).getByLabelText("Name"), "x".repeat(201));
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    expect(
      await within(dlg).findByText("At most 200 bytes"),
    ).toBeInTheDocument();

    await userEvent.click(within(dlg).getByRole("checkbox", { name: "Read" }));
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    expect(
      await within(dlg).findByText("Pick at least one scope"),
    ).toBeInTheDocument();
  });

  it("creates a token, shows the secret once, and drops it on close", async () => {
    const b = fake();
    show(b);
    await userEvent.click(
      await screen.findByRole("button", { name: /New token/ }),
    );
    let dlg = await screen.findByRole("dialog", { name: "New token" });
    await userEvent.type(within(dlg).getByLabelText("Name"), "deploy-bot");
    await userEvent.click(within(dlg).getByRole("checkbox", { name: "Run" }));
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    await waitFor(() => expect(b.createToken).toHaveBeenCalledOnce());
    expect(b.createToken.mock.calls[0]![0]).toMatchObject({
      name: "deploy-bot",
      scopes: [Scope.READ, Scope.RUN],
    });
    const box = await within(dlg).findByRole("group", { name: "Token secret" });
    expect(within(box).getByText("ajs_new-secret")).toBeInTheDocument();
    expect(
      await screen.findByText("deploy-bot", { selector: "td *, td" }),
    ).toBeInTheDocument();

    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() =>
      expect(screen.queryByText("ajs_new-secret")).toBeNull(),
    );

    await userEvent.click(screen.getByRole("button", { name: /New token/ }));
    dlg = await screen.findByRole("dialog", { name: "New token" });
    expect(screen.queryByText("ajs_new-secret")).toBeNull();
    expect(within(dlg).getByLabelText("Name")).toHaveValue("");
  });

  it("keeps the secret on screen on Escape or an outside click; only Done closes", async () => {
    show(fake());
    await userEvent.click(
      await screen.findByRole("button", { name: /New token/ }),
    );
    const dlg = await screen.findByRole("dialog", { name: "New token" });
    await userEvent.type(within(dlg).getByLabelText("Name"), "deploy-bot");
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    await within(dlg).findByText("ajs_new-secret");

    await userEvent.keyboard("{Escape}");
    await clickOutside();
    expect(screen.getByText("ajs_new-secret")).toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "New token" })).toBeVisible();

    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() =>
      expect(screen.queryByText("ajs_new-secret")).toBeNull(),
    );
  });

  it("cannot be dismissed while a create is in flight", async () => {
    const b = fake();
    let release = () => {};
    b.holdCreateToken = () => new Promise<void>((r) => (release = r));
    show(b);
    await userEvent.click(
      await screen.findByRole("button", { name: /New token/ }),
    );
    const dlg = await screen.findByRole("dialog", { name: "New token" });
    await userEvent.type(within(dlg).getByLabelText("Name"), "deploy-bot");
    await userEvent.click(
      within(dlg).getByRole("button", { name: "Create token" }),
    );
    await waitFor(() => expect(b.createToken).toHaveBeenCalledOnce());
    expect(within(dlg).getByRole("button", { name: "Cancel" })).toBeDisabled();

    await userEvent.keyboard("{Escape}");
    await clickOutside();
    expect(screen.getByRole("dialog", { name: "New token" })).toBeVisible();
    expect(within(dlg).getByLabelText("Name")).toHaveValue("deploy-bot");

    release();
    expect(await within(dlg).findByText("ajs_new-secret")).toBeInTheDocument();
    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() =>
      expect(screen.queryByText("ajs_new-secret")).toBeNull(),
    );

    // A fresh form can be dismissed with Escape again.
    await userEvent.click(screen.getByRole("button", { name: /New token/ }));
    await within(
      await screen.findByRole("dialog", { name: "New token" }),
    ).findByLabelText("Name");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByLabelText("Name")).toBeNull());
  });

  it("revokes a token after a confirm that names it", async () => {
    const b = fake();
    show(b);
    await userEvent.click(
      await screen.findByRole("button", { name: "Revoke ci" }),
    );
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByText(/Revoke token ci\?/)).toBeInTheDocument();
    expect(within(dlg).queryByText(/signs you out/)).toBeNull();
    await userEvent.click(within(dlg).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(b.revokeToken).toHaveBeenCalledOnce());
    expect(b.revokeToken.mock.calls[0]![0]).toMatchObject({ id: "t-ci" });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Revoke ci" })).toBeNull(),
    );
    expect(screen.queryByText("ci", { selector: "td *" })).toBeNull();
  });

  it("warns when the token being revoked is the current one", async () => {
    show(fake());
    await userEvent.click(
      await screen.findByRole("button", { name: "Revoke admin-ui" }),
    );
    const dlg = await screen.findByRole("dialog");
    expect(
      within(dlg).getByText(
        "You are signed in with this token. Revoking it signs you out.",
      ),
    ).toBeInTheDocument();
  });

  it("marks the current token by id, not by name", async () => {
    show(
      backend({
        scopes: [Scope.ADMIN],
        tokenId: "t-ops-2",
        tokenName: "ops",
        tokens: [
          token("t-ops-1", "ops", { scopes: [Scope.READ] }),
          token("t-ops-2", "ops", { scopes: [Scope.ADMIN] }),
        ],
      }),
    );
    const table = await screen.findByRole("table", { name: "Tokens" });
    const badges = within(table).getAllByText("This token");
    expect(badges).toHaveLength(1);
    const current = badges[0]!.closest("tr")!;
    expect(within(current).getByText("Admin")).toBeInTheDocument();
    const other = within(table)
      .getAllByRole("row")
      .find((r) => r !== current && within(r).queryByText("ops"))!;

    await userEvent.click(within(other).getByRole("button", { name: "Revoke ops" }));
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByText(/Revoke token ops\?/)).toBeInTheDocument();
    expect(within(dlg).queryByText(/signs you out/)).toBeNull();
    await userEvent.click(within(dlg).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByText(/Revoke token ops\?/)).toBeNull());

    await userEvent.click(
      within(current).getByRole("button", { name: "Revoke ops", hidden: true }),
    );
    expect(
      await screen.findByText(
        "You are signed in with this token. Revoking it signs you out.",
      ),
    ).toBeInTheDocument();
  });

  it("signs out after revoking the current token", async () => {
    const b = fake();
    renderApp(b, "/admin/tokens");
    await userEvent.click(
      await screen.findByRole("button", { name: "Revoke admin-ui" }),
    );
    const dlg = await screen.findByRole("dialog");
    await userEvent.click(within(dlg).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(b.revokeToken).toHaveBeenCalledOnce());
    expect(b.revokeToken.mock.calls[0]![0]).toMatchObject({ id: "t-admin" });
    expect(
      await screen.findByRole("button", { name: "Sign in" }),
    ).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });

  it("stays signed in after revoking another token", async () => {
    const b = fake();
    renderApp(b, "/admin/tokens");
    await userEvent.click(
      await screen.findByRole("button", { name: "Revoke ci" }),
    );
    const dlg = await screen.findByRole("dialog");
    await userEvent.click(within(dlg).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Revoke ci" })).toBeNull(),
    );
    expect(screen.queryByRole("button", { name: "Sign in" })).toBeNull();
    expect(sessionStorage.getItem("ajs.token")).not.toBeNull();
  });

  it("revokes the token whose id was shown even if the list reorders while the confirm is open", async () => {
    const b = fake();
    show(b);
    await userEvent.click(
      await screen.findByRole("button", { name: "Revoke ci" }),
    );
    const dlg = await screen.findByRole("dialog");
    b.tokens = [...b.tokens].reverse();
    fireEvent.click(
      screen.getByRole("button", { name: /Refresh/, hidden: true }),
    );
    // Wait until the reload landed: admin-ui is now the first body row.
    await waitFor(() => {
      const rows = screen.getAllByRole("row", { hidden: true });
      expect(within(rows[1]!).getByText("admin-ui")).toBeInTheDocument();
    });
    await userEvent.click(within(dlg).getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(b.revokeToken).toHaveBeenCalledOnce());
    expect(b.revokeToken.mock.calls[0]![0]).toMatchObject({ id: "t-ci" });
  });

  it("loads more pages", async () => {
    const b = backend({
      scopes: [Scope.ADMIN],
      tokens: Array.from({ length: 101 }, (_, i) =>
        token(`t-${i}`, `tok-${i}`),
      ),
    });
    show(b);
    await screen.findByText("tok-0");
    expect(screen.queryByText("tok-100")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("tok-100")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("keeps Refresh and New token visible while the list loads", async () => {
    const b = fake();
    let release = () => {};
    b.holdListTokens = () => new Promise<void>((r) => (release = r));
    show(b);
    await waitFor(() => expect(b.listTokens).toHaveBeenCalled());
    expect(screen.queryByRole("table", { name: "Tokens" })).toBeNull();
    expect(screen.getByRole("button", { name: /New token/ })).toBeVisible();
    expect(screen.getByRole("button", { name: /Refresh/ })).toBeVisible();
    release();
    await screen.findByRole("table", { name: "Tokens" });
  });

  it("keeps Refresh and New token visible after the list fails", async () => {
    const b = fake();
    b.tokensError = new ConnectError("list broke", Code.Internal);
    show(b);
    expect(await screen.findByText(/list broke/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /New token/ })).toBeVisible();
    expect(screen.getByRole("button", { name: /Refresh/ })).toBeVisible();
  });
});
