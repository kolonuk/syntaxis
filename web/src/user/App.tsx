// SPDX-License-Identifier: GPL-2.0-or-later
import { useCallback, useEffect, useRef, useState } from "react";
import { get, post, errText } from "../lib/api";
import { applyTheme, loadPref, nextPref, type ThemePref } from "../lib/theme";
import { clearUserData } from "../lib/queue";
import { ago } from "../lib/format";
import "./user.css";
import { Icon } from "../ui/ui";
import {
  Banner,
  Button,
  EmptyState,
  FormSection,
  Input,
  Modal,
  Select,
  Skeleton,
  TextArea,
  StatusPill,
  Toggle,
  ToastProvider,
  useShortcuts,
  useToast,
} from "../ui/ui";
import { ChangePassword, Forgot, Login, SetPassword, TwoFactorSetup, AuthFrame } from "./Auth";
import { Automations } from "./Automations";
import { SharedPage } from "./Shared";
import { Chat } from "./Chat";
import { Compare, type Capacity } from "./Parallel";
import { RepoPicker, type RepoChoice } from "./RepoPicker";
import { Settings, UsagePanel } from "./Settings";
import { useMe, useRoute } from "./hooks";
import { PanelResizer, Rail, isPhone, useMinimised, usePanelWidth } from "./panels";

interface Session {
  environment?: { image: string; note: string };
  plan_mode?: boolean;
  plan_state?: string;
  plan_text?: string;
  repo?: string;
  repo_branch?: string;
  id: string;
  title: string;
  model: string;
  state: string;
  autonomy: string;
  updated_at: string;
}
interface ModelOpt {
  id: string;
  name: string;
  provider: string;
  tools: boolean;
  recommended: boolean;
  /** A hosted service the user brought: what is sent to it leaves this machine. */
  external?: boolean;
}

const CURRENT_KEY = "syx-current-session";

export const MODEL_NAMES_HELP = "https://huggingface.co/blog/moe";
export const MODEL_QUANT_HELP = "https://huggingface.co/docs/hub/en/gguf";

