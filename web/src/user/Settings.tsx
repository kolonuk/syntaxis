// SPDX-License-Identifier: GPL-2.0-or-later
import { useEffect, useState, type FormEvent } from "react";
import "./user.css";
import { del, get, post, put, errText } from "../lib/api";
import { compact } from "../lib/format";
import { Connections } from "./Connections";
import { McpTools } from "./McpTools";
import { CommandsEditor, HooksEditor, Notes } from "./AgentSettings";
import { SharedLinks } from "./Shared";
import { ApiTokens } from "./ApiTokens";
import { MyProviders } from "./MyProviders";
import { SideMenu } from "../ui/SideMenu";
import {
  Badge,
  Banner,
  Button,
  Card,
  Input,
  Meter,
  Modal,
  Skeleton,
  useToast,
  VersionLabel,
} from "../ui/ui";
import { SessionScope, noScope, scopeText, type Scope } from "./SessionScope";
import { ChangePassword, TwoFactorSetup } from "./Auth";
import type { Me } from "./hooks";

interface Usage {
  daily: { Used: number; Limit: number };
  monthly: { Used: number; Limit: number };
  sandbox_seconds: { Used: number; Limit: number };
  cpu_seconds?: { Used: number; Limit: number };
  upload_bytes?: { Used: number; Limit: number };
  uploads_off?: boolean;
}

export function UsagePanel() {
  const [u, setU] = useState<Usage | null>(null);
  useEffect(() => {
    void get<Usage>("/usage").then(setU);
  }, []);
  if (!u) return <Skeleton />;
  return (
    <Card title="Usage">
      <div className="stack">
        <Meter label="Tokens today" used={u.daily.Used} limit={u.daily.Limit} />
        <Meter label="Tokens this month" used={u.monthly.Used} limit={u.monthly.Limit} />
        <Meter
          label="Sandbox minutes today"
          used={Math.round(u.sandbox_seconds.Used / 60)}
          limit={Math.round(u.sandbox_seconds.Limit / 60)}
        />
        {u.cpu_seconds && (
          <Meter
            label="Compute minutes today (CPU time actually used)"
            used={Math.round(u.cpu_seconds.Used / 60)}
            limit={Math.round(u.cpu_seconds.Limit / 60)}
          />
        )}
        {u.uploads_off ? (
          <p className="muted">File uploads are switched off for your account.</p>
        ) : (
          u.upload_bytes && (
            <Meter
              label="Uploads today (MiB)"
              used={Math.round(u.upload_bytes.Used / 1048576)}
              limit={Math.round(u.upload_bytes.Limit / 1048576)}
            />
          )
        )}
        <p className="muted">
          {compact(u.daily.Used)} tokens used today. Quotas reset at midnight UTC.
        </p>
      </div>
    </Card>
  );
}

interface SecretItem {
  name: string;
  scope: Scope;
  /** the connection it belongs to, which decides who gets it */
  connection?: string;
}

