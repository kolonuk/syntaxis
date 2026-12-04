// SPDX-License-Identifier: GPL-2.0-or-later
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { _setFetch } from "../lib/api";
import { ToastProvider } from "../ui/ui";
import { Chat, type Session } from "./Chat";

afterEach(cleanup);

const models = [
  { id: "prov/m1", name: "m1", provider: "prov", provider_id: 1 },
  { id: "prov/m2", name: "m2", provider: "prov", provider_id: 1 },
  { id: "@mine/x", name: "x", provider: "@mine", external: true },
];

function setup(session: Session) {
  const calls: { method: string; url: string; body: unknown }[] = [];
  const impl = (async (url: string | URL | Request, init?: RequestInit) => {
    const u = String(url);
    const method = init?.method ?? "GET";
    calls.push({ method, url: u, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    if (u.endsWith("/events")) return new Response("", { status: 200 });
    if (u.endsWith("/models")) return Response.json(models);
    if (method === "PATCH") return Response.json({ ...session });
    return new Response(/messages|commands|mcp|hooks|checkpoints|todos$/.test(u) ? "[]" : "{}", {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  }) as unknown as typeof fetch;
  _setFetch(impl);
  const real = globalThis.fetch;
  globalThis.fetch = impl;
  let changed = 0;
  render(
    <ToastProvider>
      <Chat
        session={session}
        userKey="u@example.com"
        onChanged={() => changed++}
        onDeleted={() => undefined}
        panelOpen
        setPanelOpen={() => undefined}
      />
    </ToastProvider>,
  );
  return { calls, changed: () => changed, restore: () => (globalThis.fetch = real) };
}

const base: Session = {
  id: "s1",
  title: "Fix the build",
  model: "m1",
  provider_id: 1,
  state: "idle",
  autonomy: "workspace",
};

describe("changing the model of an existing session", () => {
  it("warns before switching, then saves the choice and refreshes", async () => {
    const t = setup(base);
    try {
      const select = (await screen.findByLabelText("Model")) as HTMLSelectElement;
      await waitFor(() => expect(select.value).toBe("prov/m1"));
      fireEvent.change(select, { target: { value: "prov/m2" } });
      const dialog = await screen.findByRole("dialog", { name: /Switch to prov\/m2/ });
      expect(dialog.textContent).toMatch(/smaller context window/);
      expect(dialog.textContent).not.toMatch(/outside this machine/);
      expect(t.calls.some((c) => c.method === "PATCH")).toBe(false); // nothing saved yet
      fireEvent.click(screen.getByRole("button", { name: "Switch model" }));
      await waitFor(() => expect(t.changed()).toBe(1));
      const patch = t.calls.find((c) => c.method === "PATCH");
      expect(patch?.url).toBe("/api/sessions/s1");
      expect(patch?.body).toEqual({ model: "prov/m2" });
    } finally {
      t.restore();
    }
  });

  it("says when a hosted model would receive the conversation", async () => {
    const t = setup(base);
    try {
      const select = (await screen.findByLabelText("Model")) as HTMLSelectElement;
      await waitFor(() => expect(select.value).toBe("prov/m1"));
      fireEvent.change(select, { target: { value: "@mine/x" } });
      const dialog = await screen.findByRole("dialog", { name: /Switch to @mine\/x/ });
      expect(dialog.textContent).toMatch(/outside this machine/);
    } finally {
      t.restore();
    }
  });

  it("tells the user when the session's model has been removed, and lets them pick another", async () => {
    const t = setup({ ...base, model: "gone" });
    try {
      expect(await screen.findByRole("alert")).toBeTruthy();
      expect(screen.getByRole("alert").textContent).toMatch(/gone.*no longer available/);
      const select = screen.getByLabelText("Model") as HTMLSelectElement;
      expect(select.disabled).toBe(false);
      fireEvent.change(select, { target: { value: "prov/m1" } });
      expect(await screen.findByRole("dialog", { name: /Switch to prov\/m1/ })).toBeTruthy();
    } finally {
      t.restore();
    }
  });

  it("does not offer a change while a run is going", async () => {
    const t = setup({ ...base, state: "running" });
    try {
      const select = (await screen.findByLabelText("Model")) as HTMLSelectElement;
      expect(select.disabled).toBe(true);
    } finally {
      t.restore();
    }
  });
});