function NewSession({
  onClose,
  onCreated,
  onBatch,
}: {
  onClose: () => void;
  onCreated: (s: Session) => void;
  onBatch: (batch: string) => void;
}) {
  const toast = useToast();
  const [models, setModels] = useState<ModelOpt[] | null>(null);
  const [model, setModel] = useState("");
  const [autonomy, setAutonomy] = useState("workspace");
  const [title, setTitle] = useState("");
  const [repo, setRepo] = useState<RepoChoice | null>(null);
  const [plan, setPlan] = useState(false);
  const [template, setTemplate] = useState("");
  const [envs, setEnvs] = useState<{ name: string; description: string }[]>([]);
  useEffect(() => {
    void get<{ name: string; description: string }[]>("/environments")
      .then(setEnvs)
      .catch(() => setEnvs([]));
  }, []);
  const [attempts, setAttempts] = useState(1);
  const [task, setTask] = useState("");
  const [cap, setCap] = useState<Capacity | null>(null);
  useEffect(() => {
    if (!model) return;
    void get<Capacity>("/parallel/capacity?model=" + encodeURIComponent(model))
      .then(setCap)
      .catch(() => setCap(null));
  }, [model]);
  useEffect(() => {
    void get<ModelOpt[]>("/models").then((m) => {
      const sorted = [...m].sort(
        (x, y) =>
          Number(y.recommended) - Number(x.recommended) ||
          Number(y.tools) - Number(x.tools) ||
          x.id.localeCompare(y.id),
      );
      setModels(sorted);
      if (sorted[0]) setModel(sorted[0].id);
    });
  }, []);
  async function create() {
    try {
      if (attempts > 1) {
        const r = await post<{ batch: string }>("/parallel", {
          model,
          autonomy,
          title,
          repo,
          plan,
          template,
          count: attempts,
          prompt: task,
        });
        onBatch(r.batch);
        return;
      }
      onCreated(await post<Session>("/sessions", { model, autonomy, title, repo, plan, template }));
    } catch (x) {
      toast(errText(x), "error");
    }
  }
  const levels = [
    {
      id: "ask",
      name: "Ask before running anything",
      hint: "Every command and file change waits for you.",
    },
    {
      id: "workspace",
      name: "Automatic in the workspace",
      hint: "Routine work runs by itself; risky actions ask first. Recommended.",
    },
    {
      id: "full",
      name: "Fully autonomous",
      hint: "Runs everything within limits. Risky actions are still logged.",
    },
  ];
  return (
    <Modal
      title="New session"
      onClose={onClose}
      actions={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            onClick={create}
            disabled={!model || (attempts > 1 && !task.trim())}
          >
            Create
          </Button>
        </>
      }
    >
      {models === null ? (
        <Skeleton lines={2} />
      ) : models.length === 0 ? (
        <Banner tone="warn">
          No models are available to you yet. Ask your admin to enable one.
        </Banner>
      ) : (
        <>
          <FormSection title="Session">
            <Input
              label="Title (optional)"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="e.g. Add pagination to the API"
            />
          </FormSection>
          <FormSection title="Model">
            <Select
              label="Model"
              value={model}
              onChange={(e) => setModel(e.target.value)}
              options={models.map((m) => ({
                value: m.id,
                label:
                  m.id +
                  (m.recommended ? " — recommended" : "") +
                  (m.tools ? "" : " (chat only)") +
                  (m.external ? " (leaves this machine)" : ""),
              }))}
            />
            <p className="muted">
              Model names:{" "}
              <a href={MODEL_NAMES_HELP} target="_blank" rel="noreferrer">
                sizes and mixture of experts
              </a>
              ,{" "}
              <a href={MODEL_QUANT_HELP} target="_blank" rel="noreferrer">
                quantisation
              </a>
            </p>
          </FormSection>
          <FormSection title="Code and tools">
            <RepoPicker onChange={setRepo} />
            <Select
              label="Environment (the tools installed in the sandbox)"
              value={template}
              onChange={(e) => setTemplate(e.target.value)}
              options={[
                {
                  value: "",
                  label: "Default (or what the repository's devcontainer.json asks for)",
                },
                ...envs.map((x) => ({
                  value: x.name,
                  label: x.name + (x.description ? " — " + x.description : ""),
                })),
              ]}
            />
          </FormSection>
          <FormSection title="How it works">
            <Toggle
              label="Plan first: the agent proposes a plan and changes nothing until you approve it"
              checked={plan}
              onChange={setPlan}
            />
            <fieldset style={{ border: 0, padding: 0, margin: 0 }}>
              <legend style={{ fontWeight: 600, fontSize: "var(--fs-sm)", marginBottom: 8 }}>
                How much should it ask you?
              </legend>
              {levels.map((l) => (
                <button
                  key={l.id}
                  type="button"
                  className="choice"
                  aria-pressed={autonomy === l.id}
                  onClick={() => setAutonomy(l.id)}
                >
                  <strong>{l.name}</strong>
                  <small>{l.hint}</small>
                </button>
              ))}
            </fieldset>
          </FormSection>
          {cap && cap.max > 1 && (
            <FormSection
              title="Parallel attempts"
              hint="Run the same task several times at once and compare the results."
            >
              <Input
                label={`Parallel attempts (1 to ${cap.max}; ${cap.recommended} would run at once)`}
                type="number"
                min={1}
                max={cap.max}
                value={attempts}
                onChange={(e) =>
                  setAttempts(Math.max(1, Math.min(cap.max, Number(e.target.value) || 1)))
                }
              />
              {(cap.limits ?? []).map((l) => (
                <small key={l} style={{ display: "block" }}>
                  {l}
                </small>
              ))}
              {attempts > 1 && (
                <TextArea
                  label="Task for every attempt"
                  value={task}
                  onChange={(e) => setTask(e.target.value)}
                />
              )}
            </FormSection>
          )}
        </>
      )}
    </Modal>
  );
}

