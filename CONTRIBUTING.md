# Contributing

Contributions are licensed under the project licence (GPL-2.0-or-later).

## Ground rules

- Single branch: `main`. Small conventional commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`). External contributors use pull requests.
- **No environment-specific values** anywhere: nothing private to your own setup (real hostnames, IPs, paths or accounts) in code, docs or defaults, and every email address is on `example.com`, never a real domain. Model names and hardware names are fine. Use `example.com`, `llm.internal`, and label illustrative numbers as illustrative.
- **Never commit secrets.** `.env` is git-ignored; use `.env.example`.
- Every behaviour change comes with tests. Security-relevant behaviour (isolation, auth, egress, redaction, approvals) must have a test that fails if the protection is removed.

## Development

```sh
# backend (Go 1.26 or later)
go test -race ./...
go vet ./...
gofmt -l .
golangci-lint run ./...

# frontend (Node 22 or later)
cd web && npm ci && npm test && npm run lint && npm run typecheck && npm run build
```

`npm run build` writes the UI into `internal/webui/dist`, which `go build` embeds. Without it the Go build succeeds with an empty UI.

## Tests use the real thing

Tests use no fakes for GitHub, model servers, mail servers or the container engine. They run against real Docker and gVisor, a real Gitea and SMTP server in containers, the public internet, and a real local model for the agent.

If something real is unavailable, the test skips with `NOT TESTED: <reason>`; it never passes on a stand-in. `scripts/not-tested.sh results.json` lists those from a `go test -json` run, and CI prints the list on each run.

- Needs Docker and gVisor (`runsc`) and the sandbox image (`docker build -t syntaxis-sandbox:latest images/sandbox`): skips without them. The OCR tests also need an image that has poppler and Tesseract (the current Dockerfile does); to test a freshly built image without replacing the one a running instance uses, build it under another tag and set `SYNTAXIS_TEST_SANDBOX_IMAGE`.
- Tests never use someone's account, token or key. They check wrong credentials against the real service, use a local service in a container, or create random users for the run.
- Web search: set `SYNTAXIS_TEST_SEARXNG_URL` to a SearXNG server with the json format enabled, or the live test skips.
- Needs a model: set `SYNTAXIS_LIVE=1` and point `SYNTAXIS_TEST_ENV` at a file with `OLLAMA_URL`, `OLLAMA_KIND` and `MODEL_TINY`, `MODEL_SMALL`, `MODEL_MAIN` (default `~/.config/syntaxis-test/env`, outside the repository). Model tests ask for simple checkable results and assert on what happened in the sandbox.

Tests that start sandboxes use user ids far above any real user's and clean up after themselves. Whole-host operations (the reaper, the kill switch) are scoped to the test's own containers, so a Syntaxis running on the same Docker host is not affected.

The web checks: `npm run e2e` (Playwright flows, every admin and settings screen signed in, and the session screen with a real sandbox and a stand-in model, with axe accessibility on desktop and phone widths; the session specs run only with `E2E_MODEL_URL`, see `.claude/skills/check-the-web-app/SKILL.md`) and `npm run lighthouse` need a running instance (CI runs them against the one the installer creates; see `web/playwright.config.ts`); `npm run budget` checks the built bundle sizes.

## Skills for contributors

`.claude/skills/` has short how-to guides in plain Markdown for recurring jobs: writing real-service tests, adding a connection, changing the database, shipping a feature, checking the web app, fixing CI.

## Adding a provider adapter / agent adapter

Implement `provider.Provider` (read-only toward the server) or `agent.AgentAdapter`. Test it against a real server, skipping with `NOT TESTED` where none is available, and document trade-offs in `docs/`.

## Releases and versions

Versions follow semver and are tags of the form `vMAJOR.MINOR.PATCH` on `main`. Pushing a tag runs the release workflow, which publishes the images, builds the binaries and creates the GitHub release, using the version's section of [CHANGELOG.md](CHANGELOG.md) as the notes. The version, commit and build date are compiled in (`internal/buildinfo`) and shown by `syntaxis version`, `/api/version` and the apps themselves. Add user-visible changes to the `Unreleased` section of the changelog as you make them, and move them under the new version when tagging.
