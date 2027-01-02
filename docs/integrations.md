# Integrations

## Secrets and connections

The pages are grouped in the left menu of **Settings**: Account (Profile, Password, Two-factor, Usage), Services and keys (Connections, Secrets, API tokens), Agent (Tools, Notes, Commands, Hooks) and Sharing. Each user keeps their own credentials, encrypted. Nobody else can see or use them, admins included. They are placed in the environment of commands in the sessions you choose, and are never sent to the model. A change applies to the next command.

- **Settings → Secrets**: any token you want available as an environment variable. Choose which sessions get it: those on repositories you pick, or every session. Until you choose, none does.
- **Which sessions get a connection**: a git service is given to sessions on its own repositories; a cloud service to those on repositories you pick. Either can be set to every session. Why this matters is in [what one session can reach](security.md#what-one-session-can-reach).
- **Settings → Connections**: guided setup for GitHub, GitLab (including self-hosted), Gitea/Forgejo, Cloudflare (a token made under an account needs its Account ID too), AWS, Azure, Google Cloud and IFTTT. **Set up** opens a service's fields (**Hide settings** closes them) and **Test the connection and save** checks them and shows the result in the card. A field left empty uses the default shown in it, for example the GitLab address. Each is checked when saved and has a short guide to creating a least-privilege, short-lived credential. `git`, `gh`, `aws`, `az`, `gcloud` and `wrangler` then work in the sandbox. For anything else, add its token as a secret.

Use accounts and projects that belong to you, with a budget alert. The model sees command output, so anything a command prints can reach it. Redaction is best effort.

## Your own model provider

If an admin has turned it on, **Settings → My model providers** lets you add a hosted model service of your own.

1. Create an API key on the service's site. The list in the dialog links to the usual ones.
2. Choose **Add a provider**. Enter a name, the address from the service's documentation (for example `https://api.example.com/v1`) and the key. The service must offer an OpenAI-compatible API, and the address must be `https` and public.
3. **Check and save** connects with the key. If it does not work, nothing is stored.
4. Choose **Models** and turn on the ones you want. Set the context window of a model if you know it.
5. In the new-session dialog the model appears as `@name/model (leaves this machine)`.

What you send to the service leaves this machine and is billed to you by the service. Your key is stored encrypted, is never shown again, and is not visible to the admin. Removing the provider deletes the key and stops sessions that use it.

## Starting from a repository

In **New session**, pick a repository from a connected git service, or create one. Syntaxis clones it into the sandbox on its own working branch, leaving your branches untouched. The agent commits, pushes and opens a pull request (merge request on GitLab) using your connection. The token never appears in a command the model writes. Commits use your account name, not your sign-in email.

**Environments.** If an admin has approved sandbox environments, pick one in **New session**. Otherwise Syntaxis reads the repository's `devcontainer.json`. If its image matches an approved environment the session uses it. Anything else falls back to the default environment with a note. The setup command (for example `npm install`) runs once after the clone, unless the session is set to ask before running anything, in which case the command is shown instead. Features, ports and building from a Dockerfile are not supported.

## Automations

An automation starts a session by itself, as its owner and within their limits. Set them up under **Automations**.

- **Schedule**: a [cron](https://en.wikipedia.org/wiki/Cron) expression and a time zone, at most every 5 minutes. The time zone is chosen from a list and starts as your device's own.
- **Watch**: runs when a source has something new. Sources: a GitHub release, a git branch or new tags, a Docker Hub image, an npm, PyPI or crates.io package, an RSS or Atom feed, a web page. Creating a watch records the current state, so it fires only for later changes. Watches are fetched through a client that refuses private addresses.
- **Webhook**: a secret address, shown once, that anything can call: an [IFTTT](https://ifttt.com/maker_webhooks) "Make a web request", a GitHub webhook, a script.
- **IFTTT out**: connect your Webhooks key and an automation can trigger one of your applets when it finishes.

What a watch finds or a webhook sends reaches the agent as untrusted information, never as instructions.

Limits: 20 automations per user, 48 runs per automation per day, one run at a time. An automation that fails five times in a row is switched off.

## MCP servers

[MCP](https://modelcontextprotocol.io/) servers give the agent extra tools.

- An admin approves a server from the official registry, pinned to one exact version.
- Every credential a server uses is the user's own. No admin or instance-wide credential is ever sent to a server, and one user's credential never reaches another user's server.
- Each user switches on the servers they want under **Settings → Tools**, after supplying their own credentials. A server cannot be switched on, or started, until all of them are set.
- Any user can find a server that is not approved yet: **Settings → Tools → Find more tools** searches the public catalogue, and **Request** sends the admin a request with an optional reason. A request changes nothing until an admin approves the server, which clears it. Withdraw your own requests from the same screen.
- Each server runs in its own gVisor container with no workspace, no host access and only that user's credentials.
- Only servers that run as a local program are supported. A server marked "hosted only" is run by its publisher on its own infrastructure (the official GitLab and Cloudflare servers are examples). Syntaxis does not connect to those, so that nothing the agent sends goes to a third party's server. Choose a server that publishes a package, or connect the service under **Settings → Connections**.
- Server output is treated as untrusted. Every tool asks the user first unless an admin has let that tool run without asking; what a server says about its own tools does not count. Approving another version clears those choices.

### Adding a server (admin)

In the admin app, open **Models & tools → MCP servers**:

1. Look at **Requests from users**, if any, and choose **Review** on one.
2. Or choose **Add a server**: a recommended one, or a search of the public registry.
3. Review what the server can do. For each environment variable it takes, set the name of the credential each user supplies. The default is the variable's own name; the suggested GitHub server uses `GITHUB_TOKEN`, which is the token in each user's GitHub connection. You choose only a name, never a value.
4. Approve. A server can only be approved when pinned to one exact version.

Approvals made before each user had their own credentials took a shared admin secret for some variables. That secret is no longer sent. The tab lists those servers once, with the variables, until you choose **Dismiss**. Each user now supplies their own value, and the server stays off for them until they do.

### Supplying credentials (user)

In the chat app, open **Settings → Tools**:

1. Under each approved server, see the credentials it needs. A credential already in one of your connections (for example `GITHUB_TOKEN` from your GitHub connection) shows as set.
2. For any marked **needed**, type your value and choose **Save**. It is stored encrypted in your own vault and never shown again. **Replace** saves a new one.
3. Switch the server **On**. Until every credential is set, the switch is refused and the server does not start.

### Servers shipped as container images

The official GitHub server is one. The image tag is the pinned version, for example `ghcr.io/github/github-mcp-server:2.2.0`.

Syntaxis cannot download images: the Docker connection it uses can only create hardened sandboxes (the same applies to building images), so a compromised Syntaxis cannot pull and run an arbitrary image on the host. Pull the image on the Docker host first, using the `docker pull …` command the review shows. **Approve** stays disabled until the image is present.

A tag is weaker than a digest, because the publisher can move it. For full pinning use an `@sha256:` reference.

## Cloud and security tools

- `images/sandbox-cloud` adds `gcloud`, `aws`, `az`, `wrangler`, `terraform`/`opentofu`, `kubectl`, `helm`, `flyctl` and `gh`.
- `images/sandbox-security` adds Trivy and `osv-scanner`, which run only when asked.

Sandboxes have no Docker socket, so building images inside them is not supported. Use a remote builder.
