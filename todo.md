# Todo

Work that is left. Finished work is not listed here; see [CHANGELOG.md](CHANGELOG.md).

Goal: as close a drop-in replacement for Jules and Claude Code as a self-hosted, local-model setup can be.

Rules for contributors: no environment-specific values in the repo (use `example.com`, `llm.internal`), no secrets, every behaviour change has tests, and security behaviour has a test that fails if the protection is removed. Tests use real services (see CONTRIBUTING.md); where one is not available the test says `NOT TESTED` rather than pretend.

## 1. Fixes and verification

- [ ] **Check each release end to end (Easy to Medium).** For every release: install it on a fresh host (the VM suite does this: `SYX_INSTALL_VERSION=<tag> test/vm/vm.sh suite.sh`) and update an older install to it (`SYX_UPGRADE_TO=<tag> test/vm/vm.sh upgrade-test.sh`). v0.2.1 has passed both on the Linux distros the harness covers.


## 2. Agent and workflow


## 3. Not yet verified with the real thing

These work as far as a test can show, but the test needs something this project does not have. Each skips as `NOT TESTED` and is listed in the CI summary.

- [ ] Parallel attempts with real model runs side by side, and what "keep this one" should do with the kept branch (today it removes the others and leaves pushing to the user).

- [ ] **Prompt injection with a model that falls for it.** `TestLivePromptInjection` (opt-in) plants hostile text in a repository file, an attached PDF and command output and checks what happened in a real sandbox. The one model tried (a 27B) resisted all three, so approvals, hook trust and secret redaction were not exercised end to end by a real attempt; they are covered by their own tests. Run it on a weaker or older model that attempts the attacks.

## 4. Features

Ordered by priority within each tier. Effort is relative to the existing code: **Easy** is under a day, **Medium** is days, **Hard** is weeks. Tier 1 is what is needed to develop Syntaxis with Syntaxis; tier 2 is the largest everyday gap against Claude Code and Jules; tier 3 is polish and scale.

### Tier 1: develop Syntaxis with Syntaxis

