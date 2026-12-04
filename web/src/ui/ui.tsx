// SPDX-License-Identifier: GPL-2.0-or-later
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from "react";
import { copyText } from "../lib/fences";
import "./theme.css";

type Variant = "primary" | "secondary" | "danger" | "ghost" | "icon";

export function Button({
  variant = "secondary",
  loading = false,
  children,
  disabled,
  className = "",
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; loading?: boolean }) {
  const cls = `btn btn-${variant === "icon" ? "ghost btn-icon" : variant} ${className}`;
  return (
    <button
      {...rest}
      className={cls}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
    >
      {loading && <span className="spinner" aria-hidden="true" />}
      {children}
    </button>
  );
}

export function Field({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: string;
  children: (id: string) => ReactNode;
}) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children(id)}
      {hint && <span className="hint">{hint}</span>}
    </div>
  );
}

export function Input({
  label,
  hint,
  ...p
}: InputHTMLAttributes<HTMLInputElement> & { label: string; hint?: string }) {
  return (
    <Field label={label} hint={hint}>
      {(id) => <input id={id} className="input" {...p} />}
    </Field>
  );
}

export function Select({
  label,
  hint,
  options,
  ...p
}: SelectHTMLAttributes<HTMLSelectElement> & {
  label: string;
  hint?: string;
  options: { value: string; label: string }[];
}) {
  return (
    <Field label={label} hint={hint}>
      {(id) => (
        <select id={id} className="select" {...p}>
          {options.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}

/** A labelled, bordered group of fields in a form or dialog. */
export function FormSection({
  title,
  hint,
  children,
}: {
  title: string;
  hint?: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section className="form-section" aria-labelledby={id}>
      <h3 id={id}>{title}</h3>
      {hint && <p className="muted">{hint}</p>}
      {children}
    </section>
  );
}

/** A dropdown of tick boxes: nothing ticked means "all" (shown as emptyLabel). */
export function MultiSelect({
  label,
  hint,
  options,
  value,
  onChange,
  emptyLabel,
}: {
  label: string;
  hint?: string;
  options: { value: string; label: string }[];
  value: string[];
  onChange: (v: string[]) => void;
  emptyLabel: string;
}) {
  const id = useId();
  const box = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    // close when the click is elsewhere, like a select
    const away = (e: MouseEvent) => {
      if (box.current?.open && !box.current.contains(e.target as Node)) box.current.open = false;
    };
    document.addEventListener("mousedown", away);
    return () => document.removeEventListener("mousedown", away);
  }, []);
  // a value that is not offered (a saved choice from elsewhere) is still shown and kept
  const all = [
    ...options,
    ...value
      .filter((v) => !options.some((o) => o.value === v))
      .map((v) => ({ value: v, label: v })),
  ];
  return (
    <div className="field">
      <span id={id} className="label">
        {label}
      </span>
      <details className="multiselect" ref={box}>
        <summary aria-labelledby={id} className="select">
          {value.length === 0 ? emptyLabel : value.join(", ")}
        </summary>
        <div className="multiselect-list" role="group" aria-labelledby={id}>
          {all.map((o) => (
            <label key={o.value} className="check">
              <input
                type="checkbox"
                checked={value.includes(o.value)}
                onChange={(e) =>
                  onChange(
                    e.target.checked ? [...value, o.value] : value.filter((v) => v !== o.value),
                  )
                }
              />{" "}
              {o.label}
            </label>
          ))}
        </div>
      </details>
      {hint && <span className="hint">{hint}</span>}
    </div>
  );
}

export function TextArea({
  label,
  ...p
}: TextareaHTMLAttributes<HTMLTextAreaElement> & { label: string }) {
  return <Field label={label}>{(id) => <textarea id={id} className="textarea" {...p} />}</Field>;
}

export function Toggle({
  label,
  checked,
  onChange,
  hideLabel,
}: {
  label: string;
  checked: boolean;
  onChange: (v: boolean) => void;
  /** Show only the switch; the label stays available to screen readers. */
  hideLabel?: boolean;
}) {
  return (
    <label className="toggle">
      <input
        type="checkbox"
        role="switch"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span className="track" aria-hidden="true" />
      <span className={hideLabel ? "sr-only" : undefined}>{label}</span>
    </label>
  );
}

export const Card = ({ title, children }: { title?: string; children: ReactNode }) => (
  <section className="card">
    {title && <h2>{title}</h2>}
    {children}
  </section>
);

export type Tone = "neutral" | "success" | "warn" | "danger" | "info";
export const Badge = ({ tone = "neutral", children }: { tone?: Tone; children: ReactNode }) => (
  <span className={`badge ${tone === "neutral" ? "" : "badge-" + tone}`}>{children}</span>
);

export function StatusPill({ state }: { state: string }) {
  const tone: Tone =
    state === "running"
      ? "info"
      : state === "error"
        ? "danger"
        : state === "needs_input"
          ? "warn"
          : "success";
  const label = state === "needs_input" ? "needs input" : state;
  return <Badge tone={tone}>{label}</Badge>;
}

export function Tabs({
  tabs,
  value,
  onChange,
  label,
}: {
  tabs: { id: string; label: string }[];
  value: string;
  onChange: (id: string) => void;
  /** Names the tab list for screen readers. */
  label?: string;
}) {
  return (
    <div role="tablist" className="tabs" aria-label={label}>
      {tabs.map((t) => (
        <button
          key={t.id}
          role="tab"
          className="tab"
          aria-selected={t.id === value}
          onClick={() => onChange(t.id)}
        >
          {t.label}
        </button>
      ))}
    </div>
  );
}

export function Modal({
  title,
  onClose,
  children,
  actions,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  actions?: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // Callers pass a new onClose on every render. Keep it in a ref so the focus effect below runs
  // once, when the dialog opens; it must not move focus back to the first field on every keystroke.
  const close = useRef(onClose);
  useEffect(() => {
    close.current = onClose;
  });
  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    ref.current?.querySelector<HTMLElement>("input,select,textarea,button")?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") close.current();
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      prev?.focus();
    };
  }, []);
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="modal" role="dialog" aria-modal="true" aria-label={title} ref={ref}>
        <h2>{title}</h2>
        {children}
        {/* Every dialog can be dismissed with a visible button, not only by Escape or a click outside. */}
        <div className="actions">{actions ?? <Button onClick={onClose}>Close</Button>}</div>
      </div>
    </div>
  );
}

