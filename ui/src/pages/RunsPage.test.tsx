import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { backend, renderApp } from "../test/backend";

describe("RunsPage", () => {
  it("shows the Created after value of a link from a Home tile", async () => {
    const b = backend({ runStats: { total: { failed: 3 } } });
    renderApp(b, "/");
    await userEvent.click(await screen.findByRole("link", { name: /Failed/ }));
    const field = (await screen.findByLabelText("Created after")) as HTMLInputElement;
    // A datetime-local input drops a value it cannot parse, so it must be set.
    await waitFor(() => expect(field.value).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/));
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ createdAfter: expect.anything() })));
  });
});
