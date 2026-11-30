// SPDX-License-Identifier: GPL-2.0-or-later
import { useCallback, useEffect, useState } from "react";
import { del, errText, get, post } from "../lib/api";
import { ago } from "../lib/format";
import { Badge, Banner, Button, Modal, Skeleton, TextArea, Toggle, useToast } from "../ui/ui";

interface GradeRequest {
  id: string;
  grade: string;
  kvm: boolean;
  reason: string;
  state: "open" | "granted" | "refused" | "withdrawn" | "revoked";
  note?: string;
  granted_kvm?: boolean;
  created_at: string;
}
interface GradeInfo {
  grade: string;
  kvm: boolean;
  enabled: boolean;
  kvm_enabled: boolean;
  requests: GradeRequest[];
}

/** The words for a grade: gVisor is the default, anything else is a grant. */
export function gradeLabel(grade: string | undefined, kvm: boolean | undefined): string {
  if (!grade || grade === "gvisor") return "gVisor";
  return kvm ? "Docker + /dev/kvm" : "Docker";
}

const STATE_TEXT: Record<GradeRequest["state"], string> = {
  open: "Waiting for your administrator",
  granted: "Granted",
  refused: "Refused",
  withdrawn: "Withdrawn",
  revoked: "Removed by your administrator",
};

/** Shown above a session that has more than the default sandbox. */
export function GradeBanner({ grade, kvm }: { grade?: string; kvm?: boolean }) {
  if (!grade || grade === "gvisor") return null;
  return (
    <Banner tone="warn">
      This session has extra sandbox access: the {gradeLabel(grade, kvm)} grade. Its sandbox shares
      the host&apos;s kernel, so only use it on a repository you trust. Your administrator can take
      the access away at any time.
    </Banner>
  );
}

/** Ask an administrator for more sandbox access for one session, and see how the request stands. */
export function SandboxAccessDialog({
  sessionId,
  onClose,
  onChanged,
}: {
  sessionId: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const toast = useToast();
  const base = `/sessions/${encodeURIComponent(sessionId)}`;
  const [info, setInfo] = useState<GradeInfo | null>(null);
  const [err, setErr] = useState("");
  const [kvm, setKvm] = useState(false);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => {
    get<GradeInfo>(`${base}/grade`)
      .then((i) => {
        setInfo(i);
        onChanged(); // a grant made while the dialog was closed shows in the banner
      })
      .catch((e) => setErr(errText(e)));
  }, [base, onChanged]);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- load once when the dialog opens
  useEffect(load, [sessionId]);

  const open = info?.requests.find((r) => r.state === "open");
  const latest = info?.requests.find((r) => r.state !== "open");

  async function submit() {
    setBusy(true);
    try {
      await post(`${base}/grade-requests`, { grade: "docker", kvm, reason: reason.trim() });
      toast("Request sent", "success");
      setReason("");
      load();
    } catch (x) {
      toast(errText(x), "error");
    } finally {
      setBusy(false);
    }
  }

  async function withdraw(id: string) {
    setBusy(true);
    try {
      await del(`${base}/grade-requests/${encodeURIComponent(id)}`);
      load();
    } catch (x) {
      toast(errText(x), "error");
    } finally {
      setBusy(false);
    }
  }

  const hasDocker = info !== null && info.grade !== "gvisor";
  const canAsk =
    info !== null && info.enabled && !open && (!hasDocker || (!info.kvm && info.kvm_enabled));

  return (
    <Modal
      title="Sandbox access"
      onClose={onClose}
      actions={
        <>
          <Button onClick={onClose}>Close</Button>
          {canAsk && (
            <Button
              variant="primary"
              disabled={busy || !reason.trim() || (hasDocker && !kvm)}
              onClick={() => void submit()}
            >
              Send request
            </Button>
          )}
        </>
      }
    >
      {err && <Banner tone="danger">{err}</Banner>}
      {!info && !err && <Skeleton />}
      {info && (
        <div className="stack">
          <p>
            This session runs in a <strong>{gradeLabel(info.grade, info.kvm)}</strong> sandbox.
            {!hasDocker &&
              " gVisor is the safest grade, but it cannot run Docker or a virtual machine inside. If your work needs that, ask your administrator for the Docker grade."}
          </p>
          {!info.enabled && (
            <Banner>
              Your administrator has not switched on requests for more sandbox access.
            </Banner>
          )}
          {open && (
            <Banner>
              <p>
                {STATE_TEXT.open}: you asked for the Docker grade
                {open.kvm ? " with /dev/kvm" : ""} {ago(open.created_at)}.
              </p>
              <Button disabled={busy} onClick={() => void withdraw(open.id)}>
                Withdraw the request
              </Button>
            </Banner>
          )}
          {!open && latest && (
            <p>
              <Badge tone={latest.state === "granted" ? "success" : "neutral"}>
                {STATE_TEXT[latest.state]}
              </Badge>{" "}
              {latest.note && <span>&ldquo;{latest.note}&rdquo;</span>}
            </p>
          )}
          {canAsk && (
            <>
              <p className="muted">
                The Docker grade is an ordinary container with the same limits and the same network
                rules, and no extra privileges or Docker socket. It shares the host&apos;s kernel,
                so an administrator decides whether to allow it. It stays until they remove it or
                you delete the session.
              </p>
              {info.kvm_enabled && (
                <Toggle
                  label="Also give it /dev/kvm (for fast virtual machines)"
                  checked={kvm}
                  onChange={setKvm}
                />
              )}
              <TextArea
                label="Why do you need it?"
                rows={4}
                maxLength={500}
                value={reason}
                onChange={(e) => setReason(e.target.value)}
              />
            </>
          )}
        </div>
      )}
    </Modal>
  );
}