export function Tooltip({ text, children }: { text: string; children: ReactNode }) {
  return (
    <span className="tooltip">
      {children}
      <span className="tip" role="tooltip">
        {text}
      </span>
    </span>
  );
}

export function Meter({ label, used, limit }: { label: string; used: number; limit: number }) {
  const unlimited = !limit || limit <= 0;
  const p = unlimited ? 0 : Math.min(100, Math.round((used / limit) * 100));
  const tone = p >= 95 ? "danger" : p >= 80 ? "warn" : "";
  return (
    <div>
      <div className="row">
        <span className="grow">{label}</span>
        <span className="muted">
          {unlimited ? `${used} used (no limit)` : `${used} / ${limit}`}
        </span>
      </div>
      <div
        className={`meter ${tone}`}
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={p}
      >
        <span style={{ width: `${p}%` }} />
      </div>
    </div>
  );
}

export const EmptyState = ({
  title,
  hint,
  action,
}: {
  title: string;
  hint?: string;
  action?: ReactNode;
}) => (
  <div className="empty">
    <h2>{title}</h2>
    {hint && <p>{hint}</p>}
    {action}
  </div>
);

export const Skeleton = ({ lines = 3 }: { lines?: number }) => (
  <div role="status" aria-busy="true" aria-label="Loading">
    {Array.from({ length: lines }).map((_, i) => (
      <div
        key={i}
        className="skeleton"
        style={{ height: 14, margin: "10px 0", width: `${90 - i * 12}%` }}
      />
    ))}
  </div>
);

export function Banner({
  tone = "info",
  children,
}: {
  tone?: "info" | "warn" | "danger";
  children: ReactNode;
}) {
  return (
    <div className={`banner banner-${tone}`} role={tone === "info" ? "status" : "alert"}>
      {children}
    </div>
  );
}

// ---- toasts ----
interface ToastItem {
  id: number;
  text: string;
  tone: "info" | "error" | "success";
}
const ToastCtx = createContext<(text: string, tone?: ToastItem["tone"]) => void>(() => undefined);
export const useToast = () => useContext(ToastCtx);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const push = useCallback((text: string, tone: ToastItem["tone"] = "info") => {
    const id = Date.now() + Math.random();
    setItems((x) => [...x, { id, text, tone }]);
    setTimeout(() => setItems((x) => x.filter((i) => i.id !== id)), 5000);
  }, []);
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="toasts" aria-live="polite">
        {items.map((t) => (
          <div key={t.id} className={`toast toast-${t.tone}`} role="status">
            {t.text}
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

/** Registers keyboard shortcuts; ignored while typing in a field. */
export function useShortcuts(map: Record<string, () => void>) {
  const ref = useRef(map);
  useEffect(() => {
    ref.current = map; // the latest handlers, without re-registering the listener
  });
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement | null;
      if (el && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName)) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      ref.current[e.key]?.();
    };
    document.addEventListener("keydown", on);
    return () => document.removeEventListener("keydown", on);
  }, []);
}

