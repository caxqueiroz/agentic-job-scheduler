import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { NotificationSettingsSchema } from "../../gen/ajs/v1/notification_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, renderApp } from "../../test/backend";

const url = "https://hooks.slack.com/services/T000/B000/XXXX";
const admin = () => backend({ scopes: [Scope.ADMIN] });

async function open(b = admin()) {
  renderApp(b, "/admin/slack");
  await screen.findByRole("heading", { name: "Slack alerts" });
  return b;
}

const saved = () => create(NotificationSettingsSchema, { slackSet: true, slackHost: "hooks.slack.com", events: ["run_failed"] });

describe("SlackTab", () => {
  it("shows Slack off, with a form with every alert ticked and an empty URL", async () => {
    await open();
    expect(await screen.findByText("Slack alerts are off")).toBeInTheDocument();
    for (const name of ["Run late", "Run failed", "Calendar coverage ending"]) {
      expect(screen.getByRole("checkbox", { name })).toBeChecked();
    }
    expect(screen.getByLabelText("Webhook URL")).toHaveValue("");
    expect(screen.getByLabelText("Webhook URL")).toHaveAttribute("type", "password");
  });

  it("keeps the URL field out of password managers", async () => {
    await open();
    const field = await screen.findByLabelText("Webhook URL");
    expect(field).toHaveAttribute("type", "password");
    expect(field).toHaveAttribute("autocomplete", "new-password");
    expect(field).toHaveAttribute("data-1p-ignore");
    expect(field).toHaveAttribute("data-lpignore", "true");
  });

  it("saves the URL, the alerts and the jobs, then clears the URL and never shows it", async () => {
    const b = await open();
    const user = userEvent.setup();
    await screen.findByText("Slack alerts are off");
    await user.type(screen.getByLabelText("Webhook URL"), url);
    await user.click(screen.getByRole("checkbox", { name: "Calendar coverage ending" }));
    await user.type(screen.getByLabelText("Only these jobs"), "nightly-report");
    await user.click(screen.getByRole("button", { name: "Add job" }));
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByText("Posting to hooks.slack.com")).toBeInTheDocument();
    expect(b.setSlackWebhook).toHaveBeenCalledTimes(1);
    expect(b.setSlackWebhook.mock.calls[0][0]).toMatchObject({ url, events: ["run_late", "run_failed"], jobs: ["nightly-report"] });
    const status = screen.getByTestId("slack-status");
    expect(within(status).getByText("Run late")).toBeInTheDocument();
    expect(within(status).getByText("Run failed")).toBeInTheDocument();
    expect(within(status).getByText("Only nightly-report")).toBeInTheDocument();
    expect(screen.getByLabelText("Webhook URL")).toHaveValue("");
    expect(document.body.innerHTML).not.toContain("XXXX");
    expect(JSON.stringify({ ...sessionStorage, ...localStorage, href: window.location.href })).not.toContain("XXXX");
  });

  it("blocks saving with no alert ticked", async () => {
    const b = await open();
    const user = userEvent.setup();
    await screen.findByText("Slack alerts are off");
    await user.type(screen.getByLabelText("Webhook URL"), url);
    for (const name of ["Run late", "Run failed", "Calendar coverage ending"]) {
      await user.click(screen.getByRole("checkbox", { name }));
    }
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Pick at least one alert")).toBeInTheDocument();
    expect(b.setSlackWebhook).not.toHaveBeenCalled();
  });

  it("blocks a URL that is not a Slack incoming webhook", async () => {
    const b = await open();
    const user = userEvent.setup();
    await screen.findByText("Slack alerts are off");
    await user.type(screen.getByLabelText("Webhook URL"), "https://example.com/hook");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Use a Slack incoming webhook URL (https://hooks.slack.com/…)")).toBeInTheDocument();
    expect(b.setSlackWebhook).not.toHaveBeenCalled();
  });

  it("sends a test and shows Slack's answer, or the error", async () => {
    const b = admin();
    b.notification = saved();
    await open(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Send test" }));
    expect(await screen.findByText("Slack answered 200")).toBeInTheDocument();

    b.slackTestError = new ConnectError("slack said no", Code.Unavailable);
    await user.click(screen.getByRole("button", { name: "Send test" }));
    expect(await screen.findByText("slack said no")).toBeInTheDocument();
    expect(screen.queryByText("Slack answered 200")).toBeNull();
  });

  it("removes the webhook after confirming", async () => {
    const b = admin();
    b.notification = saved();
    await open(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    expect(b.deleteSlackWebhook).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Remove" }));
    expect(await screen.findByText("Slack alerts are off")).toBeInTheDocument();
    expect(b.deleteSlackWebhook).toHaveBeenCalledTimes(1);
  });

  it("when saved, hints at replacing and requires a URL", async () => {
    const b = admin();
    b.notification = create(NotificationSettingsSchema, { slackSet: true, slackHost: "hooks.slack.com", events: ["run_failed"], jobs: ["a", "b"] });
    await open(b);
    const user = userEvent.setup();
    const input = await screen.findByLabelText("Webhook URL");
    expect(input).toHaveAttribute("placeholder", "Saved. Enter a new URL to replace it.");
    expect(input).toHaveValue("");
    expect(screen.getByText("Only a, b")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Enter the webhook URL")).toBeInTheDocument();
    await waitFor(() => expect(b.setSlackWebhook).not.toHaveBeenCalled());
  });

  it("says All alerts when the saved alert list is empty", async () => {
    const b = admin();
    b.notification = create(NotificationSettingsSchema, { slackSet: true, slackHost: "hooks.slack.com", events: [] });
    await open(b);
    expect(within(await screen.findByTestId("slack-status")).getByText("All alerts")).toBeInTheDocument();
  });

  it("cancelling Remove makes no call", async () => {
    const b = admin();
    b.notification = saved();
    await open(b);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    const dialog = await screen.findByRole("dialog", { name: "Remove Slack alerts?" });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(b.deleteSlackWebhook).not.toHaveBeenCalled();
    expect(screen.getByText("Posting to hooks.slack.com")).toBeInTheDocument();
  });

  it("keeps the typed URL and shows the error when a save fails", async () => {
    const b = await open();
    const user = userEvent.setup();
    await screen.findByText("Slack alerts are off");
    await user.type(screen.getByLabelText("Webhook URL"), url);
    b.notificationError = new ConnectError("slack save broke", Code.Internal);
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("slack save broke")).toBeInTheDocument();
    expect(screen.getByLabelText("Webhook URL")).toHaveValue(url);
  });

  it("puts the live region on the status text only, not around the buttons", async () => {
    const b = admin();
    b.notification = saved();
    await open(b);
    await screen.findByText("Posting to hooks.slack.com");
    const regions = screen.getAllByRole("status");
    expect(regions).toHaveLength(1);
    expect(regions[0]).toHaveTextContent("Posting to hooks.slack.com");
    expect(within(regions[0]).queryByRole("button")).toBeNull();
    expect(screen.getByTestId("slack-status")).not.toHaveAttribute("role");
    await userEvent.click(screen.getByRole("button", { name: "Send test" }));
    await screen.findByText("Slack answered 200");
    for (const r of screen.getAllByRole("status")) expect(within(r).queryByRole("status")).toBeNull();
  });
});
