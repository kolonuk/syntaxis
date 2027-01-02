# Troubleshooting

The admin **Health** page and `docker compose exec syntaxis syntaxis doctor` check most of this and say how to fix what they find.

## Context windows

A server often runs a model with a smaller context window than advertised. Ollama silently drops the oldest text beyond its limit, so the agent forgets the task. Agent work needs about 16k tokens or more.

Set the window on the server: for Ollama see its [FAQ on context length](https://docs.ollama.com/faq); for llama.cpp use `--ctx-size` (shared across `--parallel` slots). If the server cannot report its real window, set a **context override** on the model in the admin app.

## Concurrency

A GPU serves only so many requests at once (Ollama's `OLLAMA_NUM_PARALLEL`, llama.cpp's `--parallel`). Set each provider's **concurrency** in Syntaxis to that number; Syntaxis queues the rest. If it is set too high, requests wait inside the server and time out.

## Weak tool calling

Some local models call tools badly. Syntaxis recovers what it can and stops loops. Use the `ask` autonomy level with a new model, and compare models with the benchmark: start it with **Benchmark** in Models & tools → Providers & models, then follow it on the **Benchmarks** tab, which shows it running (a run takes several minutes), then the result, or why it did not run. The **Probe** button asks the model for a tool call and checks that the reply streams; the result decides whether agent mode is offered and shows as a label next to the model name ("calls tools", "does not call tools"). Syntaxis never loads or swaps a model by itself, so do not configure the LLM server to unload models between requests.

## Reverse proxy and HTTPS

The installer's `--https <domain>` option sets up [Caddy](https://caddyserver.com/) with automatic certificates. If you use your own proxy: turn off response buffering and compression for the LLM route (replies would arrive in one lump; **Probe** in the admin app shows when that happens), allow long timeouts (agent runs are long), set `SYNTAXIS_PROXY_TRUSTED` to the address of every proxy between your users and Syntaxis (without it everyone seems to come from the proxy, and five wrong passwords lock everyone out for 15 minutes), and do not loosen the Content-Security-Policy. Installing the app on a phone and offline support need HTTPS.

## Email

Password resets need working SMTP (invites do not: the admin app shows the invite link to copy; without SMTP the links also appear in `docker compose logs syntaxis`). Set up SPF, DKIM and DMARC for the sender domain or they land in spam. Two-factor codes need an accurate clock, so keep NTP running.

## gVisor

[gVisor](https://gvisor.dev/docs/user_guide/compatibility/) does not support every Linux feature, and file and network I/O is slower than a normal container, so big builds take longer. There is no GPU access and no nested virtualisation. Docker's built-in DNS does not work under gVisor, so Syntaxis runs its own resolver for sandboxes; if lookups fail, check the Health page.

## Resource limits

Sandboxes have fixed CPU, memory and process limits. On top of that Syntaxis watches each one: a sandbox that stays near its CPU limit for about two minutes is slowed down, after five paused, and a second overload stops it, while short bursts such as a build are fine. CPU time actually used is counted per user against a daily allowance (`SYNTAXIS_CPU_MINUTES_DAILY`). The **Resources** tab shows the numbers. Each session's workspace has a size limit (5 GiB); over it, new messages are refused until the user frees space in the terminal tab. All of a user's sessions together may hold 20 GiB; over that, delete sessions that are no longer needed.

## Linux distributions

- **AlmaLinux, Rocky, RHEL, Fedora:** SELinux is enforcing by default; the compose file already lets the Docker proxy reach the socket. Look at `ausearch -m avc -ts recent` rather than turning SELinux off. firewalld may need the chat port opened for other machines.
- **Raspberry Pi OS:** use the 64-bit release. If memory limits do not apply, add `cgroup_enable=memory cgroup_memory=1` to `/boot/firmware/cmdline.txt` and reboot. Expect slow builds and room for only a couple of sessions.
- **macOS and Windows:** not supported; gVisor needs Linux.

## Backups and upgrades

Back up with `sudo sh scripts/backup.sh <folder>`: it copies the database, the workspace volumes and `.env` (which holds the **master key**). Without the key stored secrets and 2FA cannot be recovered, and a wrong key is not noticed until a secret fails to decrypt. Restore on a new machine with `scripts/install.sh` and `scripts/restore.sh`. The steps, and the commands the scripts run, are in [backup and restore](backup-restore.md).

`syntaxis backup <file>` writes a consistent copy of the database, then opens it: if SQLite finds it damaged or a table missing, the file is removed and the command fails.

`scripts/update.sh` takes a backup, upgrades and rolls back if the new version is unhealthy. To check which version is running, see Settings → Profile, `syntaxis version` or `/api/version`, and compare with the [changelog](../CHANGELOG.md).

## Known limits

Linux hosts only; one instance (SQLite has one writer); no IPv6 inside sandboxes.