export function Secrets() {
  const toast = useToast();
  const [items, setItems] = useState<SecretItem[] | null>(null);
  // the secret being added (name "") or changed, in the pop-up
  const [edit, setEdit] = useState<{ name: string; isNew: boolean } | null>(null);
  const [value, setValue] = useState("");
  const [scope, setScope] = useState<Scope>(noScope);
  // the secret whose sessions are being chosen
  const [scoping, setScoping] = useState<string | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const load = () => get<SecretItem[]>("/secrets").then(setItems);
  useEffect(() => {
    void load();
  }, []);
  async function save(e: FormEvent) {
    e.preventDefault();
    if (!edit) return;
    try {
      await put(`/secrets/${edit.name}`, edit.isNew ? { value, scope } : { value });
      setEdit(null);
      setValue("");
      toast("Secret saved.", "success");
      void load();
    } catch (x) {
      toast(errText(x), "error");
    }
  }
  async function saveScope(e: FormEvent) {
    e.preventDefault();
    try {
      await put(`/secrets/${scoping}`, { scope });
      setScoping(null);
      toast("Saved. It applies to the next command.", "success");
      void load();
    } catch (x) {
      toast(errText(x), "error");
    }
  }
  const everywhere = (items ?? []).filter((s) => !s.connection && s.scope.every_session).length;
  return (
    <Card title="Secrets and integrations">
      <p className="muted">
        Tokens you add here (GitHub, Cloudflare, cloud credentials) are encrypted, never shown
        again, never sent to the model, and given to the commands of the sessions you choose. Code
        in a session&apos;s repository can read what that session is given. Changes apply
        immediately; an open terminal needs reconnecting. Use least-privilege, short-lived
        credentials.
      </p>
      {everywhere > 0 && (
        <Banner tone="warn">
          {everywhere === 1 ? "One secret is" : `${everywhere} secrets are`} given to every session,
          whatever repository it is on. Choose Sessions to limit {everywhere === 1 ? "it" : "them"}.
        </Banner>
      )}
      {items === null ? (
        <Skeleton lines={2} />
      ) : items.length === 0 ? (
        <p className="muted">No secrets yet.</p>
      ) : (
        <ul className="list-rows">
          {items.map(({ name: n, scope: sc, connection }) => (
            <li key={n}>
              <code className="grow">{n}</code>
              {connection ? (
                <span className="muted">Follows your {connection} connection</span>
              ) : (
                <>
                  <Badge tone={sc.every_session ? "warn" : "neutral"}>{scopeText(sc)}</Badge>
                  <Button
                    variant="ghost"
                    aria-label={`Sessions that get ${n}`}
                    onClick={() => {
                      setScope(sc);
                      setScoping(n);
                    }}
                  >
                    Sessions
                  </Button>
                </>
              )}
              <Button variant="ghost" onClick={() => setEdit({ name: n, isNew: false })}>
                Replace value
              </Button>
              <Button variant="danger" onClick={() => setRemoving(n)}>
                Delete
              </Button>
            </li>
          ))}
        </ul>
      )}
      <Button
        variant="primary"
        onClick={() => {
          setScope(noScope);
          setEdit({ name: "", isNew: true });
        }}
      >
        Add a secret
      </Button>
      {edit && (
        <Modal
          title={edit.isNew ? "Add a secret" : `Replace ${edit.name}`}
          onClose={() => setEdit(null)}
          actions={
            <>
              <Button onClick={() => setEdit(null)}>Cancel</Button>
              <Button variant="primary" type="submit" form="secret-form">
                Save secret
              </Button>
            </>
          }
        >
          <form id="secret-form" className="stack" onSubmit={(e) => void save(e)}>
            {edit.isNew && (
              <Input
                label="Name"
                hint="UPPER_SNAKE_CASE, e.g. GITHUB_TOKEN"
                value={edit.name}
                onChange={(e) => setEdit({ ...edit, name: e.target.value.toUpperCase() })}
                required
              />
            )}
            <Input
              label="Value"
              type="password"
              autoComplete="off"
              value={value}
              onChange={(e) => setValue(e.target.value)}
              required
            />
            {edit.isNew && <SessionScope value={scope} onChange={setScope} />}
          </form>
        </Modal>
      )}
      {scoping && (
        <Modal
          title={`Sessions that get ${scoping}`}
          onClose={() => setScoping(null)}
          actions={
            <>
              <Button onClick={() => setScoping(null)}>Cancel</Button>
              <Button variant="primary" type="submit" form="scope-form">
                Save
              </Button>
            </>
          }
        >
          <form id="scope-form" onSubmit={(e) => void saveScope(e)}>
            <SessionScope value={scope} onChange={setScope} />
          </form>
        </Modal>
      )}
      {removing && (
        <Modal
          title={`Delete ${removing}?`}
          onClose={() => setRemoving(null)}
          actions={
            <>
              <Button onClick={() => setRemoving(null)}>Cancel</Button>
              <Button
                variant="danger"
                onClick={async () => {
                  try {
                    await del(`/secrets/${removing}`);
                    setRemoving(null);
                    void load();
                  } catch (x) {
                    toast(errText(x), "error");
                  }
                }}
              >
                Delete
              </Button>
            </>
          }
        >
          <p>Sandbox commands lose access to this secret straight away.</p>
        </Modal>
      )}
    </Card>
  );
}

export const SETTINGS_GROUPS: { label: string; items: { id: string; label: string }[] }[] = [
  {
    label: "Account",
    items: [
      { id: "profile", label: "Profile" },
      { id: "password", label: "Password" },
      { id: "2fa", label: "Two-factor" },
      { id: "usage", label: "Usage" },
    ],
  },
  {
    label: "Services and keys",
    items: [
      { id: "connections", label: "Connections" },
      { id: "providers", label: "My model providers" },
      { id: "secrets", label: "Secrets" },
      { id: "tokens", label: "API tokens" },
    ],
  },
  {
    label: "Agent",
    items: [
      { id: "tools", label: "Tools" },
      { id: "notes", label: "Notes" },
      { id: "commands", label: "Commands" },
      { id: "hooks", label: "Hooks" },
    ],
  },
  { label: "Sharing", items: [{ id: "shared", label: "Shared links" }] },
];

export function Settings({
  me,
  reload,
  onLogout,
}: {
  me: Me;
  reload: () => void;
  onLogout: () => void;
}) {
  const toast = useToast();
  const [tab, setTab] = useState("profile");
  return (
    <SideMenu groups={SETTINGS_GROUPS} value={tab} onChange={setTab} label="Settings">
      {tab === "profile" && (
        <Card title="Profile">
          <p>
            {me.name} <span className="muted">({me.email})</span>
          </p>
          <Button
            onClick={async () => {
              await post("/logout-all");
              onLogout();
            }}
          >
            Sign out everywhere
          </Button>
          <p className="muted">Ends every sign-in and revokes your API tokens.</p>
          <p>
            <VersionLabel />
          </p>
        </Card>
      )}
      {tab === "password" && (
        <Card title="Change password">
          <ChangePassword
            onDone={() => {
              toast("Password changed. Please sign in again.", "success");
              onLogout();
            }}
          />
        </Card>
      )}
      {tab === "2fa" && (
        <Card title="Two-factor authentication">
          {me.totp_enabled ? (
            <Badge tone="success">Enabled</Badge>
          ) : (
            <TwoFactorSetup onDone={reload} />
          )}
          {!me.totp_enabled && (
            <Banner>
              Accounts with two-factor authentication are never asked to rotate their password.
            </Banner>
          )}
        </Card>
      )}
      {tab === "connections" && <Connections />}
      {tab === "tools" && <McpTools />}
      {tab === "notes" && <Notes />}
      {tab === "commands" && <CommandsEditor />}
      {tab === "hooks" && <HooksEditor />}
      {tab === "shared" && <SharedLinks />}
      {tab === "secrets" && <Secrets />}
      {tab === "tokens" && <ApiTokens />}
      {tab === "providers" && <MyProviders />}
      {tab === "usage" && <UsagePanel />}
    </SideMenu>
  );
}
