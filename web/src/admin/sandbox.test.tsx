// SPDX-License-Identifier: GPL-2.0-or-later
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { _setFetch } from "../lib/api";
import { ToastProvider } from "../ui/ui";
import { navGroups } from "./App";
import { SandboxTab } from "./SandboxTab";

afterEach(cleanup);

interface Call {
  method: string;
  path: string;
  body: unknown;
}

function api(routes: Record<string, unknown>) {
  const calls: Call[] = [];
  _setFetch((async (url: string, init: RequestInit) => {
    const method = init.method ?? "GET";
    const path = url.replace(/^\/api/, "");
    calls.push({ method, path, body: init.body ? JSON.parse(String(init.body)) : undefined });
    const hit = routes[`${method} ${path}`];
    if (hit === undefined)
      return new Response(JSON.stringify({ error: "no such route in the test" }), { status: 404 });
    return new Response(JSON.stringify(hit), { status: 200 });
  }) as typeof fetch);
  return calls;
}

const request = {
  id: "r1",
  session: "s1",
  user: "dev@example.com",
  title: "Fix the build",
  repo: "acme/app",
  grade: "docker",
  kvm: true,
  reason: "Run the VM tests",
  state: "open",
  created_at: new Date().toISOString(),
};

const routes = (over: Record<string, unknown> = {}) => ({
  "GET /sandbox-grades": { enabled: true, kvm: true, raised: 1 },
  "GET /grade-requests?state=open": [request],
  "GET /grade-requests?state=granted": [
    { ...request, id: "r0", session: "s0", title: "Old one", state: "granted", granted_kvm: false },
  ],
  ...over,
});

describe("Sandbox access tab", () => {
  it("is in the menu under Sessions & egress", () => {
    const g = navGroups(false).find((x) => x.label === "Sessions & egress");
    expect(g?.items.map((i) => i.id)).toContain("sandbox");
  });

  it("explains the grades, lists requests with the reason, and shows who has access", async () => {
    api(routes());
    render(
      <ToastProvider>
        <SandboxTab />
      </ToastProvider>,
    );
    expect(await screen.findByText(/Every session starts in a gVisor sandbox/)).toBeInTheDocument();
    expect(screen.getByText("Run the VM tests")).toBeInTheDocument();
    expect(screen.getAllByText(/dev@example.com/).length).toBe(2); // waiting and granted
    expect(screen.getByText(/asks for the Docker grade with \/dev\/kvm/)).toBeInTheDocument();
    expect(screen.getByText("Old one")).toBeInTheDocument();
    expect(screen.getByText("1 session has extra access.")).toBeInTheDocument();
  });

  it("grants as asked, grants without /dev/kvm, and refuses, each with the note", async () => {
    const calls = api(
      routes({
        "POST /grade-requests/r1/grant": { ok: true },
        "POST /grade-requests/r1/refuse": { ok: true },
      }),
    );
    render(
      <ToastProvider>
        <SandboxTab />
      </ToastProvider>,
    );
    const review = async () => {
      fireEvent.click(await screen.findByRole("button", { name: "Review" }));
      fireEvent.change(await screen.findByLabelText(/Note for the user/), {
        target: { value: "ok for this repo" },
      });
    };
    await review();
    expect(
      within(screen.getByRole("dialog")).getByText(/shares the host.s kernel/),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Grant without /dev/kvm" }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST",
        path: "/grade-requests/r1/grant",
        body: { kvm: false, note: "ok for this repo" },
      }),
    );
    await review();
    fireEvent.click(screen.getByRole("button", { name: "Grant with /dev/kvm" }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST",
        path: "/grade-requests/r1/grant",
        body: { note: "ok for this repo" },
      }),
    );
    await review();
    fireEvent.click(screen.getByRole("button", { name: "Refuse" }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST",
        path: "/grade-requests/r1/refuse",
        body: { note: "ok for this repo" },
      }),
    );
  });

  it("switches requests and /dev/kvm on and off, and removes access from one session or all", async () => {
    const calls = api(
      routes({
        "PUT /sandbox-grades": { enabled: false, kvm: true, revoked: 1 },
        "POST /sessions/s0/grade/revoke": { ok: true },
        "POST /sandbox-grades/revoke-all": { revoked: 1 },
      }),
    );
    render(
      <ToastProvider>
        <SandboxTab />
      </ToastProvider>,
    );
    fireEvent.click(await screen.findByLabelText("Let users ask for the Docker grade"));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "PUT",
        path: "/sandbox-grades",
        body: { enabled: false },
      }),
    );
    fireEvent.click(screen.getByLabelText("Allow /dev/kvm with the Docker grade"));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "PUT",
        path: "/sandbox-grades",
        body: { kvm: false },
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Remove access" }));
    await waitFor(() =>
      expect(calls.some((c) => c.path === "/sessions/s0/grade/revoke")).toBe(true),
    );
    // removing everything asks first
    fireEvent.click(screen.getByRole("button", { name: "Remove all extra access" }));
    expect(calls.some((c) => c.path === "/sandbox-grades/revoke-all")).toBe(false);
    fireEvent.click(await screen.findByRole("button", { name: "Remove all" }));
    await waitFor(() =>
      expect(calls.some((c) => c.path === "/sandbox-grades/revoke-all")).toBe(true),
    );
  });

  it("says so when nothing is waiting", async () => {
    api(routes({ "GET /grade-requests?state=open": [], "GET /grade-requests?state=granted": [] }));
    render(
      <ToastProvider>
        <SandboxTab />
      </ToastProvider>,
    );
    expect(await screen.findByText("No requests waiting")).toBeInTheDocument();
    expect(screen.getByText("None")).toBeInTheDocument();
  });
});
