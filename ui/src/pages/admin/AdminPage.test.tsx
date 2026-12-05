import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, renderApp, type Backend } from "../../test/backend";

const adminSpies = (b: Backend) => [
  b.listTokens,
  b.createToken,
  b.revokeToken,
  b.listNamespaceAccess,
  b.grantNamespaceRole,
  b.revokeNamespaceRole,
  b.getNotificationSettings,
  b.setSlackWebhook,
  b.deleteSlackWebhook,
  b.sendTestNotification,
  b.listWebhooks,
  b.createWebhook,
  b.createEventWebhook,
  b.deleteWebhook,
  b.deleteEventWebhook,
  b.getTaskQueue,
];

describe("AdminPage", () => {
  it("sends /admin to the Tokens tab, with the four tabs and the rail item current", async () => {
    renderApp(backend({ scopes: [Scope.ADMIN] }), "/admin");
    const tabs = await screen.findByRole("navigation", { name: "Admin pages" });
    const links = within(tabs).getAllByRole("link");
    expect(links.map((a) => a.textContent)).toEqual([
      "Tokens",
      "Access",
      "Webhooks",
      "Slack",
      "About",
    ]);
    expect(links.map((a) => a.getAttribute("href"))).toEqual([
      "/admin/tokens",
      "/admin/access",
      "/admin/webhooks",
      "/admin/slack",
      "/admin/about",
    ]);
    expect(within(tabs).getByRole("link", { name: "Tokens" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(
      within(tabs).getByRole("link", { name: "Slack" }),
    ).not.toHaveAttribute("aria-current");
    expect(
      await screen.findByRole("button", { name: /New token/ }),
    ).toBeInTheDocument();

    const rail = screen.getByRole("link", { name: "Admin" });
    expect(rail).toHaveAttribute("href", "/admin");
    expect(rail).toHaveAttribute("aria-current", "page");
    expect(rail).not.toHaveAttribute("aria-disabled");
    // The rail item sits below the main nav, with the user menu.
    expect(
      within(screen.getByRole("navigation", { name: "Main" })).queryByRole(
        "link",
        { name: "Admin" },
      ),
    ).toBeNull();
  });

  it("puts Admin and the tab in the crumbs", async () => {
    renderApp(backend({ scopes: [Scope.ADMIN] }), "/admin/about");
    await screen.findByRole("navigation", { name: "Admin pages" });
    const crumbs = await screen.findByRole("navigation", {
      name: "breadcrumb",
    });
    expect(within(crumbs).getByText("Admin")).toBeInTheDocument();
    expect(within(crumbs).getByText("About")).toBeInTheDocument();
  });

  it.each(["tokens", "access", "webhooks", "slack", "about"])(
    "gates /admin/%s for a read-only token and makes no admin call",
    async (tab) => {
      const b = backend({ scopes: [Scope.READ] });
      renderApp(b, `/admin/${tab}`);
      expect(
        await screen.findByText("Needs an admin token"),
      ).toBeInTheDocument();
      expect(
        screen.queryByRole("navigation", { name: "Admin pages" }),
      ).toBeNull();
      expect(screen.queryByText("Coming soon")).toBeNull();

      expect(screen.queryByRole("link", { name: "Admin" })).toBeNull();
      const item = screen.getByTitle("Needs an admin token");
      expect(item).toHaveAttribute("aria-disabled", "true");
      expect(item).toHaveTextContent("Admin");

      for (const spy of adminSpies(b)) {
        expect(spy).not.toHaveBeenCalled();
      }
    },
  );

  it("shows NotFound for an unknown tab", async () => {
    renderApp(backend({ scopes: [Scope.ADMIN] }), "/admin/nope");
    expect(
      await screen.findByRole("heading", { name: "Page not found." }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("navigation", { name: "Admin pages" }),
    ).toBeNull();
  });
});
