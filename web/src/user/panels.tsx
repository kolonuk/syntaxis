// SPDX-License-Identifier: GPL-2.0-or-later
import { useCallback, useState, type RefObject } from "react";

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function write(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    /* storage unavailable: the choice is just not remembered */
  }
}

/** True on a phone-sized window, where the panels are a drawer and a sheet instead. */
export const isPhone = () =>
  typeof window !== "undefined" && !!window.matchMedia?.("(max-width: 860px)").matches;

/** A panel's width, kept between visits. */
export function usePanelWidth(key: string, min: number, max: number, fallback: number) {
  const clamp = useCallback((w: number) => Math.max(min, Math.min(max, Math.round(w))), [min, max]);
  const [width, setWidth] = useState(() => {
    const n = Number(read(key));
    return n > 0 ? clamp(n) : fallback;
  });
  const set = (w: number) => setWidth(clamp(w));
  const commit = (w: number) => write(key, String(clamp(w)));
  return { width, set, commit, min, max };
}

/** Whether a panel is minimised, kept between visits. */
export function useMinimised(key: string): [boolean, (v: boolean) => void] {
  const [v, setV] = useState(() => read(key) === "1");
  return [
    v,
    (next: boolean) => {
      setV(next);
      write(key, next ? "1" : "0");
    },
  ];
}

/**
 * The strip between a panel and the content beside it. Drag it, or use the arrow keys (shift for
 * bigger steps, Home and End for the largest and smallest). `side` is the side of the window the
 * panel is on.
 */
export function PanelResizer({
  label,
  side,
  size,
  box,
}: {
  label: string;
  side: "left" | "right";
  size: ReturnType<typeof usePanelWidth>;
  box: RefObject<HTMLElement | null>;
}) {
  const grows = side === "left" ? "ArrowRight" : "ArrowLeft";
  const shrinks = side === "left" ? "ArrowLeft" : "ArrowRight";
  return (
    <div
      className="panel-resizer"
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuemin={size.min}
      aria-valuemax={size.max}
      aria-valuenow={size.width}
      tabIndex={0}
      onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
      onPointerMove={(e) => {
        if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
        const r = box.current?.getBoundingClientRect();
        if (r) size.set(side === "left" ? e.clientX - r.left : r.right - e.clientX);
      }}
      onPointerUp={(e) => {
        e.currentTarget.releasePointerCapture(e.pointerId);
        size.commit(size.width);
      }}
      onKeyDown={(e) => {
        const step = e.shiftKey ? 80 : 20;
        const next =
          e.key === grows
            ? size.width + step
            : e.key === shrinks
              ? size.width - step
              : e.key === "Home"
                ? size.max
                : e.key === "End"
                  ? size.min
                  : null;
        if (next === null) return;
        e.preventDefault();
        size.set(next);
        size.commit(next);
      }}
    />
  );
}

/** What is left of a minimised panel: a thin strip at the window's edge that brings it back. */
export function Rail({
  side,
  label,
  onClick,
}: {
  side: "left" | "right";
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      className={`rail rail-${side}`}
      aria-label={label}
      title={label}
      onClick={onClick}
    >
      <span aria-hidden="true">{side === "left" ? "›" : "‹"}</span>
    </button>
  );
}
