import { fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, eventWait, jobEvent, renderPage, webhook } from "../../test/backend";
import { EventsTab } from "./EventsTab";

function show(b: ReturnType<typeof backend>, search = "") {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/events" element={<EventsTab />} />
    </Routes>,
    `/jobs/digest/events${search}`,
  );
}

const runID = "11111111-2222-3333-4444-555555555555";

describe("EventsTab", () => {
  it("lists open waits with a link to their run, asking for open waits only", async () => {
    const b = backend({ jobEventWaits: { digest: [eventWait("close", { runId: runID })] } });
    show(b);
    const link = await screen.findByRole("link", { name: /11111111/ });
    expect(link).toHaveAttribute("href", `/runs/${runID}`);
    expect(screen.getByText("close")).toBeInTheDocument();
    expect(screen.getByText("month_end_close")).toBeInTheDocument();
    expect(b.listJobEventWaits.mock.calls[0][0]).toMatchObject({ jobName: "digest", openOnly: true });
  });

  it("shows the server's redacted body as collapsed JSON that expands on click", async () => {
    const b = backend({
      jobEvents: { digest: [jobEvent("e1", "order_paid", { body: fromJson(ValueSchema, { order: 7, card: "[redacted]" }) })] },
    });
    show(b);
    await screen.findByText("order_paid");
    expect(screen.queryByText(/\[redacted\]/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show body" }));
    expect(await screen.findByText(/\[redacted\]/)).toBeInTheDocument();
    expect(b.listJobEvents.mock.calls[0][0]).toMatchObject({ jobName: "digest", pageSize: 50 });
    await userEvent.click(screen.getByRole("button", { name: "Hide body" }));
    expect(screen.queryByText(/\[redacted\]/)).not.toBeInTheDocument();
  });

  it("sends the ?event= filter, and typing writes it", async () => {
    const b = backend({
      jobEvents: { digest: [jobEvent("e1", "order_paid"), jobEvent("e2", "order_refunded")] },
    });
    show(b, "?event=order_paid");
    await screen.findByText("order_paid", { selector: "td" });
    expect(screen.queryByText("order_refunded", { selector: "td" })).not.toBeInTheDocument();
    expect(b.listJobEvents.mock.calls[0][0].name).toBe("order_paid");
    expect(screen.getByRole("textbox", { name: "Event name" })).toHaveValue("order_paid");

    await userEvent.clear(screen.getByRole("textbox", { name: "Event name" }));
    await userEvent.type(screen.getByRole("textbox", { name: "Event name" }), "order_refunded");
    await screen.findByText("order_refunded", { selector: "td" });
    await waitFor(() => expect(b.listJobEvents.mock.calls.at(-1)?.[0].name).toBe("order_refunded"));
  });

  it("loads more events by following the page token, and Refresh reloads", async () => {
    const events = Array.from({ length: 60 }, (_, i) => jobEvent(`e${i}`, `ev_${i}`));
    const b = backend({ jobEvents: { digest: events } });
    show(b);
    await screen.findByText("ev_0", { selector: "td" });
    expect(screen.queryByText("ev_55", { selector: "td" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByText("ev_55", { selector: "td" });
    expect(screen.getByText("ev_0", { selector: "td" })).toBeInTheDocument();
    expect(b.listJobEvents.mock.calls.at(-1)?.[0].pageToken).not.toBe("");
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();

    const before = b.listJobEvents.mock.calls.length;
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(b.listJobEvents.mock.calls.length).toBeGreaterThan(before));
    await waitFor(() => expect(screen.queryByText("ev_55", { selector: "td" })).not.toBeInTheDocument());
  });

  it("shows the webhooks with their paths to an admin session", async () => {
    const b = backend({
      scopes: [Scope.ADMIN],
      webhooks: [
        webhook("w1", "digest", { path: "/hooks/run-abc" }),
        webhook("w2", "digest", { path: "/hooks/ev-abc", eventName: "order_paid" }),
        webhook("w3", "other", { path: "/hooks/not-mine" }),
      ],
    });
    show(b);
    const section = (await screen.findByRole("heading", { name: "Webhooks" })).closest("section") as HTMLElement;
    expect(await within(section).findByText("/hooks/run-abc")).toBeInTheDocument();
    expect(within(section).getByText("/hooks/ev-abc")).toBeInTheDocument();
    expect(within(section).queryByText("/hooks/not-mine")).not.toBeInTheDocument();
    expect(within(section).getByText("Runs")).toBeInTheDocument();
    expect(within(section).getByText("Event: order_paid")).toBeInTheDocument();
    expect(within(section).getAllByRole("button", { name: /Copy/ })).toHaveLength(2);
    expect(b.listWebhooks.mock.calls[0][0].jobName).toBe("digest");
  });

  it("never calls listWebhooks for a read-only session and says why, with events still shown", async () => {
    const b = backend({
      scopes: [Scope.READ],
      jobEvents: { digest: [jobEvent("e1", "order_paid")] },
      jobEventWaits: { digest: [eventWait("close", { runId: runID })] },
    });
    show(b);
    expect(await screen.findByText("Webhooks are shown to admin tokens only.")).toBeInTheDocument();
    await screen.findByText("order_paid", { selector: "td" });
    await screen.findByRole("link", { name: /11111111/ });
    expect(b.listWebhooks).not.toHaveBeenCalled();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
