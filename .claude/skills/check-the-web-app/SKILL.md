---
name: check-the-web-app
description: Use when changing the React/TypeScript frontend, or when asked to run the browser, accessibility or Lighthouse checks locally.
---

# Checking the web app

The UI is built with Node (build time only) and embedded in the Go binary. Node 22 or newer is needed.

```sh
cd web
npm ci
npm run typecheck && npm run lint && npm run format:check && npm test
npm run build            # writes internal/webui/dist, which go build embeds
npm run budget           # first-load and total bundle size limits
```

Heavy parts (diff viewer, Markdown, terminal) are loaded only when needed; keep them out of the first-load bundle.

## Browser checks against a running instance

`npm run e2e` (Playwright flows and axe accessibility, light and dark) and `npm run lighthouse` (accessibility, best practices, SEO, performance) need a running instance. CI runs them against the one the installer creates. Locally:

```sh
go build -o /tmp/syx ./cmd/syntaxis
DOCKER_HOST=tcp://127.0.0.1:1 SYNTAXIS_MASTER_KEY=$(/tmp/syx keygen) SYNTAXIS_DATA_DIR=$(mktemp -d) \
  SYNTAXIS_LISTEN=127.0.0.1:28080 SYNTAXIS_ADMIN_LISTEN=127.0.0.1:28081 /tmp/syx serve &
cd web && npx playwright install chromium
# the screen tests sign in: give the admin password of a bootstrap admin (SYNTAXIS_BOOTSTRAP_ADMIN_EMAIL=admin@example.com
# and SYNTAXIS_BOOTSTRAP_ADMIN_PASSWORD when starting the server) or the installer's setup token (E2E_SETUP_TOKEN)
E2E_ADMIN_PASSWORD='the bootstrap password' BASE_URL=http://127.0.0.1:28080 ADMIN_URL=http://127.0.0.1:28081 npm run e2e
CHROME_PATH=$(node -e "console.log(require('@playwright/test').chromium.executablePath())") BASE_URL=http://127.0.0.1:28080/ npm run lighthouse
```

The unreachable `DOCKER_HOST` matters on a machine that already runs Syntaxis: a second server would otherwise tidy away the first one's sandboxes.

Serious or critical accessibility problems fail the build. Interactive controls need names, form fields labels, and colours must pass contrast in both themes.

## The session screen

The session screen needs a model and a working gVisor sandbox, so `web/e2e/session.spec.ts` runs only with `E2E_MODEL_URL`, the address of the stand-in model server (`node e2e/stand-in-model.mjs`) as the Syntaxis server sees it. CI runs it in the install job. On a development machine run it in a VM, never against the machine's own Docker: `test/vm/vm.sh browser-test.sh` (see `test/vm/README.md`).

## Checklist for a new or changed screen

Add the screen to a Playwright spec (`web/e2e/screens.spec.ts`, or `session.spec.ts` for the session screen) so axe scans it, in light and dark and at desktop (1280) and phone (390) widths, then check by hand:

1. **Contrast.** Text and controls pass in both themes; state is never shown by colour alone.
2. **Focus order.** Tab goes through the screen in reading order; a dialog takes focus when it opens, keeps it inside, and returns it when it closes.
3. **Labels.** Every control has a visible label or an `aria-label`; icon buttons have a name; a table or log region that scrolls can be focused (`tabIndex={0}`) and has a name.
4. **Keyboard.** Everything works without a mouse: buttons and links by Enter or Space, menus and lists by the arrow keys, a drag handle by the arrow keys, Escape closes a dialog or menu.
5. **Screen-reader text.** A status that changes (progress, a finished run, an error) is in a `role="status"` or `aria-live` region; decorative marks are `aria-hidden`; a mark that carries meaning has text for screen readers (`sr-only`).
6. **Width.** The page is never wider than the window; a wide table scrolls inside its own box.
7. **Live behaviour.** While something runs, the screen shows progress; leaving the screen and coming back, or reloading, shows the same state; the layout does not jump.
