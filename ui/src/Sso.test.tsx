import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Scope } from "./gen/ajs/v1/token_pb";
import { backend, renderApp } from "./test/backend";

afterEach(() => {
  vi.restoreAllMocks();
});

describe("SSO", () => {
  it("renders Sign in with Google when /auth/providers advertises it and shows auth_error", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ providers: [{ id: "google", name: "Google" }], token_login: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    renderApp(backend(), "/jobs?auth_error=domain_not_allowed", false);

    const link = await screen.findByRole("link", { name: "Sign in with Google" });
    expect(link).toHaveAttribute("href", "/auth/login/google?next=%2Fjobs");
    expect(await screen.findByRole("alert")).toHaveTextContent("Google Workspace domain is not allowed");
  });

  it("restores an HttpOnly SSO session without sessionStorage token, switches namespaces, and logs out via /auth/logout", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(null, { status: 204 }));
    const b = backend({
      namespace: "default",
      scopes: [Scope.READ],
      ssoSession: {
        userId: "11111111-1111-1111-1111-111111111111",
        displayName: "Alice Example",
        availableNamespaces: ["default", "analytics"],
        scopesByNamespace: {
          default: [Scope.READ],
          analytics: [Scope.READ, Scope.RUN],
        },
      },
    });

    renderApp(b, "/jobs", false);
    const user = userEvent.setup();

    expect(await screen.findByRole("heading", { name: "Jobs" })).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();

    await user.click(await screen.findByRole("button", { name: "User menu" }));
    expect(await screen.findByText("Alice Example")).toBeInTheDocument();
    await user.click(await screen.findByRole("menuitem", { name: "analytics" }));
    expect(b.switchNamespace).toHaveBeenCalledWith("analytics");

    await user.click(await screen.findByRole("button", { name: "User menu" }));
    await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
    expect(fetchSpy).toHaveBeenCalledWith(
      "/auth/logout",
      expect.objectContaining({ method: "POST", headers: { "X-AJS-CSRF": "1" } }),
    );
  });

  it("shows No namespace access screen when an SSO user has zero OpenFGA namespaces", async () => {
    const b = backend({
      namespace: "",
      scopes: [],
      ssoSession: {
        userId: "11111111-1111-1111-1111-111111111111",
        displayName: "New User",
        availableNamespaces: [],
      },
    });

    renderApp(b, "/jobs", false);
    expect(await screen.findByRole("heading", { name: "No namespace access" })).toBeInTheDocument();
    expect(screen.getByText(/New User/)).toBeInTheDocument();
  });
});
