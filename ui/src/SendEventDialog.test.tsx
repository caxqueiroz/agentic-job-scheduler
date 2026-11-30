import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";

import { Scope } from "./gen/ajs/v1/token_pb";
import { SendEventDialog } from "./SendEventDialog";
import { backend, renderPage } from "./test/backend";

function show(b = backend(), props: Partial<Parameters<typeof SendEventDialog>[0]> = {}) {
  const onClose = vi.fn();
  renderPage(b, <SendEventDialog jobName="digest" open onClose={onClose} {...props} />);
  return { b, onClose };
}

const send = () => screen.getByRole("button", { name: /Send event$/ });

describe("SendEventDialog", () => {
  it("validates the name", async () => {
    const { b } = show();
    const u = userEvent.setup();
    await u.type(await screen.findByLabelText("Event name"), "Bad-Name");
    expect(screen.getByText("Use lower-case letters, digits and _; start with a letter")).toBeInTheDocument();
    await u.click(send());
    expect(b.sendEvent).not.toHaveBeenCalled();
  });

  it("validates the body JSON", async () => {
    const { b } = show(backend(), { defaultName: "go" });
    const u = userEvent.setup();
    const body = await screen.findByLabelText("Body (JSON)");
    expect(body).toHaveValue("{}");
    fireEvent.change(body, { target: { value: "{" } });
    expect(screen.getByText("Not valid JSON")).toBeInTheDocument();
    await u.click(send());
    expect(b.sendEvent).not.toHaveBeenCalled();
  });

  it("refuses a body over 64 KiB", async () => {
    const { b } = show(backend(), { defaultName: "go" });
    const u = userEvent.setup();
    fireEvent.change(await screen.findByLabelText("Body (JSON)"), { target: { value: JSON.stringify({ x: "a".repeat(65 * 1024) }) } });
    expect(screen.getByText("The body is larger than 64 KiB")).toBeInTheDocument();
    await u.click(send());
    expect(b.sendEvent).not.toHaveBeenCalled();
  });

  it("counts bytes, not characters, for the 64 KiB limit", async () => {
    const { b } = show(backend(), { defaultName: "go" });
    const u = userEvent.setup();
    const text = JSON.stringify({ x: "é".repeat(40000) });
    expect(text.length).toBeLessThan(64 * 1024);
    fireEvent.change(await screen.findByLabelText("Body (JSON)"), { target: { value: text } });
    expect(screen.getByText("The body is larger than 64 KiB")).toBeInTheDocument();
    await u.click(send());
    expect(b.sendEvent).not.toHaveBeenCalled();
  });

  it("accepts a body of exactly 64 KiB and refuses one byte more", async () => {
    const { b } = show(backend(), { defaultName: "go" });
    const u = userEvent.setup();
    // {"x":""} is 8 bytes.
    const body = (n: number) => JSON.stringify({ x: "a".repeat(n) });
    expect(new TextEncoder().encode(body(65528)).length).toBe(65536);
    const field = await screen.findByLabelText("Body (JSON)");
    fireEvent.change(field, { target: { value: body(65529) } });
    expect(screen.getByText("The body is larger than 64 KiB")).toBeInTheDocument();
    await u.click(send());
    expect(b.sendEvent).not.toHaveBeenCalled();
    fireEvent.change(field, { target: { value: body(65528) } });
    expect(screen.queryByText("The body is larger than 64 KiB")).not.toBeInTheDocument();
    await u.click(send());
    await waitFor(() => expect(b.sendEvent).toHaveBeenCalledOnce());
  });

  it.each([
    ["a leading digit", "1abc", false],
    ["an empty name", "", false],
    ["63 characters", "a".repeat(63), true],
    ["64 characters", "a".repeat(64), false],
  ])("name pattern: %s", async (_label, name, ok) => {
    const { b } = show(backend());
    const u = userEvent.setup();
    const field = await screen.findByLabelText("Event name");
    if (name !== "") fireEvent.change(field, { target: { value: name } });
    await u.click(send());
    if (ok) {
      await waitFor(() => expect(b.sendEvent).toHaveBeenCalledOnce());
    } else {
      expect(screen.getByText("Use lower-case letters, digits and _; start with a letter")).toBeInTheDocument();
      expect(b.sendEvent).not.toHaveBeenCalled();
    }
  });

  it("sends the parsed body, shows the result and calls onSent", async () => {
    const onSent = vi.fn();
    const b = backend({ sendEventDeliveredTo: ["aaaaaaaa-2222-3333-4444-555555555555"] });
    show(b, { onSent });
    const u = userEvent.setup();
    await u.type(await screen.findByLabelText("Event name"), "data_ready");
    fireEvent.change(screen.getByLabelText("Body (JSON)"), { target: { value: '{"rows": 3}' } });
    await u.click(send());
    expect(await screen.findByText("Delivered to 1 run.")).toBeInTheDocument();
    expect(screen.getByText("aaaaaaaa-2222-3333-4444-555555555555")).toBeInTheDocument();
    expect(b.sendEvent).toHaveBeenCalledOnce();
    const req = b.sendEvent.mock.calls[0][0];
    expect(req.jobName).toBe("digest");
    expect(req.name).toBe("data_ready");
    expect(toJson(ValueSchema, req.body!)).toEqual({ rows: 3 });
    expect(onSent).toHaveBeenCalledOnce();
  });

  it("says when no run was waiting", async () => {
    show();
    await userEvent.setup().type(await screen.findByLabelText("Event name"), "nobody");
    await userEvent.setup().click(send());
    expect(await screen.findByText("No run was waiting for it.")).toBeInTheDocument();
  });

  it("prefills the name", async () => {
    show(backend(), { defaultName: "approval_ready" });
    expect(await screen.findByLabelText("Event name")).toHaveValue("approval_ready");
  });

  it("shows a server error inline", async () => {
    const b = backend({ sendEventError: new ConnectError("body rejected", Code.InvalidArgument) });
    show(b, { defaultName: "go" });
    await userEvent.setup().click(await screen.findByRole("button", { name: /Send event$/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("body rejected");
  });

  it("is disabled with its reason without the run scope", async () => {
    const { b } = show(backend({ scopes: [Scope.READ] }), { defaultName: "go" });
    await waitFor(() => expect(send()).toBeDisabled());
    expect(send()).toHaveAttribute("title", "Needs a token with the run scope");
    expect(b.sendEvent).not.toHaveBeenCalled();
  });
});
