// SPDX-License-Identifier: GPL-2.0-or-later
import { useState } from "react";
import { errText, post, put } from "../lib/api";
import {
  Badge,
  Banner,
  Button,
  Card,
  EmptyState,
  Modal,
  Skeleton,
  TextArea,
  Toggle,
  useToast,
} from "../ui/ui";
import { DOCS, ago, useLoad } from "./shared";

interface GradeSettings {
  enabled: boolean;
  kvm: boolean;
  raised: number;
}

/** One request for the Docker grade, as the admin sees it. */
export interface GradeRequestRow {
  id: string;
  session: string;
  user?: string;
  title?: string;
  repo?: string;
  grade: string;
  kvm: boolean;
  reason: string;
  state: string;
  note?: string;
  granted_kvm?: boolean;
  current_grade?: string;
  created_at: string;
}

/** What a request asks for, in words. */
export const askText = (r: { kvm: boolean }) =>
  r.kvm ? "the Docker grade with /dev/kvm" : "the Docker grade";

export function SandboxTab() {
  const toast = useToast();
  const settings = useLoad<GradeSettings>("/sandbox-grades");
  const open = useLoad<GradeRequestRow[]>("/grade-requests?state=open");
  const granted = useLoad<GradeRequestRow[]>("/grade-requests?state=granted");
  const [review, setReview] = useState<GradeRequestRow | null>(null);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmAll, setConfirmAll] = useState(false);

  const reloadAll = () => {
    settings.reload();
    open.reload();
    granted.reload();
  };

  async function run(fn: () => Promise<unknown>, done: string) {
    setBusy(true);
    try {
      await fn();
      toast(done, "success");
      setReview(null);
      setNote("");
      setConfirmAll(false);
      reloadAll();
    } catch (x) {
      toast(errText(x), "error");
    } finally {
      setBusy(false);
    }
  }

  if (settings.err) return <Banner tone="danger">{settings.err}</Banner>;
  if (!settings.data) return <Skeleton />;
  const s = settings.data;

  return (
    <div className="stack">
      <Card title="Sandbox grades">
        <p>
          Every session starts in a gVisor sandbox. gVisor is a layer that stands between the
          session and the host&apos;s kernel; it is the safest grade and cannot run Docker or a
          virtual machine inside. A user can ask you for the <strong>Docker grade</strong> for one
          session: an ordinary container with the same limits, no extra privileges and no Docker
          socket, that shares the host&apos;s kernel. With <strong>/dev/kvm</strong> it can also run
          fast virtual machines, which is how Syntaxis can be tested inside Syntaxis.
        </p>
        <p className="muted">
          Grant it only for repositories you trust: text the model reads could try to misuse the
          extra access. A grant belongs to one session, has no time limit, and lasts until you
          remove it or the session is deleted. The network rules are the same for every grade.{" "}
          <a href={`${DOCS}/security.md`} target="_blank" rel="noreferrer">
            How sandboxes are contained
          </a>
        </p>
        <div className="stack">
          <Toggle
            label="Let users ask for the Docker grade"
            checked={s.enabled}
            onChange={(v) =>
              void run(
                () => put("/sandbox-grades", { enabled: v }),
                v ? "Requests are on" : "Requests are off; extra access was removed",
              )
            }
          />
          <Toggle
            label="Allow /dev/kvm with the Docker grade"
            checked={s.kvm}
            onChange={(v) =>
              void run(
                () => put("/sandbox-grades", { kvm: v }),
                v ? "/dev/kvm can be granted" : "/dev/kvm is off; sessions that had it were reset",
              )
            }
          />
        </div>
        <p className="muted">
          Switching a setting off removes the access it covered from every session that has it, at
          once. /dev/kvm only works when the Docker host has it (<code>ls /dev/kvm</code>).
        </p>
        {s.raised > 0 && (
          <div className="row">
            <span className="grow">
              {s.raised} {s.raised === 1 ? "session has" : "sessions have"} extra access.
            </span>
            <Button variant="danger" onClick={() => setConfirmAll(true)}>
              Remove all extra access
            </Button>
          </div>
        )}
      </Card>

      <Card title={`Requests from users${open.data ? ` (${open.data.length})` : ""}`}>
        {open.err && <Banner tone="danger">{open.err}</Banner>}
        {!open.data && !open.err && <Skeleton />}
        {open.data && open.data.length === 0 && (
          <EmptyState
            title="No requests waiting"
            hint="A user asks from the session screen; it shows up here."
          />
        )}
        {open.data && open.data.length > 0 && (
          <ul>
            {open.data.map((r) => (
              <li key={r.id} className="row">
                <span className="grow">
                  <strong>{r.title || r.session}</strong>{" "}
                  <span className="muted">
                    {r.user ?? "a user"}
                    {r.repo ? ` · ${r.repo}` : ""} · asks for {askText(r)} · {ago(r.created_at)}
                  </span>
                  <br />
                  <span>{r.reason}</span>
                </span>
                <Button
                  onClick={() => {
                    setReview(r);
                    setNote("");
                  }}
                >
                  Review
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Card>

      <Card title={`Sessions with extra access${granted.data ? ` (${granted.data.length})` : ""}`}>
        {granted.err && <Banner tone="danger">{granted.err}</Banner>}
        {!granted.data && !granted.err && <Skeleton />}
        {granted.data && granted.data.length === 0 && (
          <EmptyState title="None" hint="Every session is in a gVisor sandbox." />
        )}
        {granted.data && granted.data.length > 0 && (
          <ul>
            {granted.data.map((r) => (
              <li key={r.id} className="row">
                <span className="grow">
                  <strong>{r.title || r.session}</strong>{" "}
                  <span className="muted">
                    {r.user ?? "a user"}
                    {r.repo ? ` · ${r.repo}` : ""}
                  </span>{" "}
                  <Badge tone="warn">{r.granted_kvm ? "Docker + /dev/kvm" : "Docker"}</Badge>
                </span>
                <Button
                  variant="danger"
                  disabled={busy}
                  onClick={() =>
                    void run(
                      () => post(`/sessions/${encodeURIComponent(r.session)}/grade/revoke`),
                      "Extra access removed",
                    )
                  }
                >
                  Remove access
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Card>

      {review && (
        <Modal
          title="Review request"
          onClose={() => setReview(null)}
          actions={
            <>
              <Button variant="secondary" onClick={() => setReview(null)}>
                Cancel
              </Button>
              <Button
                variant="danger"
                disabled={busy}
                onClick={() =>
                  void run(
                    () => post(`/grade-requests/${encodeURIComponent(review.id)}/refuse`, { note }),
                    "Request refused",
                  )
                }
              >
                Refuse
              </Button>
              {review.kvm && (
                <Button
                  disabled={busy}
                  onClick={() =>
                    void run(
                      () =>
                        post(`/grade-requests/${encodeURIComponent(review.id)}/grant`, {
                          kvm: false,
                          note,
                        }),
                      "Granted without /dev/kvm",
                    )
                  }
                >
                  Grant without /dev/kvm
                </Button>
              )}
              <Button
                variant="primary"
                disabled={busy}
                onClick={() =>
                  void run(
                    () => post(`/grade-requests/${encodeURIComponent(review.id)}/grant`, { note }),
                    "Granted",
                  )
                }
              >
                {review.kvm ? "Grant with /dev/kvm" : "Grant"}
              </Button>
            </>
          }
        >
          <p>
            <strong>{review.user ?? "A user"}</strong> asks for {askText(review)} for the session{" "}
            <strong>{review.title || review.session}</strong>
            {review.repo ? ` (repository ${review.repo})` : ""}.
          </p>
          <p>
            <em>{review.reason}</em>
          </p>
          <Banner tone="warn">
            The session shares the host&apos;s kernel with every other container on this machine.
            Grant it only for a repository you trust.
          </Banner>
          <TextArea
            label="Note for the user (optional)"
            value={note}
            maxLength={500}
            onChange={(e) => setNote(e.target.value)}
          />
        </Modal>
      )}

      {confirmAll && (
        <Modal
          title="Remove all extra access?"
          onClose={() => setConfirmAll(false)}
          actions={
            <>
              <Button variant="secondary" onClick={() => setConfirmAll(false)}>
                Cancel
              </Button>
              <Button
                variant="danger"
                disabled={busy}
                onClick={() =>
                  void run(() => post("/sandbox-grades/revoke-all"), "All extra access removed")
                }
              >
                Remove all
              </Button>
            </>
          }
        >
          <p>
            Every session with the Docker grade stops working and loses its sandbox. Workspaces are
            kept; the next message starts a gVisor sandbox.
          </p>
        </Modal>
      )}
    </div>
  );
}
