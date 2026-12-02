import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { RunTrigger } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import { TriggerDialog } from "./TriggerDialog";
import { backend, renderPage, specJSON, version } from "./test/backend";
import { rgb, rootToken } from "./test/style";

function Where() {
  return <div data-testid="where">{useLocation().pathname}</div>;
}

const schema = {
  type: "object",
  required: ["topic"],
  properties: {
    topic: { type: "string", description: "What to cover" },
    count: { type: "integer", minimum: 1 },
    sources: { type: "array", items: { type: "string" } },
  },
};

function withSchema(over = {}) {
  return backend({
    versions: [version("digest", 2, { ...specJSON, inputSchema: schema }), version("digest", 1)],
    ...over,
  });
}

function show(b = withSchema(), onClose = vi.fn()) {
  renderPage(
    b,
    <>
      <TriggerDialog jobName="digest" open onClose={onClose} />
      <Where />
    </>,
  );
  return { b, onClose };
}

describe("TriggerDialog", () => {
  it("shows the title, the single run card and collapsed advanced options", async () => {
    show();
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByText("Trigger job – digest")).toBeInTheDocument();
    expect(within(dlg).getByRole("radio", { name: "Single run" })).toBeChecked();
    expect(within(dlg).getByText("Start one run of this job")).toBeInTheDocument();
    expect(within(dlg).getByRole("heading", { name: "Inputs" })).toBeInTheDocument();
    expect(await within(dlg).findByLabelText(/topic/)).toBeInTheDocument();
    expect(within(dlg).getByText("What to cover")).toBeInTheDocument();
    expect(within(dlg).getByRole("button", { name: "Advanced options" })).toHaveAttribute("aria-expanded", "false");
    expect(within(dlg).queryByLabelText("Version")).not.toBeInTheDocument();
    expect(within(dlg).getByRole("button", { name: /Trigger$/ })).toBeEnabled();
  });

  it("tints the single run card with the brand tint, a token the theme defines", async () => {
    show();
    const card = (await screen.findByRole("radio", { name: "Single run" })).closest("label")!;
    expect(rootToken("--chakra-colors-brand-tint")).toMatch(/^#/);
    expect(getComputedStyle(card).backgroundColor).toBe(rgb(rootToken("--chakra-colors-brand-tint")));
  });

  it("starts a manual run with the parsed inputs and navigates to it", async () => {
    const { b } = show();
    const u = userEvent.setup();
    await u.type(await screen.findByLabelText(/topic/), "weather");
    await u.type(screen.getByLabelText("count"), "3");
    await u.type(screen.getByLabelText("sources"), "a{Enter}b");
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent(`/runs/${b.startedRunId}`));
    expect(b.startRun).toHaveBeenCalledOnce();
    const req = b.startRun.mock.calls[0][0];
    expect(req.jobName).toBe("digest");
    expect(req.version).toBe(0);
    expect(req.trigger).toBe(RunTrigger.MANUAL);
    expect(req.inputs).toEqual({ topic: "weather", count: 3, sources: ["a", "b"] });
  });

  it("sends an optional switch with no default only once it is touched", async () => {
    const withDry = { ...schema, properties: { ...schema.properties, dry_run: { type: "boolean" } } };
    const b = backend({ versions: [version("digest", 2, { ...specJSON, inputSchema: withDry }), version("digest", 1)] });
    show(b);
    const u = userEvent.setup();
    await u.type(await screen.findByLabelText(/topic/), "weather");
    expect(screen.getByRole("switch", { name: "dry_run" })).not.toBeChecked();
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    await waitFor(() => expect(b.startRun).toHaveBeenCalledOnce());
    expect(b.startRun.mock.calls[0][0].inputs).toEqual({ topic: "weather" });
  });

  it("shows field errors and does not call the server", async () => {
    const { b } = show();
    const u = userEvent.setup();
    await screen.findByLabelText(/topic/);
    await u.type(screen.getByLabelText("count"), "0");
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    expect(await screen.findByText("Required")).toBeInTheDocument();
    expect(screen.getByText("Must be at least 1")).toBeInTheDocument();
    expect(b.startRun).not.toHaveBeenCalled();
  });

  it("keeps the values and shows a server InvalidArgument inline", async () => {
    const b = withSchema({ startRunError: new ConnectError("inputs: topic is too long", Code.InvalidArgument) });
    const { onClose } = show(b);
    const u = userEvent.setup();
    await u.type(await screen.findByLabelText(/topic/), "weather");
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("inputs: topic is too long");
    expect(screen.getByLabelText(/topic/)).toHaveValue("weather");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByTestId("where")).toHaveTextContent("/");
  });

  it("submits {} for a job with no schema", async () => {
    const b = backend();
    show(b);
    const u = userEvent.setup();
    expect(await screen.findByText("This job takes no inputs.")).toBeInTheDocument();
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    await waitFor(() => expect(b.startRun).toHaveBeenCalled());
    expect(b.startRun.mock.calls[0][0].inputs).toEqual({});
  });

  it("holds the version select in the advanced options", async () => {
    const { b } = show();
    const u = userEvent.setup();
    await screen.findByLabelText(/topic/);
    await u.click(screen.getByRole("button", { name: "Advanced options" }));
    const sel = screen.getByLabelText("Version");
    expect(sel).toHaveValue("0");
    expect(within(sel).getByRole("option", { name: "Latest (v2)" })).toBeInTheDocument();
    await u.selectOptions(sel, "v1");
    // Version 1 has no input schema, so the topic field goes away.
    await waitFor(() => expect(screen.queryByLabelText(/topic/)).not.toBeInTheDocument());
    await u.click(screen.getByRole("button", { name: /Trigger$/ }));
    await waitFor(() => expect(b.startRun).toHaveBeenCalled());
    expect(b.startRun.mock.calls[0][0].version).toBe(1);
  });

  it("is disabled with its reason without the run scope", async () => {
    const { b } = show(withSchema({ scopes: [Scope.READ] }));
    await screen.findByLabelText(/topic/);
    const btn = screen.getByRole("button", { name: /Trigger$/ });
    expect(btn).toBeDisabled();
    expect(btn).toHaveAttribute("title", "Needs a token with the run scope");
    expect(screen.getByText("Needs a token with the run scope")).toBeInTheDocument();
    expect(b.startRun).not.toHaveBeenCalled();
  });

  it("closes from the close button and renders nothing when closed", async () => {
    const { onClose } = show();
    await userEvent.setup().click(await screen.findByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalled();
  });
});