function Shell({
  me,
  reload,
  clear,
  go,
}: {
  me: NonNullable<ReturnType<typeof useMe>["me"]>;
  reload: () => Promise<void>;
  clear: () => void;
  go: (p: string) => void;
}) {
  const [sessions, setSessions] = useState<Session[] | null>(null);
  // the open session is kept for this tab, so a reload comes back to it
  const [current, setCurrent] = useState<string>(() => sessionStorage.getItem(CURRENT_KEY) ?? "");
  useEffect(() => {
    sessionStorage.setItem(CURRENT_KEY, current);
  }, [current]);
  const [view, setView] = useState<"chat" | "settings" | "automations" | "compare">("chat");
  const [creating, setCreating] = useState(false);
  const [batch, setBatch] = useState("");
  const [pref, setPref] = useState<ThemePref>(loadPref());
  const [dismissed2fa, setDismissed2fa] = useState(false);
  const [q, setQ] = useState("");
  const [drawer, setDrawer] = useState(false);
  const sideSize = usePanelWidth("syntaxis.sessions-width", 200, 520, 280);
  const [sideMin, setSideMin] = useMinimised("syntaxis.sessions-minimised");
  const layoutRef = useRef<HTMLDivElement>(null);
  const [panelOpen, setPanelOpen] = useState(false);

  const refresh = useCallback(async () => {
    setSessions(await get<Session[]>("/sessions" + (q ? `?q=${encodeURIComponent(q)}` : "")));
  }, [q]);
  useEffect(() => {
    void refresh();
  }, [refresh]);
  useEffect(() => {
    if (new URLSearchParams(window.location.search).get("action") === "new") setCreating(true);
  }, []);

  useShortcuts({
    n: () => setCreating(true),
    s: () => setView((v) => (v === "settings" ? "chat" : "settings")),
  });

  const logout = async () => {
    try {
      await post("/logout");
    } catch {
      /* already signed out */
    }
    sessionStorage.removeItem(CURRENT_KEY);
    clearUserData();
    if ("caches" in window)
      void caches
        .keys()
        .then((ks) => ks.filter((k) => k.startsWith("syx-user-")).forEach((k) => caches.delete(k)));
    clear();
    go("/");
  };
  const cur = sessions?.find((s) => s.id === current);
  const showReminder = me.remind_2fa && !dismissed2fa;
  const theme = <Icon name={pref === "dark" ? "moon" : pref === "light" ? "sun" : "auto"} />;

  return (
    <div className="shell">
      <header className="topbar">
        <Button
          variant="icon"
          className="sidebar-toggle"
          aria-label="Sessions"
          aria-expanded={drawer}
          onClick={() => setDrawer(!drawer)}
        >
          <Icon name="menu" />
        </Button>
        <h1 className="brand">Syntaxis</h1>
        <Button
          variant="secondary"
          className="view-switch"
          aria-pressed={view === "automations"}
          onClick={() => {
            setView(view === "automations" ? "chat" : "automations");
            setDrawer(false);
          }}
        >
          {view === "automations" ? "Sessions" : "Automations"}
        </Button>
        <span className="topbar-spacer" />
        <Button
          variant="ghost"
          className="icon-only"
          aria-label="New session"
          onClick={() => {
            setCreating(true);
            setDrawer(false);
          }}
        >
          <Icon name="plus" />
          <span className="label">New session</span>
        </Button>
        <Button
          variant="icon"
          aria-label={`Theme: ${pref}. Click to change`}
          onClick={() => {
            const n = nextPref(pref);
            setPref(n);
            applyTheme(n);
          }}
        >
          {theme}
        </Button>
        <Button
          variant="ghost"
          className="icon-only"
          aria-label={view === "settings" ? "Back to sessions" : "Settings"}
          onClick={() => {
            setView(view === "settings" ? "chat" : "settings");
            setDrawer(false);
          }}
        >
          <Icon name={view === "settings" ? "back" : "gear"} />
          <span className="label">{view === "settings" ? "Back" : "Settings"}</span>
        </Button>
        {me.admin_url && (
          <a
            className="btn btn-ghost"
            href={me.admin_url}
            title="Open the admin app (you sign in there)"
          >
            Admin mode
          </a>
        )}
        <Button variant="ghost" className="icon-only" aria-label="Sign out" onClick={logout}>
          <Icon name="logout" />
          <span className="label">Sign out</span>
        </Button>
      </header>
      {me.banners?.map((b) => (
        <Banner key={b} tone="warn">
          {b}
        </Banner>
      ))}
      {me.password_days_left >= 0 && (
        <Banner tone="warn">
          Your password expires in {me.password_days_left} day(s). Change it in Settings, or turn on
          two-factor authentication to stop rotation.
        </Banner>
      )}
      <div
        className="layout"
        ref={layoutRef}
        style={{ ["--side-w" as string]: `${sideSize.width}px` }}
      >
        {sideMin && (
          <Rail side="left" label="Show the sessions list" onClick={() => setSideMin(false)} />
        )}
        <nav
          className={`sidebar ${drawer ? "open" : ""} ${sideMin ? "minimised" : ""}`}
          aria-label="Sessions"
        >
          <div className="sidebar-head">
            <input
              className="input"
              aria-label="Search sessions"
              placeholder="Search…"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
            <Button
              variant="ghost"
              className="panel-minimise"
              aria-label="Minimise the sessions list"
              title="Minimise the sessions list"
              onClick={() => (isPhone() ? setDrawer(false) : setSideMin(true))}
            >
              ‹
            </Button>
          </div>
          {sessions === null ? (
            <Skeleton />
          ) : sessions.length === 0 ? (
            <EmptyState title="No sessions yet" hint="Your sessions appear here." />
          ) : (
            sessions.map((s) => (
              <button
                key={s.id}
                className="session-item"
                aria-current={s.id === current}
                onClick={() => {
                  setCurrent(s.id);
                  setView("chat");
                  setDrawer(false);
                }}
              >
                <div className="row">
                  <strong className="grow">{s.title}</strong>
                  <StatusPill state={s.state} />
                </div>
                <div className="sub">
                  {s.model} · {ago(s.updated_at)}
                </div>
              </button>
            ))
          )}
        </nav>
        {!sideMin && (
          <PanelResizer
            label="Resize the sessions list"
            side="left"
            size={sideSize}
            box={layoutRef}
          />
        )}
        <main
          className="main"
          style={
            view === "chat" && cur
              ? { padding: 0, overflow: "hidden" } // the session scrolls its own log; one scroller
              : undefined
          }
        >
          {view === "settings" ? (
            <Settings me={me} reload={() => void reload()} onLogout={logout} />
          ) : view === "automations" ? (
            <Automations
              onOpenSession={(id) => {
                setCurrent(id);
                setView("chat");
                void refresh();
              }}
            />
          ) : view === "compare" && batch ? (
            <Compare
              batch={batch}
              onOpen={(id) => {
                setCurrent(id);
                setView("chat");
              }}
              onDone={(id) => {
                setCurrent(id);
                setBatch("");
                setView("chat");
                void refresh();
              }}
            />
          ) : cur ? (
            <Chat
              key={cur.id}
              session={cur}
              uploads={me.uploads}
              userKey={me.email}
              onChanged={() => void refresh()}
              onDeleted={() => {
                setCurrent("");
                void refresh();
              }}
              onOpen={(id) => {
                void refresh();
                setCurrent(id);
              }}
              panelOpen={panelOpen}
              setPanelOpen={setPanelOpen}
            />
          ) : (
            <>
              <EmptyState
                title={sessions?.length ? "Pick a session" : "Start your first session"}
                hint={
                  sessions?.length
                    ? "Choose one from the list (the menu button on a phone), or press N to start a new one."
                    : "Describe a task and the agent works on it in its own sandbox. Press N at any time to start a new session."
                }
                action={
                  <Button variant="primary" onClick={() => setCreating(true)}>
                    New session
                  </Button>
                }
              />
              <UsagePanel />
            </>
          )}
        </main>
      </div>
      {creating && (
        <NewSession
          onClose={() => setCreating(false)}
          onBatch={(b) => {
            setCreating(false);
            setBatch(b);
            setView("compare");
            void refresh();
          }}
          onCreated={(s) => {
            setCreating(false);
            setCurrent(s.id);
            setView("chat");
            void refresh();
          }}
        />
      )}
      {showReminder && (
        <Modal
          title="Protect your account"
          onClose={() => setDismissed2fa(true)}
          actions={
            <>
              <Button onClick={() => setDismissed2fa(true)}>Remind me next time</Button>
              <Button
                variant="primary"
                onClick={() => {
                  setDismissed2fa(true);
                  setView("settings");
                }}
              >
                Set up now
              </Button>
            </>
          }
        >
          <p>
            Two-factor authentication is not turned on for your account. It protects your sandboxes
            and credentials, and exempts you from regular password changes.
          </p>
        </Modal>
      )}
    </div>
  );
}

