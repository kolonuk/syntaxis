// SPDX-License-Identifier: GPL-2.0-or-later
import { createHmac, randomBytes } from "node:crypto";
import { request, type APIRequestContext } from "@playwright/test";

export const BASE_URL = process.env.BASE_URL ?? "http://127.0.0.1:8080";
export const ADMIN_URL = process.env.ADMIN_URL ?? "http://127.0.0.1:8081";

/** The signed-in browser state lives only in the test run's environment: nothing is written to disk. */
export type BrowserState = Awaited<ReturnType<APIRequestContext["storageState"]>>;
export function savedState(which: "admin" | "user"): BrowserState | undefined {
  const raw = process.env[`E2E_${which.toUpperCase()}_STATE`];
  return raw ? (JSON.parse(raw) as BrowserState) : undefined;
}

/** A time-based one-time code (RFC 6238: SHA-1, 30 seconds, 6 digits) for a base32 secret. */
export function totp(secret: string, at = Date.now()): string {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const ch of secret.toUpperCase().replace(/=+$/, ""))
    bits += alphabet.indexOf(ch).toString(2).padStart(5, "0");
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 1000 / 30)));
  const mac = createHmac("sha1", key).update(counter).digest();
  const off = mac[mac.length - 1]! & 0x0f;
  const n = mac.readUInt32BE(off) & 0x7fffffff;
  return String(n % 1_000_000).padStart(6, "0");
}

let lastWindow = 0;
/** A code is accepted once, so wait for the next window when this one was already used. */
async function freshCode(secret: string): Promise<string> {
  let w = Math.floor(Date.now() / 30_000);
  if (w <= lastWindow) {
    await new Promise((r) => setTimeout(r, 30_000 - (Date.now() % 30_000) + 500));
    w = Math.floor(Date.now() / 30_000);
  }
  lastWindow = w;
  return totp(secret);
}

let csrfToken = "";

async function api(
  ctx: APIRequestContext,
  base: string,
  method: string,
  path: string,
  data?: unknown,
) {
  const res = await ctx.fetch(base + "/api" + path, {
    method,
    data,
    headers: { Origin: base, ...(csrfToken ? { "X-CSRF-Token": csrfToken } : {}) },
  });
  const text = await res.text();
  const body = text ? JSON.parse(text) : {};
  if (!res.ok()) throw new Error(`${method} ${path}: HTTP ${res.status()} ${text.slice(0, 200)}`);
  if (typeof body.csrf === "string") csrfToken = body.csrf;
  return body as Record<string, any>;
}

/** Signs in, setting up two-factor authentication the first time, and returns the browser state. */
async function signIn(base: string, email: string, password: string): Promise<BrowserState> {
  const ctx = await request.newContext({ baseURL: base });
  try {
    csrfToken = "";
    const login = await api(ctx, base, "POST", "/login", { email, password });
    if (login.needs_mfa) throw new Error("two-factor is already set up for " + email);
    const begin = await api(ctx, base, "POST", "/2fa/begin");
    await api(ctx, base, "POST", "/2fa/confirm", { code: await freshCode(begin.secret) });
    await api(ctx, base, "GET", "/me");
    return await ctx.storageState();
  } finally {
    await ctx.dispose();
  }
}

/** Adds the stand-in model server (E2E_MODEL_URL) as a provider and enables its model. */
async function registerStandIn(admin: APIRequestContext) {
  const url = process.env.E2E_MODEL_URL;
  if (!url) return;
  // a VM that is used again already has the provider: the run then uses that one
  const existing = (await api(admin, ADMIN_URL, "GET", "/providers")) as unknown as {
    id: number;
    name: string;
  }[];
  const have = existing.find((p) => p.name === "stand-in");
  const added = have
    ? { id: have.id }
    : await api(admin, ADMIN_URL, "POST", "/providers", {
        name: "stand-in",
        kind: "ollama",
        base_url: url,
        concurrency: 1,
      });
  // attachments are off until an admin allows them; the session screen tests attach a file
  await api(admin, ADMIN_URL, "PUT", "/settings", { uploads_enabled: "true" });
  await api(admin, ADMIN_URL, "POST", `/providers/${added.id}/refresh`);
  const models = (await api(admin, ADMIN_URL, "GET", "/models")) as unknown as { id: number }[];
  for (const m of models)
    await api(admin, ADMIN_URL, "POST", `/models/${m.id}/enabled`, { enabled: true });
}

/**
 * Makes a signed-in admin and a signed-in user for the screen tests. Passwords are random, used once and never written anywhere; the session cookies stay in memory. The admin comes from the
 * installer's single-use link (E2E_SETUP_TOKEN) or from a known password (E2E_ADMIN_PASSWORD, for an
 * instance started with a bootstrap admin). Without either the screen tests are skipped.
 */
export async function prepareSessions(): Promise<boolean> {
  const email = process.env.E2E_ADMIN_EMAIL ?? "admin@example.com";
  const token = process.env.E2E_SETUP_TOKEN;
  let password = process.env.E2E_ADMIN_PASSWORD ?? "";
  if (!token && !password) return false;
  if (token) {
    password = `Ee2e-${randomBytes(9).toString("base64url")}-1!`;
    const ctx = await request.newContext({ baseURL: ADMIN_URL });
    await api(ctx, ADMIN_URL, "POST", "/setup", { token, password });
    await ctx.dispose();
  }
  const adminState = await signIn(ADMIN_URL, email, password);
  process.env.E2E_ADMIN_STATE = JSON.stringify(adminState);

  // a user, invited by the admin and signed in
  const admin = await request.newContext({ baseURL: ADMIN_URL, storageState: adminState });
  csrfToken = "";
  await api(admin, ADMIN_URL, "GET", "/me");
  const userEmail = `e2e-user-${randomBytes(4).toString("hex")}@example.com`;
  process.env.E2E_USER_EMAIL = userEmail;
  const invite = await api(admin, ADMIN_URL, "POST", "/users", {
    email: userEmail,
    name: "E2E User",
  });
  await registerStandIn(admin);
  await admin.dispose();
  const userToken = new URL(invite.invite_url as string).searchParams.get("token") ?? "";
  const userPassword = `Ue2e-${randomBytes(9).toString("base64url")}-2!`;
  const anon = await request.newContext({ baseURL: BASE_URL });
  csrfToken = "";
  await api(anon, BASE_URL, "POST", "/invite/accept", { token: userToken, password: userPassword });
  await anon.dispose();
  process.env.E2E_USER_STATE = JSON.stringify(await signIn(BASE_URL, userEmail, userPassword));
  return true;
}
