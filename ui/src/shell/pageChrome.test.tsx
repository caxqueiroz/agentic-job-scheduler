import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it } from "vitest";

import { renderApp } from "../test/render";
import { Crumbs } from "../ui/Crumbs";
import { PageChromeProvider, usePageChrome, usePageChromeState } from "./pageChrome";

function Bar() {
  const { crumbs, actions } = usePageChromeState();
  return (
    <header>
      <Crumbs items={crumbs} />
      <div>{actions}</div>
    </header>
  );
}

function Page({ value, action }: { value: string; action?: string }) {
  usePageChrome({ crumbs: [{ label: "Job", value, to: `/jobs/${value}` }], actions: action ? <button type="button">{action}</button> : undefined });
  return <p>page</p>;
}

// Host shows page a with the Trigger action; "next" swaps to page b without
// one, and "leave" unmounts the page.
function Host() {
  const [step, setStep] = useState(0);
  return (
    <PageChromeProvider>
      <Bar />
      {step === 0 && <Page value="a" action="Trigger" />}
      {step === 1 && <Page value="b" />}
      <button type="button" onClick={() => setStep(1)}>
        next
      </button>
      <button type="button" onClick={() => setStep(2)}>
        leave
      </button>
    </PageChromeProvider>
  );
}

describe("page chrome", () => {
  it("shows the crumbs and the action a page declares, label over value", async () => {
    renderApp(<Host />);
    expect(await screen.findByRole("link", { name: "a" })).toHaveAttribute("href", "/jobs/a");
    expect(screen.getByText("Job")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Trigger" })).toBeInTheDocument();
  });

  it("follows the next page, dropping its action", async () => {
    renderApp(<Host />);
    await userEvent.click(await screen.findByRole("button", { name: "next" }));
    expect(await screen.findByRole("link", { name: "b" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Trigger" })).not.toBeInTheDocument();
  });

  it("clears the chrome when the page unmounts", async () => {
    renderApp(<Host />);
    await userEvent.click(await screen.findByRole("button", { name: "leave" }));
    expect(screen.queryByRole("link", { name: "a" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Trigger" })).not.toBeInTheDocument();
  });

  it("is a no-op outside a provider", () => {
    renderApp(<Page value="x" />);
    expect(screen.getByText("page")).toBeInTheDocument();
  });
});
