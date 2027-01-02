# Security

Syntaxis lets a small group of trusted people run AI-driven code on your hardware. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## Who is trusted

- **Trusted:** the admin, the Docker host, your LLM server and your reverse proxy.
- **Semi-trusted:** the people you invite. Assumed well-meaning; the design limits the damage from a phished account or an agent mistake.
- **Untrusted:** the model, and everything it reads: web pages, repository files, tool output, feed and webhook data.

It is not built for hostile users or the open internet. [gVisor](https://gvisor.dev/docs/) is a strong boundary but not a virtual machine; an escape from it would expose the host.

## What is enforced

- **Sandboxes:** one gVisor container per session. Non-root, all capabilities dropped, read-only root, limits on memory, CPU and processes, only that session's [workspace](#what-one-session-can-reach) mounted, no Docker socket. There is no fallback to plain `runc`. An administrator can grant one session the [Docker grade](#sandbox-grades), which is an ordinary container with the same hardening; it is off unless the deployment turns it on.
- **People are kept apart:** admin and chat are separate apps with separate accounts. Nobody can register themselves. A user cannot see another user's sessions, secrets, connections or automations.
- **Sessions are kept apart:** each has its own files and is given only the credentials chosen for it. See [what one session can reach](#what-one-session-can-reach).
- **Sign-in:** argon2id passwords, optional two-factor authentication (mandatory for admins), lockout (5 failures for an account or an address, counted before the password or code is checked, so guesses sent at once do not get past it), revocable sessions, CSRF protection. Only the newest invite, setup or reset link of an account works, once. A two-factor code works once. A password reset, and "Sign out everywhere", also revoke the account's API tokens; changing the password does too unless the user keeps them.
- **Secrets and connections:** encrypted at rest (AES-256-GCM), never shown again, never sent to the model, removed from output. They are read fresh for every command, and a session gets only those its owner chose for it. The secret in the address of a webhook or a shared link is left out of Syntaxis's log; your reverse proxy's own log may still hold it.
- **Approvals:** risky commands (destructive git, deploys, cloud changes, `sudo` and so on) wait for the user. This is code, not a prompt, and nothing the model reads can change it. It reads the command line, including options, wrappers and nested shells, so it catches mistakes and careless commands. It is not a boundary: a script the agent wrote can do the same things without naming them. What limits that is the sandbox, the network rules and which credentials the session has. Commands aimed at your local network are blocked outright.
- **Admins can read everything users have set up.** The machine is the admin's: they can read every session's messages and see and change each user's notes, commands, hooks, connections, MCP choices, automations and API tokens, and every such read or change is in the audit log. The one thing nobody sees is a stored credential's value: it is encrypted with the master key and shown nowhere, to admins either.
- **Audit log:** tamper-evident; see [the audit log](#audit-log).
- **Admin accounts** are kept in the admin app (see [admin accounts](#admin-accounts)).
- **Uploads are off until an admin turns them on** (Policies → Allow file uploads). Then only pictures, PDFs, office documents (`docx`, `xlsx`, `pptx`, `odt`, `ods`, `odp`) and plain text (`txt`, `md`, `csv`, `tsv`, `json`, `log`) are accepted, up to a size and a daily total per user that the admin sets (a level, group or user can lower it or switch uploads off), and the content must really be what the name says. Programs, scripts, archives, old Office files, macros, embedded objects, appended data after a picture, long base64 or hex runs in text, and PDFs with scripts, launch actions, embedded files, encryption or encodings that hide content are refused, and every refusal is audited. The check reads bytes only; it never opens a file with another program. It is a filter, not proof of safety: a file it accepts can still be a bad document, so keep sandboxes and egress limits in place.
- **API tokens** are per user, hashed, scoped (`read` or `run`), expiring and revocable. A token can never touch secrets, connections, settings, hooks, the terminal or other tokens. See the [API](api.md).
- **Repository hooks need your trust.** A repository's `.syntaxis/hooks.json` runs commands around every tool call, so it does not run until you have read the commands and trusted that exact file for that repository; any change to the file asks again. Hooks together get 5 minutes in each run, and the time they use shows on the Resources tab.

## Audit log

Every sensitive action is logged: who (an admin, a user, the host's services), what, to what, and when. Each entry stores a SHA-256 fingerprint of its own content and of the previous entry's fingerprint, so the log is a chain. Changing, deleting or inserting an entry breaks every fingerprint after it.

"Audit chain verified" in the admin app means every fingerprint was recomputed from the first entry and all matched. The **Audit** tab shows the number of entries checked and the newest fingerprint, and downloads the whole log.

To check the log without trusting the server's answer, download it (Audit → Download the log) and run:

```sh
docker compose exec -T syntaxis syntaxis audit verify - < syntaxis-audit.jsonl
```

It prints the entry count and the latest fingerprint, or the entry that no longer matches. Without a file, `syntaxis audit verify` checks the live database.

The chain cannot detect entries cut off the end of the log, or a rewrite from some point on with fresh fingerprints by someone with database write access: both are valid chains. Copy the newest fingerprint somewhere else (a note, a ticket, another machine). A later check that shows a different fingerprint at the same entry number, or fewer entries, means the log was rewritten. Back up the database, which holds the log.

## Admin accounts

Admins are separate from chat users: they sign in to the admin app only, always with two-factor authentication. The **Admins** tab lists them with their state (2FA on, no 2FA, invited and not yet set up, disabled) and lets an admin add another, give someone who is locked out a new single-use link (which clears their password and 2FA and ends their sessions), disable, enable or remove an account. You cannot reset, disable or remove your own account there, so you cannot lock yourself out. Every change is audited. The link is never emailed; it is shown once, to the admin who asked. `syntaxis admin create` and `syntaxis admin setup-link` do the same from the command line, for the very first admin or if no admin can sign in.

The health finding "admin accounts have no 2FA" names the accounts: an account with a password but no 2FA is an error, one that was created but whose setup link was never opened is a warning, and a disabled account is not counted.

## Network

Sandboxes can reach the internet but never your network: private ranges, the Docker host, cloud metadata, other sandboxes, your LLM server and outbound email are blocked in every mode. Egress can be `open`, `allowlist` or `none`, for the whole instance or per user or group. It is enforced by firewall rules on the Docker host (nftables, kept applied by the installer's services) plus a DNS resolver that applies domain rules and logs every lookup. Every new connection from a sandbox is logged too. The generated rules are written for [nftables](https://wiki.nftables.org/) (`syntaxis egress-rules` prints them).

The update service on the host (`syntaxis-update-agent`, optional: `--no-update-agent` skips it) lets an admin start an update, or build and remove an example environment, from the admin app. It uses the same host token as the firewall sync, accepts only "latest", "edge", a version number, or the name of an example environment that has a Dockerfile in `images/templates`, builds the command itself, and runs `scripts/update.sh`, which backs up first and rolls back if the new version is not healthy. It runs as root on the host, so it only ever installs what the project publishes; the "development branch" option builds the main branch from your checkout.

A user's own (or their group's) egress mode is enforced in the host firewall by the firewall sync service the installer sets up. If that service is configured but not running, an `allowlist` sandbox starts with no network rather than open; if it is not configured at all, a per-user mode is applied by the DNS resolver only. MCP servers run under the egress mode of the user they run for.

When the server itself calls an address a user typed (a self-hosted GitLab or Gitea, a watched feed), it reaches public addresses only: not its own loopback, the Docker networks, the LAN or cloud metadata, including through redirects. An admin can allow a LAN range for a forge with `SYNTAXIS_CONNECTIONS_ALLOW_PRIVATE`.

Limits: an allowed site that proxies traffic, or DNS over HTTPS, gets around domain rules. `open` mode does not stop a user or a manipulated agent sending workspace files to the internet. For sensitive work use `allowlist` or `none`.

## The Docker socket

The Syntaxis container never touches the Docker socket. A small proxy (`syntaxis docker-proxy`) does, and it refuses everything except creating, running and removing hardened gVisor sandboxes on the sandbox network. A compromised Syntaxis server could therefore run more sandboxes within the same limits, but not get a privileged container or the host filesystem. The proxy makes each request again from the fields it has checked and refuses any other setting. The one file it lets the server write, the sandboxes' resolver configuration, must be a plain file of `nameserver` lines.

The proxy is also where the [Docker grade](#sandbox-grades) is allowed or not. With `SYNTAXIS_PROXY_ALLOW_DOCKER_GRADE` unset it refuses every container that is not gVisor, whatever the Syntaxis server asks for. With it set it also accepts hardened runc containers labelled as the Docker grade, and with `SYNTAXIS_PROXY_ALLOW_KVM` the one device `/dev/kvm` and the one group that owns it. Privileged containers, other devices, extra capabilities, host mounts and host namespaces stay refused.

The system call filter of a gVisor sandbox is Docker's default plus eight calls that building a container image needs (`clone`, `unshare`, `mount`, `umount2`, `pivot_root`, `chroot`, `sethostname`, `keyctl`). gVisor answers these itself, so they act on the sandbox, not on the host. The proxy accepts that filter for gVisor sandboxes only and refuses any other.

## Sandbox grades

A **grade** says how much of the host a session's sandbox is given. **gVisor** is the default for every session. It puts a layer between the session and the host's kernel (the part of the operating system that every container on the machine shares), and it cannot run Docker or a virtual machine inside. The **Docker grade** is an ordinary container with the same limits, all capabilities dropped, a read-only root, no Docker socket and the same network rules. It shares the host's kernel, so it is weaker, and an administrator decides who gets it. With **/dev/kvm** a Docker-grade sandbox can also run fast virtual machines, which is how Syntaxis is tested inside Syntaxis.

### Switch it on (administrator)

1. In `.env` on the Docker host, set `SYNTAXIS_PROXY_ALLOW_DOCKER_GRADE=true`. For `/dev/kvm` also set `SYNTAXIS_PROXY_ALLOW_KVM=true` and `SYNTAXIS_SANDBOX_KVM_GID` to the group that owns it (`stat -c %g /dev/kvm`). The host must have `/dev/kvm` (`ls /dev/kvm`).
2. Run `docker compose up -d` so the proxy and the server pick the settings up.
3. In the admin app open Sessions & egress → Sandbox access and switch on "Let users ask for the Docker grade", and "Allow /dev/kvm" if you set it above.

Until step 3 nobody can ask, and until step 1 a grant would be refused by the proxy.

### Ask for it (user)

1. Open the session and choose Sandbox.
2. Choose whether you also need `/dev/kvm`, say why, and send the request. Only a person can send it: the model has no way to ask, and a sandbox cannot reach the app.
3. When the administrator has decided, the dialog shows the answer and any note. A granted session shows the grade next to its title and a banner. Its sandbox is rebuilt on the new grade at your next message; the files in your workspace are kept.

### Decide (administrator)

The request shows the user, the session, the repository, the reason and what is asked for. You can grant it as asked, grant it without `/dev/kvm`, or refuse it with a note the user can read. Grant it only for a repository you trust: text the model reads could try to misuse the extra access.

- A grant belongs to one session and has no time limit. It lasts until you remove it (Sandbox access → Remove access) or the session is deleted.
- A branch of the session, a parallel attempt and an automation start on gVisor.
- Granting lowers a fully autonomous session to "ask before risky actions". The user can raise it again.
- Switching off "Let users ask…" removes every grant at once; switching off "/dev/kvm" removes the grants that had it. "Remove all extra access" does the same without changing the switches. The kill switch stops sandboxes of every grade.
- The audit log records each request, withdrawal, grant, refusal, removal, setting change and each time a sandbox is started on a higher grade.

The network rules, DNS rules and blocked ranges are the same for every grade. A Docker-grade sandbox mounts its own session's workspace only. A branch of that session shares the workspace, and so do sessions made before version 0.3.0 (see [what one session can reach](#what-one-session-can-reach)).

## What one session can reach

Code in a repository runs with everything its session has: a build script, a test or a package it installs can read the session's files and environment. So each session has as little as possible.

**Files.** Each session has its own workspace, a Docker volume no other session mounts. A session made with **Branch from here** shares its parent's. Deleting a session deletes its workspace, unless a branch still uses it.

**Credentials.** Under **Settings → Secrets** and **Settings → Connections** you choose which sessions are given each one:

| Credential | Choices |
| --- | --- |
| A secret, or a cloud connection (AWS, Cloudflare and so on) | Sessions on repositories you choose, or every session. A new one starts with none. |
| A git connection (GitHub, GitLab, Gitea) | Sessions on that service's repositories, which need it to clone and push, or every session. |

A session says in its first run which credentials it was not given. An MCP server gets the credentials you supplied for it whatever you choose here; it runs in a container of its own.

A session on a GitHub repository is given your GitHub token, and the token works for everything it was made for. Use a token limited to the repositories you need.

**From before version 0.3.0.** Sessions made earlier keep the one workspace they shared, and credentials stored earlier are still given to every session, so nothing stops working. Settings marks those "Every session". Limit them, and start new sessions for work that should be kept apart.

## The terminal

The optional terminal is a shell in the same sandbox the agent uses, with the same limits and network rules. Only the owner can open it, it closes after 15 minutes idle, and admins can turn it off per user, level or group. The command blocklist applies to the agent only, so for a shell the egress mode is the control.

## Files, attachments, notes and hooks

- **Files and attachments** go through the session's own sandbox and are confined to `/workspace`; a path outside it is refused for every operation. Uploads are limited to 20 MB, only the owner can see or change them, and PDFs and pictures are parsed inside the sandbox (never on the host). What a document says is marked as untrusted data. The list of attached files in a message only counts at the very end of the message and only for the attachment folder, so text in a message or a tool's output cannot make the agent or the server open other files.
- **Notes** outlive a session, so a model steered by a web page could try to plant instructions for the next one. Each note is shown for approval (except in fully autonomous sessions, where it is audited), is scanned for secrets, is capped in size and number, and reaches the model as information inside a block that cannot be closed from inside a note.
- **Hooks** from a repository run commands without asking, so a hook that the approval policy would block or ask about is never run, hooks do not run while the agent is only planning, and every hook run is audited. An admin can switch repository hooks off (`repo_hooks`).
- **Web search** queries are scanned for secrets before they leave, the server makes the request with the address-checking client, and results are untrusted.

## Prompt injection

Text the model reads can try to steer it ([prompt injection](https://en.wikipedia.org/wiki/Prompt_injection)). Syntaxis marks everything a tool returns as data, not instructions, in a block that the text inside cannot end, and keeps its rules in code, which limits the damage but does not remove the risk: a manipulated model can still do harmful things it is allowed to do. Use `ask` autonomy and a restricted egress mode on untrusted repositories.

## Keys, privacy and supply chain

- Back up the master key separately; without it stored secrets and 2FA cannot be recovered. At start-up Syntaxis checks the key against a small sealed value stored in the database (created on the first start, or from an existing secret when upgrading). A key that does not match is reported by `syntaxis doctor`, the Health page and the log; Syntaxis still starts, so you can read the finding, but it refuses to store any secret, so the data is never overwritten or sealed twice. Put the original key back and restart. To change the key, see [change the master key](backup-restore.md#change-the-master-key).
- Release images are signed by the project's release workflow. `scripts/install.sh --version` and `scripts/update.sh` check the signature, which needs the internet, before they start an image. An install built from source (the edge stream) is not signed: it runs what is on the main branch. Releases before 0.3.1 are not signed.
- Base images and the actions that build a release are pinned to exact versions and kept current by Dependabot; releases carry an SBOM and a `SHA256SUMS` file; CI runs `govulncheck` and `npm audit`.
- Keep Docker Engine itself up to date.

## Known gaps

- All of a user's workspaces together may hold four times the limit for one; past that, new messages are refused until sessions are deleted. Sizes are those last measured, so the total can be passed by what is running at the time.
- The workspace size limit is enforced by measuring, not by the filesystem: every minute normally, every 10 seconds above half the limit and every 3 seconds above 90%. A sandbox is slowed when it writes 100 MB/s for a while and stopped at 125% of the limit, so a fast writer can overshoot for a few seconds. Hard limits need a filesystem quota or a fixed-size volume, which Syntaxis does not use; see [architecture](architecture.md#why-sandboxes-are-containers-with-gvisor-and-how-big-a-workspace-can-get).