const ICONS: Record<string, string> = {
  plus: "M12 5v14M5 12h14",
  menu: "M4 6h16M4 12h16M4 18h16",
  gear: "M12 15a3 3 0 100-6 3 3 0 000 6zm7.4-3a7.4 7.4 0 00-.1-1.2l2-1.5-2-3.4-2.3 1a7.6 7.6 0 00-2-1.2L14.700 3h-4l-.3 2.700a7.600 7.600 0 00-2 1.200l-2.300-1-2 3.400 2 1.500a7.400 7.400 0 000 2.400l-2 1.500 2 3.400 2.300-1c.600.500 1.300.900 2 1.200l.3 2.700h4l.3-2.700c.700-.300 1.400-.700 2-1.200l2.300 1 2-3.400-2-1.500c.100-.400.100-.800.100-1.200z",
  logout: "M9 4H5v16h4M16 8l4 4-4 4M20 12H9",
  back: "M15 5l-7 7 7 7",
  sun: "M12 17a5 5 0 100-10 5 5 0 000 10zM12 1v3M12 20v3M4.200 4.200l2.100 2.100M17.700 17.700l2.100 2.100M1 12h3M20 12h3M4.200 19.800l2.100-2.100M17.700 6.300l2.100-2.100",
  moon: "M21 12.800A9 9 0 1111.200 3a7 7 0 009.800 9.800z",
  auto: "M12 3a9 9 0 100 18V3z",
  copy: "M9 9h11v11H9zM5 15H4V4h11v1",
  check: "M5 13l4 4L19 7",
};

/** Small stroke icon; decorative (the button carries the accessible name). */
export function Icon({ name }: { name: keyof typeof ICONS | string }) {
  return (
    <svg
      width="18"
      height="18"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      <path d={ICONS[name] ?? ""} />
    </svg>
  );
}

/** A code block with a copy button, for pasting into a terminal. */
export function CodeBlock({ code, lang }: { code: string; lang?: string }) {
  const [done, setDone] = useState(false);
  return (
    <div className="codeblock">
      <div className="codeblock-bar">
        <span className="muted">{lang || "code"}</span>
        <button
          type="button"
          className="btn btn-ghost codeblock-copy"
          aria-label={done ? "Copied" : "Copy code"}
          onClick={async () => {
            if (await copyText(code)) {
              setDone(true);
              setTimeout(() => setDone(false), 1500);
            }
          }}
        >
          <Icon name={done ? "check" : "copy"} />
          <span>{done ? "Copied" : "Copy"}</span>
        </button>
      </div>
      <pre tabIndex={0}>
        <code>{code}</code>
      </pre>
    </div>
  );
}

interface BuildInfo {
  version: string;
  commit: string;
  date: string;
  go: string;
  dirty: boolean;
}

/** Which build is running, and a prompt to reload when the server has been updated. */
export function VersionLabel() {
  const [v, setV] = useState<BuildInfo | null>(null);
  const [stale, setStale] = useState(false);
  const first = useRef("");
  useEffect(() => {
    let live = true;
    const load = () =>
      void fetch("/api/version", { credentials: "same-origin" })
        .then((r) => (r.ok ? (r.json() as Promise<BuildInfo>) : null))
        .then((b) => {
          if (!live || !b) return;
          const id = `${b.version}/${b.commit}`;
          if (!first.current) first.current = id;
          else if (first.current !== id) setStale(true);
          setV(b);
        })
        .catch(() => undefined);
    load();
    const t = setInterval(load, 5 * 60 * 1000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, []);
  if (!v) return null;
  const text = v.commit ? `${v.version} (${v.commit}${v.dirty ? ", modified" : ""})` : v.version;
  return (
    <span
      className="muted version-label"
      title={`Built ${v.date || "at an unknown time"} with ${v.go}`}
    >
      Syntaxis {text}
      {stale && (
        <>
          {" "}
          <button type="button" className="btn btn-ghost" onClick={() => location.reload()}>
            Updated: reload
          </button>
        </>
      )}
    </span>
  );
}