export function UserApp() {
  const { me, reload, clear } = useMe();
  const [path, go] = useRoute();
  const url = new URL(path, window.location.origin);
  if (url.pathname.startsWith("/s/")) return <SharedPage token={url.pathname.slice(3)} />;
  const token = url.searchParams.get("token") ?? "";

  if (url.pathname === "/set-password") return <SetPassword kind="invite" token={token} go={go} />;
  if (url.pathname === "/reset-password") return <SetPassword kind="reset" token={token} go={go} />;
  if (me === undefined)
    return (
      <AuthFrame title="Syntaxis">
        <Skeleton />
      </AuthFrame>
    );
  if (me === null) {
    if (url.pathname === "/forgot") return <Forgot go={go} />;
    return <Login onDone={() => void reload()} go={go} />;
  }
  if (me.must_change_password)
    return (
      <AuthFrame title="Change your password">
        <ChangePassword
          forced
          onDone={() => {
            clear();
            go("/");
          }}
        />
      </AuthFrame>
    );
  return <Shell me={me} reload={reload} clear={clear} go={go} />;
}

export default function App() {
  useEffect(() => {
    applyTheme(loadPref());
  }, []);
  return (
    <ToastProvider>
      <UserApp />
    </ToastProvider>
  );
}

export { TwoFactorSetup };
