// SPDX-License-Identifier: GPL-2.0-or-later
import { expect, test, type Page } from "@playwright/test";
import { fits, scan, sizes, watchErrors } from "./helpers";
import { BASE_URL, savedState } from "./session";

// The session screen, signed in, with a real sandbox and the stand-in model (e2e/stand-in-model.mjs):
// a task is run and the screen is checked while it works and after, in light and dark and on a
// phone width. It needs a working gVisor sandbox, so it is skipped without E2E_MODEL_URL (the
// stand-in's address, as the Syntaxis server sees it) and when the instance reports no sandboxes.

test.describe("session screen", () => {
  test.skip(
    !savedState("user") || !process.env.E2E_MODEL_URL,
    "needs a signed-in user and E2E_MODEL_URL (the stand-in model server)",
  );
  test.use({ storageState: savedState("user"), actionTimeout: 20_000 });

  test.beforeEach(async ({ page }) => {
    const me = await page.request.get(BASE_URL + "/api/me");
    const banners: string[] = ((await me.json()) as { banners?: string[] }).banners ?? [];
    test.skip(
      banners.some((b) => /sandboxes are unavailable/i.test(b)),
      "no working sandbox on this instance",
    );
    // layout shifts are added up for the whole page life: a screen that jumps about adds a lot
    await page.addInitScript(() => {
      (window as unknown as { __cls: number }).__cls = 0;
      new PerformanceObserver((list) => {
        for (const e of list.getEntries() as unknown as {
          value: number;
          hadRecentInput: boolean;
        }[])
          if (!e.hadRecentInput) (window as unknown as { __cls: number }).__cls += e.value;
      }).observe({ type: "layout-shift", buffered: true });
    });
  });

  // Starting or removing a sandbox changes the machine's network interfaces, and the browser drops
  // whatever page it is loading at that moment. That one error is tried again; any other is a failure.
  async function steady(load: () => Promise<unknown>) {
    for (let left = 4; ; left--) {
      try {
        await load();
        return;
      } catch (e) {
        if (left === 0 || !String(e).includes("ERR_NETWORK_CHANGED")) throw e;
      }
    }
  }

  async function startSession(page: Page) {
    await steady(() => page.goto(BASE_URL + "/"));
    await page
      .getByRole("button", { name: /new session/i })
      .first()
      .click();
    const dialog = page.getByRole("dialog");
    // by role: the section around the list is labelled "Model" too
    await expect(dialog.getByRole("combobox", { name: "Model", exact: true })).toBeVisible();
    await dialog.getByRole("button", { name: "Create" }).click();
    await expect(page.getByLabel("Message")).toBeVisible({ timeout: 30_000 });
  }

  async function removeSession(page: Page) {
    await page.getByRole("button", { name: "Delete", exact: true }).first().click();
    await page
      .getByRole("dialog")
      .getByRole("button", { name: /delete/i })
      .click();
  }

  for (const scheme of ["light", "dark"] as const) {
    for (const size of sizes) {
      test(`a task runs and the screen stays usable (${scheme}, ${size.name})`, async ({
        page,
      }) => {
        test.setTimeout(240_000);
        await page.setViewportSize({ width: size.width, height: size.height });
        await page.emulateMedia({ colorScheme: scheme });
        const phone = size.name === "phone";
        const errors = watchErrors(page);
        await startSession(page);
        const where = `${scheme} ${size.name}`;
        await fits(page, where + " new session");
        await scan(page, where + " new session");

        // the slash menu
        const box = page.getByLabel("Message");
        await box.fill("/");
        await expect(page.getByRole("listbox", { name: "Commands" })).toBeVisible();
        await scan(page, where + " slash menu");
        await box.fill("");

        // an attachment waiting to be sent
        await page.getByLabel("Choose files to attach").setInputFiles({
          name: "notes.txt",
          mimeType: "text/plain",
          buffer: Buffer.from("a small file\n"),
        });
        await expect(page.getByLabel("Files to attach").first()).toContainText("notes.txt");
        await scan(page, where + " attachment");
        await page.getByRole("button", { name: "Remove notes.txt" }).click();

        // the task
        await box.fill("list the files and write a note");
        await page.getByRole("button", { name: "Send", exact: true }).click();

        // while the model works: both stop buttons, the status, the progress line, the meter
        await expect(page.getByRole("button", { name: "Stop" })).toHaveCount(2);
        await expect(page.getByRole("status").filter({ hasText: /\S/ }).first()).toBeVisible();
        await expect(page.getByText(/Context: \d+%/)).toBeVisible({ timeout: 30_000 });
        await fits(page, where + " working");
        await scan(page, where + " working");

        // the output panel shows the work (on a phone it is a sheet opened by a button)
        if (phone) await page.getByRole("button", { name: /Output & context/ }).click();
        await expect(page.getByRole("log", { name: "Command output" })).toContainText(
          "hello from the sandbox",
          { timeout: 90_000 },
        );
        await scan(page, where + " output");
        if (phone) await page.getByRole("button", { name: "Close panel" }).click();

        // the task list and its progress bar, which stays when the list is folded
        const bar = page.getByRole("progressbar", { name: "Task progress" });
        await expect(bar).toBeVisible({ timeout: 90_000 });
        await page.locator("details.todos > summary").click();
        await expect(bar).toBeVisible();

        // leaving the session and coming back keeps it showing the run, not a stale screen
        if ((await page.getByRole("button", { name: "Stop" }).count()) > 0) {
          await page
            .getByRole("button", { name: /settings/i })
            .first()
            .click();
          await expect(page.getByRole("navigation", { name: "Settings" })).toBeVisible();
          await page.getByRole("button", { name: "Back" }).click();
          await expect(page.getByLabel("Message")).toBeVisible();
          // the screen picks the run up again within a few seconds, not only after a reload
          await expect(async () => {
            const stops = await page.getByRole("button", { name: "Stop" }).count();
            const finished = await page.getByText(/Done\. I listed the workspace/).count();
            expect(stops > 0 || finished > 0, "the run vanished from the screen").toBe(true);
          }).toPass({ timeout: 10_000 });
        }

        // finished: a reply with a time, no stop buttons, Send ready
        await expect(page.getByText(/Done\. I listed the workspace/)).toBeVisible({
          timeout: 120_000,
        });
        await expect(page.getByRole("button", { name: "Stop" })).toHaveCount(0);
        await expect(page.getByRole("button", { name: "Send", exact: true })).toBeEnabled();
        await expect(page.locator("time.stamp").first()).toBeVisible();
        await fits(page, where + " finished");
        await scan(page, where + " finished");

        // the files view: kept current without a refresh button, with zip downloads
        await page.getByRole("tab", { name: "Files" }).click();
        const files = page.locator("div.chat-body:not([hidden])");
        await expect(files.getByText("NOTES.md").first()).toBeVisible({ timeout: 30_000 });
        await expect(files.getByRole("button", { name: /refresh/i })).toHaveCount(0);
        await expect(files.getByText(/Download workspace/)).toBeVisible();
        await fits(page, where + " files");
        await scan(page, where + " files");
        await page.getByRole("tab", { name: "Chat" }).click();

        // the side panel is resized from the keyboard (not on a phone, where it is a sheet)
        if (!phone) {
          const sep = page.getByRole("separator", { name: "Resize the side panel" });
          const before = Number(await sep.getAttribute("aria-valuenow"));
          await sep.focus();
          await page.keyboard.press("ArrowLeft");
          expect(Number(await sep.getAttribute("aria-valuenow"))).toBeGreaterThan(before);
        }

        // a reload shows the same conversation, and the page did not jump about
        await steady(() => page.reload());
        await expect(page.getByText(/Done\. I listed the workspace/)).toBeVisible({
          timeout: 30_000,
        });
        const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
        expect(cls, "layout shift while the page was open").toBeLessThan(0.25);
        expect(errors).toEqual([]);
        await removeSession(page);
      });
    }
  }

  test("the sandbox access dialog opens, names the default grade and is accessible", async ({
    page,
  }) => {
    test.setTimeout(120_000);
    await startSession(page);
    await page.getByRole("button", { name: "Sandbox", exact: true }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByText(/runs in a gVisor sandbox/)).toBeVisible();
    await scan(page, "sandbox access");
    await dialog.getByRole("button", { name: "Close" }).click();
    await removeSession(page);
  });
});
