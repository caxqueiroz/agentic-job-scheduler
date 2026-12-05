import { create } from "@bufbuild/protobuf";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { AccessGrantSchema, KnownUserSchema, NamespaceRole, SubjectKind } from "../../gen/ajs/v1/access_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, renderApp } from "../../test/backend";

describe("AccessTab", () => {
  it("lists OpenFGA grants, grants a role, and revokes it", async () => {
    const aliceId = "11111111-1111-1111-1111-111111111111";
    const bobId = "22222222-2222-2222-2222-222222222222";
    const b = backend({
      scopes: [Scope.ADMIN],
      knownUsers: [
        create(KnownUserSchema, { id: aliceId, displayName: "Alice", email: "alice@example.test" }),
        create(KnownUserSchema, { id: bobId, displayName: "Bob", email: "bob@example.test" }),
      ],
      accessGrants: [
        create(AccessGrantSchema, {
          subjectKind: SubjectKind.USER,
          subjectId: aliceId,
          displayName: "Alice",
          email: "alice@example.test",
          role: NamespaceRole.VIEWER,
        }),
      ],
    });

    renderApp(b, "/admin/access");
    const user = userEvent.setup();

    expect(await screen.findByText("alice@example.test")).toBeInTheDocument();

    // Grant runner to Bob.
    await user.selectOptions(screen.getByLabelText("User"), bobId);
    await user.selectOptions(screen.getByLabelText("Role"), String(NamespaceRole.RUNNER));
    await user.click(screen.getByRole("button", { name: "Grant role" }));

    expect(await screen.findByText("bob@example.test")).toBeInTheDocument();
    expect(b.grantNamespaceRole).toHaveBeenCalledWith(
      expect.objectContaining({
        subjectKind: SubjectKind.USER,
        subjectId: bobId,
        role: NamespaceRole.RUNNER,
      }),
    );

    // Revoke Alice's viewer role.
    const table = screen.getByRole("table");
    const aliceRow = within(table).getByText("alice@example.test").closest("tr")!;
    await user.click(within(aliceRow).getByRole("button", { name: "Revoke" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));

    expect(b.revokeNamespaceRole).toHaveBeenCalledWith(
      expect.objectContaining({
        subjectKind: SubjectKind.USER,
        subjectId: aliceId,
        role: NamespaceRole.VIEWER,
      }),
    );
  });
});