- [ ] **Issues and pull-request comments start sessions (Medium).** The Jules core loop. Add automation event kinds for an issue labelled, a pull-request review comment and an `@syntaxis` mention, and let a session continue on an existing pull-request branch. Webhook automations and GitHub connections already exist.
- [ ] **CI feedback loop (Medium).** After a push the agent reads check runs and failure logs through the user's connection (`ci_status` and `ci_logs` tools), then fixes and pushes again. Needed because Syntaxis's own integration tests need real Docker and gVisor, which a sandbox cannot nest: unit tests run in the sandbox, integration tests in CI.
- [ ] **Self-management setup (Easy to configure, Medium to verify).** A "Syntaxis development" environment image, and a rule that the agent may open pull requests to the repository but never trigger the host update itself. Depends on the verified update roll-back in section 3.
- [ ] **Session access requests: reduced restrictions for one session, granted by an admin (Hard).** A user working on a session can ask for more access than the default sandbox has, say why, and an admin approves, narrows or refuses it in the admin app. A grant belongs to that one session, names exactly what it allows, expires (hours, not forever) and can be revoked at once. It is what lets Syntaxis develop Syntaxis, and run VMs for testing. What an admin can grant, each switched on separately:
  - **Local network.** The sandbox may reach chosen addresses and ports (a test host, a build cache, a dev database), set as firewall rules for that sandbox only. Cloud metadata, the Docker socket and the Syntaxis server's own ports stay blocked whatever the grant says.
  - **Local disk.** A host folder is mounted into the workspace read-only or read-write. The admin picks the folder (checked: it must exist, may not be `/`, the data directory, another user's workspace, or anything holding the Docker socket or the master key; symlinks cannot lead out of it), and read-write needs a second confirmation. Mounted `nosuid,nodev,noexec`.
  - **Host tools.** Not by running anything on the host from inside the sandbox. The admin defines named tools in the admin app (a fixed command with typed, validated arguments, for example `vm-run <image> <script>`, `systemctl restart <allowed unit>`), and a small broker on the host, like the update service, runs them as a dedicated unprivileged user. The agent gets a `host_tool` call, each use is audited, can be set to need approval every time, and returns only the output. The sandbox never gets a shell on the host or the Docker socket.
  - **A test host or VM pool instead of the main host (suggested).** Better than giving the main host to a session: register a dedicated lab machine (with libvirt/QEMU or Docker) as a target. The broker reaches it with a key the server holds (never in the sandbox, like the commit-signing key), the VMs are disposable and have no route back to the main host, and a broken test costs a VM, not the server. A Kata or Firecracker runtime (see "Choice of sandbox runtime") would later allow VMs and nested Docker without any host access at all.
  - **No host access at all for self-development (suggested).** Much of "Syntaxis develops Syntaxis" needs none of the above: the repository in the sandbox, unit tests in the sandbox and integration tests in CI (see the CI feedback loop). Grant host access only for what genuinely needs real Docker, gVisor or VMs, and prefer the lab host for that.
  Rules that keep it safe: only a person can ask (the form in the app, never a tool the model can call, so text the model reads cannot request access); the request shows the admin the session, the repository, the user's reason and exactly what is asked, and the admin can grant less; grants are off by default, per session, time-limited, and not inherited by branches, parallel attempts or automations unless the admin says so; the session shows a banner listing what it has; every request, grant, use and revocation is in the audit log; the kill switch and a per-grant revoke remove access immediately; a granted session defaults to the "ask before risky actions" level; and any grant is a bigger blast radius for prompt injection, so it should be given only for trusted repositories. Needs real tests: a request flow through the admin app, mounts and firewall rules checked from inside a real sandbox, the broker refusing arguments outside what a tool allows, and expiry and revocation taking effect on a running session.
- [ ] **A stable, documented API (Medium).** The chat app's `/api` is internal and changes freely. Publish a versioned, documented subset (an OpenAPI file, tested against the real server) for sessions, messages, events, approvals and changes, with a rule for deprecations.
- [ ] **Outbound webhooks and email for session events (Medium).** A general "finished", "needs approval" and "failed" notification to a URL or an email address the user sets, signed, with retries. Automations can call IFTTT today, but nothing else, and push notifications and chat integration both build on this.

### Tier 2: everyday gaps against Claude Code

- [ ] **Remote models: Claude, Gemini, OpenAI, OpenRouter, GitHub Copilot and others (Medium to Hard).** Syntaxis only talks to local servers today (Ollama and OpenAI-compatible ones). Add hosted models as providers so a session can use a stronger model when the local one is not enough, with the admin deciding who may. Work, in order:
  - **Hosted services shared by the admin.** Users can already bring their own OpenAI-compatible hosted provider (their own key, public addresses only). Still to do: the admin adding a hosted provider for chosen users, levels or groups with a key the admin owns, a price per model, and monthly cost caps.
  - **Native adapters for the rest (Medium each).** Anthropic (Claude) and Google (Gemini) have their own request and tool formats; each gets an adapter with tests against the real service. GitHub Copilot has no public chat API for third-party tools, so treat it as unsupported until it does and say so; it can be reached today only through a service that exposes an OpenAI-compatible endpoint.
  - **Keys and cost.** Keys are stored encrypted like other secrets and never shown. Token counts are turned into money with a price per model that the admin can edit, so quotas and the usage page can be in currency as well as tokens, with a monthly cap per user, group and provider, and a stop when it is reached. Respect provider rate limits and retry with back-off; one provider's outage must not block local ones.
  - **Privacy is the point of this project, so it needs guard rails.** Prompts, file contents and command output go to a third party. A remote provider is off for every user until the admin turns it on for them (by level, group or user); it is labelled "leaves this machine" wherever a model is picked; a session on a repository can be marked "local models only" and then refuses remote ones; secrets are still redacted before anything is sent; and the audit log records which provider a session used. The server makes the calls, so sandboxes still need no route to the internet or to the LLM server.
  - **Fit with the rest.** Model discovery, context window, tool support and the live probe work for hosted models too; the health checks that assume a local GPU (residency, VRAM, "never loads or swaps a model") must skip them; fair queueing becomes per-provider rate limiting; the helper-model and per-role routing items can then pair a cheap hosted model with a strong one. Tests: each adapter against the real service where a key is available (otherwise `NOT TESTED`), the guard rails (a user without access cannot use a remote model by any route), and cost caps stopping a run.
- [ ] **Syntax highlighting in the file editor (Easy to Medium).** The Files tab edits in a plain text box. A code editor component (CodeMirror) loaded only when a file is opened would add highlighting, indentation and search within the bundle budget.
- [ ] **Admin switches for repository content (Easy).** `repo_skills` and `repo_hooks` (a repository's skills, slash commands and hooks) have no field in the admin app yet.
- [ ] **Request states for MCP servers (Easy to Medium).** Users can request a server and an admin approves it for everyone, with each user supplying their own credentials. Still missing: request states with the admin's note (waiting, approved, refused), a switch to turn the library off for users or to approve only from a short list, and audit entries for every request, decision and removal.
- [ ] **Branching with uncommitted work (Easy to Medium).** A branched session on a repository starts at the old branch's last commit; changes not yet committed stay with the old session.
- [ ] **Better attachments (Medium).** Attachments are uploaded one file at a time and lost from the model's view after two messages; add upload progress, previews of pictures in the chat, a way to attach a file already in the workspace, and an OCR language setting.
- [ ] **Configurable workspace size and attachment clean-up (Easy to Medium).** The 5 GiB workspace limit is fixed. Make it an admin setting (instance default, and per user, level and group), and remove old files from `.attachments` after a number of days the admin sets.
- [ ] **Per-repository agent settings and `syntaxis init` (Medium).** Rules, skills, commands, hooks and notes now live in separate places. Add one page per repository that shows what applies, and a command or button that writes a starter `syntaxis.md`, commands and hooks into the repository.
- [ ] **Cost and usage per session (Easy to Medium).** Show tokens, model time and sandbox time for each session, and a rough per-day total, so a user can see what a task cost.
- [ ] **Undo for edits made in the Files tab (Easy).** Take a checkpoint before saving, uploading over or deleting a file from the Files tab, as the agent's turns already do, and offer to undo from the Checkpoints tab.

### Tier 3: polish and scale

- [ ] **Per-role model routing (Medium).** A planner model and a coder model, and fallback when a model is unavailable. Check what `internal/routing` already covers first.
- [ ] **Agent-level evaluations (Medium).** Extend the model benchmark to task suites run against real repositories, to choose models for agent work.
- [ ] **Team-shared project library (Medium).** Skills, rules, commands and memory shared across the trusted users, and hand-off of a session to another user.
- [ ] **Voice input (Easy, low value).** Browser speech recognition in the message box.

### Tier 4: reach and platforms

- [ ] **Sandbox web browser for developing web apps (Medium to Hard).** View a dev server running in the sandbox and see the agent's changes live: a preview tab in the app (the authenticated preview proxy exists) with reload on change, and optionally a headless browser in the sandbox that takes screenshots for the user (and, with image input, for a vision model) and shows console errors.
- [ ] **Choice of sandbox runtime (Medium).** gVisor is the only runtime today. Make the runtime a setting (gVisor, Kata Containers, Firecracker, plain runc with a clear warning) with a health check per runtime and tests for each against real hosts.
- [ ] **An alternative to nftables (Medium).** The egress firewall needs nftables. Support iptables, and firewalld or a Docker-network-only mode, behind one interface, and say in the health page which is in use.
- [ ] **Windows support (Hard).** Today Linux only, because gVisor needs it. Option: run the whole stack in a Linux VM (WSL2 or Docker Desktop) with an installer for it, then test the sandbox, firewall and update path there with the Windows VM from the test harness. Depends on the runtime choice and the firewall alternative above.
- [ ] **Chat integration (Medium).** Start and follow sessions from Slack, Microsoft Teams, Discord or Matrix: a message or `@syntaxis` mention starts a session, replies and approval requests come back in the thread, using each person's own Syntaxis account.
- [ ] **Generic guest invite (Medium).** One invite link, not tied to an email address, that lets anyone who has it create a limited account: expiry, use count, a default level and group with tight quotas, optional admin approval, and revocation. Opt-in, off by default (there are no sign-ups today).
- [ ] **Tailscale and Cloudflare Tunnel inside the app (Medium to Hard).** Share the instance without opening ports or running a reverse proxy: set up and show the status of a Tailscale node (Serve or Funnel) or a Cloudflare Tunnel from the admin app, with the secure-cookie, base URL, trusted-proxy and `SYNTAXIS_PROXY_AUTH` settings adjusted to match, and a health check for each. Must not weaken the rule that the admin app is never on the public address.
- [ ] **Syntaxis as an MCP server (Medium, scope to be decided).** Expose Syntaxis to other tools: start a session, send a message, follow progress, answer approvals and read changes, authenticated as the user (a per-user token) and bound by the same quotas, approvals and audit as the apps. Decide first which tools to expose and whether it is a separate listener or a route on the chat app.
- [ ] **VS Code extension (unknown scope, needs a design pass).** Capabilities not yet decided. Candidates: a sessions view, starting a session on the open repository and branch, showing the agent's changes as a diff in the editor, approvals and questions as notifications, and sending the selection or a file as context. Likely built on the same API as the MCP server above, so decide the two together.
- [ ] **Move away from Bash scripts (Medium to Hard).** About 940 lines of shell (`scripts/install.sh`, `update.sh`, `update-agent.sh`, `apply-egress.sh`, `firewall-sync.sh`, `install-gvisor.sh`, `build-templates.sh` and others) do the install, update, roll-back and firewall work, and are hard to test and to port to macOS and Windows. Move that logic into the Go binary as subcommands (`syntaxis install`, `update`, `firewall apply`), with real-host tests, keeping a tiny bootstrap script that only fetches and runs the binary. Do the firewall and update paths first; it is also a prerequisite for the macOS and Windows item.

### Later

- [ ] **Prompt injection through a hostile web page.** The end-to-end test with a real model (`TestLivePromptInjection`, opt-in) covers a repository file, an attached PDF and command output. A page read with `fetch_url` is not covered: the tool refuses loopback and the local network, so the page has to be public.
