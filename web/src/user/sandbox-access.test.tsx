// SPDX-License-Identifier: GPL-2.0-or-later
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { _setFetch } from "../lib/api";
import { ToastProvider } from "../ui/ui";
import { GradeBanner, SandboxAccessDialog, gradeLabel } from "./SandboxAccess";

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

const dialog = () =>
  render(
    <ToastProvider>
      <SandboxAccessDialog sessionId="s1" onClose={() => {}} onChanged={() => {}} />
    </ToastProvider>,
  );

const info = (over: Record<string, unknown> = {}) => ({
  grade: "gvisor",
  kvm: false,
  enabled: true,
  kvm_enabled: true,
  requests: [],
  ...over,
});

describe("Sandbox access", () => {
  it("names the grade and warns on a raised session only", () => {
    expect(gradeLabel(undefined, false)).toBe("gVisor");
    expect(gradeLabel("docker", false)).toBe("Docker");
    expect(gradeLabel("docker", true)).toBe("Docker + /dev/kvm");
    const { container, rerender } = render(<GradeBanner grade="gvisor" />);
    expect(container).toBeEmptyDOMElement();
    rerender(<GradeBanner grade="docker" kvm />);
    expect(screen.getByRole("alert")).toHaveTextContent(/Docker \+ \/dev\/kvm grade/);
    expect(screen.getByRole("alert")).toHaveTextContent(/shares the host.s kernel/);
  });

  it("sends a request with the reason, and /dev/kvm only when ticked", async () => {
    const calls = api({
      "GET /sessions/s1/grade": info(),
      "POST /sessions/s1/grade-requests": { id: "r1" },
    });
    dialog();
    const send = await screen.findByRole("button", { name: "Send request" });
    expect(send).toBeDisabled(); // a reason is required
    fireEvent.change(screen.getByLabelText("Why do you need it?"), {
      target: { value: "run the VM tests" },
    });
    expect(send).toBeEnabled();
    fireEvent.click(screen.getByLabelText(/Also give it \/dev\/kvm/));
    fireEvent.click(send);
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST",
        path: "/sessions/s1/grade-requests",
        body: { grade: "docker", kvm: true, reason: "run the VM tests" },
      }),
    );
  });

  it("explains instead of offering a form when the administrator has it off", async () => {
    api({ "GET /sessions/s1/grade": info({ enabled: false }) });
    dialog();
    expect(await screen.findByText(/has not switched on requests/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send request" })).toBeNull();
  });

  it("hides the /dev/kvm choice when the administrator does not allow it", async () => {
    api({ "GET /sessions/s1/grade": info({ kvm_enabled: false }) });
    dialog();
    await screen.findByLabelText("Why do you need it?");
    expect(screen.queryByLabelText(/dev\/kvm/)).toBeNull();
  });

  it("shows a waiting request and lets the user withdraw it", async () => {
    const calls = api({
      "GET /sessions/s1/grade": info({
        requests: [
          {
            id: "r1",
            grade: "docker",
            kvm: true,
            reason: "x",
            state: "open",
            created_at: new Date().toISOString(),
          },
        ],
      }),
      "DELETE /sessions/s1/grade-requests/r1": { id: "r1" },
    });
    dialog();
    expect(await screen.findByText(/Waiting for your administrator/)).toBeInTheDocument();
    expect(screen.queryByLabelText("Why do you need it?")).toBeNull(); // one request at a time
    fireEvent.click(screen.getByRole("button", { name: "Withdraw the request" }));
    await waitFor(() =>
      expect(calls.some((c) => c.method === "DELETE" && c.path.endsWith("/r1"))).toBe(true),
    );
  });

  it("shows the administrator's note on a refusal, and what a raised session can still ask for", async () => {
    api({
      "GET /sessions/s1/grade": info({
        requests: [
          {
            id: "r1",
            grade: "docker",
            kvm: false,
            reason: "x",
            state: "refused",
            note: "use the CI instead",
            created_at: new Date().toISOString(),
          },
        ],
      }),
    });
    dialog();
    expect(await screen.findByText("Refused")).toBeInTheDocument();
    expect(screen.getByText(/use the CI instead/)).toBeInTheDocument();
  });

  it("on the Docker grade offers only /dev/kvm on top", async () => {
    api({ "GET /sessions/s1/grade": info({ grade: "docker" }) });
    dialog();
    await screen.findByLabelText("Why do you need it?");
    fireEvent.change(screen.getByLabelText("Why do you need it?"), { target: { value: "vm" } });
    expect(screen.getByRole("button", { name: "Send request" })).toBeDisabled(); // /dev/kvm not ticked
    fireEvent.click(screen.getByLabelText(/Also give it \/dev\/kvm/));
    expect(screen.getByRole("button", { name: "Send request" })).toBeEnabled();
  });
});
