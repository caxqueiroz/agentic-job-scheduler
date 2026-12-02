import { Code, ConnectError } from "@connectrpc/connect";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, job, renderPage, webhook } from "../../test/backend";
import { WebhooksTab } from "./WebhooksTab";

function seeded() {
  return backend({
    scopes: [Scope.ADMIN],
    jobs: [job("alpha"), job("beta"), job("gamma")],
    webhooks: [webhook("w1", "alpha"), webhook("w2", "alpha", { eventName: "go" }), webhook("w3", "beta")],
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
  return renderPage(b, <WebhooksTab />, "/admin/webhooks");
}

async function openDialog() {
  await userEvent.click(await screen.findByRole("button", { name: /New webhook/ }));
  return screen.findByRole("dialog", { name: "New webhook" });
}

describe("WebhooksTab", () => {
  it("lists every job's webhooks with links, kinds and copy buttons", async () => {
    const b = seeded();
    show(b);
    const table = await screen.findByRole("table", { name: "Webhooks" });
    expect(b.listWebhooks).toHaveBeenCalledWith(expect.objectContaining({ jobName: "" }));
    const rows = within(table).getAllByRole("row", { hidden: true }).slice(1);
    expect(rows).toHaveLength(3);
    const links = within(table).getAllByRole("link");
    expect(links.map((a) => a.getAttribute("href"))).toEqual(["/jobs/alpha/events", "/jobs/alpha/events", "/jobs/beta/events"]);
    expect(within(rows[0]).getByText("Runs")).toBeInTheDocument();
    expect(within(rows[1]).getByText("Event: go")).toBeInTheDocument();
    expect(within(table).getAllByRole("button", { name: /^Copy \/hooks\// })).toHaveLength(3);
  });

  it("copies a webhook's path", async () => {
    show(seeded());
    const user = userEvent.setup();
    const table = await screen.findByRole("table", { name: "Webhooks" });
    await user.click(within(table).getByRole("button", { name: "Copy /hooks/w3" }));
    expect(await navigator.clipboard.readText()).toBe("/hooks/w3");
    expect(within(table).getByRole("button", { name: "Copy /hooks/w3" })).toHaveTextContent("Copied");
  });

  it("says so when there are no webhooks", async () => {
    show(backend({ scopes: [Scope.ADMIN] }));
    expect(await screen.findByText("No webhooks yet.")).toBeInTheDocument();
  });

  it("warns before replacing a run webhook, then shows the new secret and one beta row", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    expect(within(dlg).getByText("beta already has a run webhook. Creating a new one replaces it.")).toBeInTheDocument();
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    expect(b.createWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "beta" }));
    expect(b.createEventWebhook).not.toHaveBeenCalled();
    const box = await within(dlg).findByRole("group", { name: "New webhook secret" });
    expect(within(box).getByText("whsec_new")).toBeInTheDocument();
    await waitFor(() => {
      const table = screen.getByRole("table", { name: "Webhooks", hidden: true });
      const beta = within(table)
        .getAllByRole("row", { hidden: true })
        .filter((r) => within(r).queryByText("beta") && within(r).queryByText("Runs"));
      expect(beta).toHaveLength(1);
    });
  });

  it("creates an event webhook with an event name, and warns on an existing event", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "alpha");
    await userEvent.type(within(dlg).getByLabelText("Event name"), "go");
    expect(within(dlg).getByText("alpha already has a webhook for event go. Creating a new one replaces it.")).toBeInTheDocument();
    await userEvent.clear(within(dlg).getByLabelText("Event name"));
    await userEvent.selectOptions(within(dlg).getByLabelText("Job"), "beta");
    await userEvent.type(within(dlg).getByLabelText("Event name"), "ready");
    expect(within(dlg).queryByText(/replaces it/)).toBeNull();
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await waitFor(() => expect(b.createEventWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "beta", eventName: "ready" })));
    expect(b.createWebhook).not.toHaveBeenCalled();
  });

  it("rejects a bad event name without calling the server", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    await userEvent.type(within(dlg).getByLabelText("Event name"), "Bad-Name");
    expect(within(dlg).getByText("Event names use lower-case letters, digits and _")).toBeInTheDocument();
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    expect(b.createEventWebhook).not.toHaveBeenCalled();
    expect(b.createWebhook).not.toHaveBeenCalled();
  });

  it("requires a job", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await within(dlg).findByLabelText("Job");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    expect(within(dlg).getByText("Pick a job")).toBeInTheDocument();
    expect(b.createWebhook).not.toHaveBeenCalled();
  });

  it("filters the job list", async () => {
    show(seeded());
    const dlg = await openDialog();
    await within(dlg).findByLabelText("Job");
    await userEvent.type(within(dlg).getByLabelText("Filter jobs"), "gam");
    const opts = within(within(dlg).getByLabelText("Job")).getAllByRole("option").map((o) => o.textContent);
    expect(opts).toEqual(["Select a job", "gamma"]);
  });

  it("says how to send the secret: in the Ajs-Webhook-Secret header to the path", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "gamma");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await within(dlg).findByText("whsec_new");
    const path = b.webhooks.find((w) => w.jobName === "gamma")!.path;
    expect(path).not.toBe("");
    expect(
      within(dlg).getByText(`Send this secret in the Ajs-Webhook-Secret header when you POST to ${path}.`, { exact: false }),
    ).toBeInTheDocument();
    expect(within(dlg).queryByText(/Sign requests/)).toBeNull();
  });

  it("drops the secret when the dialog closes and reopens", async () => {
    show(seeded());
    let dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "gamma");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await within(dlg).findByText("whsec_new");
    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByText("whsec_new")).toBeNull());
    expect(screen.queryByText("whsec_new")).toBeNull();
    dlg = await openDialog();
    expect(within(dlg).queryByText("whsec_new")).toBeNull();
    expect(within(dlg).queryByRole("group", { name: "New webhook secret" })).toBeNull();
  });

  it("keeps the secret on screen on Escape or an outside click; only Done closes", async () => {
    show(seeded());
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "gamma");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await within(dlg).findByText("whsec_new");

    await userEvent.keyboard("{Escape}");
    await clickOutside();
    expect(screen.getByText("whsec_new")).toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "New webhook" })).toBeVisible();

    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByText("whsec_new")).toBeNull());
  });

  it("cannot be dismissed while a create is in flight", async () => {
    const b = seeded();
    let release = () => {};
    b.holdCreateWebhook = () => new Promise<void>((r) => (release = r));
    show(b);
    let dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "gamma");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await waitFor(() => expect(b.createWebhook).toHaveBeenCalledOnce());
    expect(within(dlg).getByRole("button", { name: "Cancel" })).toBeDisabled();

    await userEvent.keyboard("{Escape}");
    await clickOutside();
    expect(screen.getByRole("dialog", { name: "New webhook" })).toBeVisible();
    expect(within(dlg).getByLabelText("Job")).toHaveValue("gamma");

    release();
    expect(await within(dlg).findByText("whsec_new")).toBeInTheDocument();
    await userEvent.click(within(dlg).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByText("whsec_new")).toBeNull());

    // A fresh form can be dismissed with Escape again.
    dlg = await openDialog();
    await within(dlg).findByLabelText("Job");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByLabelText("Job")).toBeNull());
  });

  it("shows a server error in the dialog", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    b.webhooksError = new ConnectError("boom", Code.Internal);
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent("boom");
  });

  it("confirms, then deletes an event webhook", async () => {
    const b = seeded();
    show(b);
    const table = await screen.findByRole("table", { name: "Webhooks" });
    const row = within(table).getByText("Event: go").closest("tr")!;
    await userEvent.click(within(row).getByRole("button", { name: /^Delete/ }));
    const dlg = await screen.findByRole("dialog");
    expect(b.deleteEventWebhook).not.toHaveBeenCalled();
    await userEvent.click(within(dlg).getByRole("button", { name: "Delete webhook" }));
    await waitFor(() => expect(b.deleteEventWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "alpha", eventName: "go" })));
    await waitFor(() => expect(screen.queryByText("Event: go")).toBeNull());
  });

  it("deletes a run webhook with deleteWebhook", async () => {
    const b = seeded();
    show(b);
    const table = await screen.findByRole("table", { name: "Webhooks" });
    const row = within(table)
      .getAllByRole("row", { hidden: true })
      .find((r) => within(r).queryByText("beta"))!;
    await userEvent.click(within(row).getByRole("button", { name: /^Delete/ }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete webhook" }));
    await waitFor(() => expect(b.deleteWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "beta" })));
    expect(b.deleteEventWebhook).not.toHaveBeenCalled();
  });

  it("cancelling the confirm deletes nothing", async () => {
    const b = seeded();
    show(b);
    const table = await screen.findByRole("table", { name: "Webhooks" });
    await userEvent.click(within(table).getAllByRole("button", { name: /^Delete/ })[0]);
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Cancel" }));
    expect(b.deleteWebhook).not.toHaveBeenCalled();
    expect(b.deleteEventWebhook).not.toHaveBeenCalled();
  });

  it("titles the confirm 'Delete webhook?'", async () => {
    show(seeded());
    const table = await screen.findByRole("table", { name: "Webhooks" });
    await userEvent.click(within(table).getAllByRole("button", { name: /^Delete/ })[0]);
    expect(await screen.findByRole("dialog", { name: "Delete webhook?" })).toBeInTheDocument();
  });

  it("shows no replace warning and disables Create while the list failed", async () => {
    const b = seeded();
    b.webhooksError = new ConnectError("list broke", Code.Internal);
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    expect(within(dlg).queryByText(/already has/)).toBeNull();
    expect(await within(dlg).findByText(/list broke/)).toBeInTheDocument();
    expect(within(dlg).getByRole("button", { name: "Create webhook" })).toBeDisabled();
  });

  it("keeps the names already fetched and notes it when a later job page fails", async () => {
    const b = backend({ scopes: [Scope.ADMIN], jobs: Array.from({ length: 150 }, (_, i) => job(`job-${String(i).padStart(3, "0")}`)) });
    b.jobsPageError = new ConnectError("page broke", Code.Internal);
    show(b);
    const dlg = await openDialog();
    const select = await within(dlg).findByLabelText("Job");
    await waitFor(() => expect(within(select).getAllByRole("option")).toHaveLength(101));
    expect(within(dlg).getByText(/could not be loaded/)).toBeInTheDocument();
    expect(within(dlg).queryByRole("alert")).toBeNull();
  });

  it("trims the event name", async () => {
    const b = seeded();
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    await userEvent.type(within(dlg).getByLabelText("Event name"), "  go ");
    await userEvent.click(within(dlg).getByRole("button", { name: "Create webhook" }));
    await waitFor(() => expect(b.createEventWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "beta", eventName: "go" })));
  });

  it("stops the job list at 500 names", async () => {
    const b = backend({ scopes: [Scope.ADMIN], jobs: Array.from({ length: 600 }, (_, i) => job(`job-${String(i).padStart(3, "0")}`)) });
    // Pages of 150 end at 450 and then 600 names, so the last page overshoots
    // the cap and only the slice keeps the list at 500.
    b.jobsPageSize = 150;
    show(b);
    const dlg = await openDialog();
    const select = await within(dlg).findByLabelText("Job");
    await waitFor(() => expect(within(select).getAllByRole("option")).toHaveLength(501));
  });

  it("says it is checking and disables Create while the webhook list loads", async () => {
    const b = seeded();
    let release = () => {};
    b.holdListWebhooks = () => new Promise<void>((r) => (release = r));
    show(b);
    const dlg = await openDialog();
    await userEvent.selectOptions(await within(dlg).findByLabelText("Job"), "beta");
    expect(within(dlg).getByText("Checking existing webhooks…")).toBeInTheDocument();
    expect(within(dlg).getByRole("button", { name: "Create webhook" })).toBeDisabled();
    release();
    await waitFor(() => expect(within(dlg).queryByText("Checking existing webhooks…")).toBeNull());
    expect(within(dlg).getByRole("button", { name: "Create webhook" })).toBeEnabled();
  });
});
