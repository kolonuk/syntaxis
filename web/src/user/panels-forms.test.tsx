// SPDX-License-Identifier: GPL-2.0-or-later
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { _setFetch } from "../lib/api";
import { ToastProvider } from "../ui/ui";
import App from "./App";
import { Automations } from "./Automations";
import { ApiTokens } from "./ApiTokens";

beforeEach(() => localStorage.clear());
afterEach(cleanup);

interface Call {
  method: string;
  path: string;
}
function serve(routes: Record<string, unknown>) {
  const calls: Call[] = [];
  _setFetch((async (url: string, init: RequestInit) => {
    const method = init.method ?? "GET";
    const path = url.replace(/^\/api/, "");
    calls.push({ method, path });
    const hit = routes[`${method} ${path}`] ?? routes[`${method} ${path.split("?")[0]}`];
    return new Response(JSON.stringify(hit === undefined ? [] : hit), { status: 200 });
  }) as typeof fetch);
  return calls;
}

const me = {
  kind: "user",
  name: "Ann",
  email: "ann@example.com",
  totp_enabled: true,
  must_change_password: false,
  password_days_left: -1,
  csrf: "c",
  remind_2fa: false,
};
const usage = {
  daily: { Used: 0, Limit: 0 },
  monthly: { Used: 0, Limit: 0 },
  sandbox_seconds: { Used: 0, Limit: 0 },
};
const session = {
  id: "s1",
  title: "Fix the build",
  model: "m1",
  state: "idle",
  autonomy: "workspace",
  updated_at: "2026-12-01T10:00:00Z",
};
const models = [{ id: "prov/m1", name: "m1", provider: "prov", tools: true, recommended: false }];

describe("API tokens", () => {
  it("can be deleted, including one that was already revoked", async () => {
    const calls = serve({
      "GET /tokens": [
        { id: 1, name: "old", prefix: "syx_ab", scope: "read", created_at: "x", revoked: true },
        { id: 2, name: "live", prefix: "syx_cd", scope: "run", created_at: "x", revoked: false },
      ],
      "DELETE /tokens/1": { ok: true },
    });
    render(
      <ToastProvider>
        <ApiTokens />
      </ToastProvider>,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Delete old" }));
    await waitFor(() =>
      expect(calls.some((c) => c.method === "DELETE" && c.path === "/tokens/1?remove=1")).toBe(
        true,
      ),
    );
    // a token still in use can be revoked first or deleted outright
    expect(screen.getAllByRole("button", { name: "Revoke" })).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Delete live" })).toBeTruthy();
  });
});

describe("the side panels", () => {
  it("minimise to a strip at the window's edge, come back, and resize with the keyboard", async () => {
    sessionStorage.setItem("syx-current-session", "s1");
    serve({
      "GET /me": me,
      "GET /sessions": [session],
      "GET /usage": usage,
      "GET /models": models,
    });
    render(<App />);
    const sessions = await screen.findByRole("navigation", { name: "Sessions" });
    expect(screen.queryByRole("button", { name: "Show the sessions list" })).toBeNull();

    const sep = screen.getByRole("separator", { name: "Resize the sessions list" });
    expect(sep.getAttribute("aria-valuenow")).toBe("280");
    fireEvent.keyDown(sep, { key: "ArrowRight", shiftKey: true });
    expect(sep.getAttribute("aria-valuenow")).toBe("360");
    expect(localStorage.getItem("syntaxis.sessions-width")).toBe("360");

    fireEvent.click(within(sessions).getByRole("button", { name: "Minimise the sessions list" }));
    expect(sessions.className).toContain("minimised");
    fireEvent.click(screen.getByRole("button", { name: "Show the sessions list" }));
    expect(sessions.className).not.toContain("minimised");
    expect(localStorage.getItem("syntaxis.sessions-minimised")).toBe("0");

    const details = await screen.findByRole("complementary", { name: "Session details" });
    fireEvent.click(within(details).getByRole("button", { name: "Minimise the side panel" }));
    expect(localStorage.getItem("syntaxis.panel-minimised")).toBe("1");
    fireEvent.click(screen.getByRole("button", { name: "Show the session details" }));
    expect(localStorage.getItem("syntaxis.panel-minimised")).toBe("0");
    sessionStorage.clear();
  });
});

describe("the new session dialog", () => {
  it("is split into labelled sections", async () => {
    serve({
      "GET /me": me,
      "GET /sessions": [],
      "GET /usage": usage,
      "GET /models": models,
      "GET /parallel/capacity": { max: 3, recommended: 2, limits: [] },
    });
    render(<App />);
    fireEvent.click((await screen.findAllByRole("button", { name: /New session/ }))[0]!);
    const dialog = await screen.findByRole("dialog", { name: "New session" });
    for (const name of ["Session", "Model", "Code and tools", "How it works"]) {
      expect(within(dialog).getByRole("region", { name })).toBeTruthy();
    }
    expect(await within(dialog).findByRole("region", { name: "Parallel attempts" })).toBeTruthy();
  });
});

describe("automations", () => {
  it("offers the time zones in a list that starts on this device's own", async () => {
    serve({
      "GET /automations": [],
      "GET /automation-kinds": { watch: [], min_schedule_minutes: 5, min_watch_minutes: 5 },
      "GET /models": models,
    });
    render(
      <ToastProvider>
        <Automations onOpenSession={() => undefined} />
      </ToastProvider>,
    );
    fireEvent.click(await screen.findByRole("button", { name: "New automation" }));
    const zone = (await screen.findByLabelText("Time zone")) as HTMLSelectElement;
    expect(zone.tagName).toBe("SELECT");
    expect(zone.value).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
    expect([...zone.options].some((o) => o.value === "UTC")).toBe(true);
    const dialog = screen.getByRole("dialog");
    for (const name of ["Name", "When it runs", "What it does", "Repository"]) {
      expect(within(dialog).getByRole("region", { name })).toBeTruthy();
    }
  });
});
