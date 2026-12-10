"use client";

import {
  type ButtonHTMLAttributes,
  type MouseEvent,
  type PointerEvent,
  type RefObject,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";

import { cn } from "@/lib/utils";

export interface PixelPromptButtonProps
  extends Omit<
    ButtonHTMLAttributes<HTMLButtonElement>,
    "children" | "onCopy" | "prompt"
  > {
  /**
   * The prompt to copy, or a function that writes it. A function may return
   * a promise; the pixels twinkle until it settles.
   */
  prompt: string | (() => string | Promise<string>);
  /**
   * The label at rest.
   * @defaultValue "Copy prompt"
   */
  label?: string;
  /**
   * The label while the prompt is written.
   * @defaultValue "Writing prompt"
   */
  writingLabel?: string;
  /**
   * The label once the prompt is on the clipboard.
   * @defaultValue "Copied"
   */
  copiedLabel?: string;
  /**
   * The label when the clipboard refuses the prompt.
   * @defaultValue "Couldn't copy"
   */
  failedLabel?: string;
  /**
   * The look: a solid pill, an outlined one, or a soft gray one.
   * @defaultValue "ink"
   */
  variant?: "ink" | "outline" | "soft";
  /** @defaultValue "md" */
  size?: "sm" | "md" | "lg";
  /**
   * The icon before the label at rest.
   * @defaultValue "copy"
   */
  icon?: "copy" | "sparkle";
  /**
   * The shortest time the pixels twinkle, in milliseconds, so a prompt that
   * is ready at once still reads as written.
   * @defaultValue 900
   */
  writeMs?: number;
  /**
   * How long the check stays before the button resets, in milliseconds.
   * @defaultValue 1800
   */
  resetMs?: number;
  /**
   * The distance between pixels, in CSS pixels.
   * @defaultValue 5
   */
  pitch?: number;
  /** Called with the prompt once it is on the clipboard. */
  onCopied?: (prompt: string) => void;
}

type Phase = "idle" | "writing" | "copied" | "failed";

const SIZES = {
  sm: "h-9 gap-2 px-4 text-[13px]",
  md: "h-11 gap-2.5 px-5 text-sm",
  lg: "h-13 gap-3 px-6 text-[15px]",
} as const;

const VARIANTS = {
  ink: "bg-foreground text-background",
  outline:
    "border border-foreground/20 bg-background text-foreground hover:border-foreground/35",
  soft: "bg-muted text-foreground",
} as const;

/** How faint a pixel is at rest, and how far the pointer's glow reaches. */
const BASE = 0.1;
const GLOW_RADIUS = 46;
/** Ripple speed in CSS pixels a second, and the ring's half width. */
const RIPPLE_SPEED = 240;
const RIPPLE_WIDTH = 9;

interface Ripple {
  x: number;
  y: number;
  t: number;
  strength: number;
}

/** How lit a pixel at (x, y) should be: the pointer's glow plus every ring. */
function lightAt(
  pointer: { x: number; y: number } | null,
  ripples: Ripple[],
  x: number,
  y: number,
  reach: number,
) {
  let target = 0;
  if (pointer) {
    const d = Math.hypot(x - pointer.x, y - pointer.y);
    target = Math.max(0, 1 - d / GLOW_RADIUS) ** 1.6 * 0.8;
  }
  for (const ripple of ripples) {
    const travelled = ripple.t * RIPPLE_SPEED;
    const ring = Math.hypot(x - ripple.x, y - ripple.y) - travelled;
    const fade = Math.max(0, 1 - travelled / (reach + 20));
    target +=
      Math.exp(-(ring * ring) / (RIPPLE_WIDTH * RIPPLE_WIDTH)) *
      fade *
      ripple.strength;
  }
  return target;
}

/** Moves every ring outward and drops the ones past the far corner. */
function ageRipples(ripples: Ripple[], dt: number, reach: number) {
  for (const ripple of ripples) {
    ripple.t += dt;
  }
  return ripples.filter((r) => r.t * RIPPLE_SPEED < reach + 20);
}

/** Light comes on fast and fades slowly. */
function approach(level: number, target: number, dt: number) {
  return target > level
    ? level + (target - level) * Math.min(1, dt * 18)
    : Math.max(target, level - dt * 1.7);
}

/** Whether the reader asked for reduced motion, read straight from the browser. */
function prefersReducedMotion() {
  return (
    typeof window !== "undefined" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

/**
 * The pixel field behind the label: a grid of tiny squares on a canvas that
 * glow near the pointer, ring out from a press, and twinkle on demand. The
 * frame loop runs only while something is moving.
 */
function usePixelField(
  canvasRef: RefObject<HTMLCanvasElement | null>,
  hostRef: RefObject<HTMLElement | null>,
  pitch: number,
) {
  const state = useRef({
    w: 0,
    h: 0,
    cols: 0,
    rows: 0,
    ox: 0,
    oy: 0,
    level: new Float32Array(0),
    pointer: null as { x: number; y: number } | null,
    ripples: [] as Ripple[],
    twinkle: false,
    frame: 0,
    last: 0,
    color: "currentColor",
    still: false,
  });

  const draw = useCallback(() => {
    const s = state.current;
    const ctx = canvasRef.current?.getContext("2d");
    if (!ctx) {
      return;
    }
    const size = Math.max(1.5, pitch * 0.42);
    ctx.clearRect(0, 0, s.w, s.h);
    ctx.fillStyle = s.color;
    for (let r = 0; r < s.rows; r++) {
      for (let c = 0; c < s.cols; c++) {
        const level = s.level[r * s.cols + c] ?? 0;
        ctx.globalAlpha = Math.min(1, BASE + level * 0.9);
        ctx.fillRect(s.ox + c * pitch, s.oy + r * pitch, size, size);
      }
    }
    ctx.globalAlpha = 1;
  }, [canvasRef, pitch]);

  const tick = useCallback(
    (now: number) => {
      const s = state.current;
      const dt = Math.min(0.05, (now - s.last) / 1000 || 0.016);
      s.last = now;
      const reach = Math.hypot(s.w, s.h);
      s.ripples = ageRipples(s.ripples, dt, reach);
      let busy = s.ripples.length > 0 || s.twinkle || s.pointer !== null;
      for (let r = 0; r < s.rows; r++) {
        for (let c = 0; c < s.cols; c++) {
          const i = r * s.cols + c;
          const x = s.ox + c * pitch;
          const y = s.oy + r * pitch;
          const target = lightAt(s.pointer, s.ripples, x, y, reach);
          if (s.twinkle && Math.random() < dt * 1.6) {
            s.level[i] = 1;
          }
          const next = approach(s.level[i] ?? 0, target, dt);
          s.level[i] = next;
          if (next > target + 0.01) {
            busy = true;
          }
        }
      }
      draw();
      s.frame = busy ? window.requestAnimationFrame(tick) : 0;
    },
    [draw, pitch],
  );

  const wake = useCallback(() => {
    const s = state.current;
    if (s.still || s.frame) {
      return;
    }
    if (hostRef.current) {
      s.color = getComputedStyle(hostRef.current).color;
    }
    s.last = performance.now();
    s.frame = window.requestAnimationFrame(tick);
  }, [hostRef, tick]);

  // Size the canvas to the button, sharp on high-density screens.
  useEffect(() => {
    const host = hostRef.current;
    const canvas = canvasRef.current;
    if (!(host && canvas)) {
      return;
    }
    const s = state.current;
    s.still = prefersReducedMotion();
    const resize = () => {
      const dpr = window.devicePixelRatio || 1;
      s.w = host.clientWidth;
      s.h = host.clientHeight;
      canvas.width = Math.round(s.w * dpr);
      canvas.height = Math.round(s.h * dpr);
      canvas.getContext("2d")?.setTransform(dpr, 0, 0, dpr, 0, 0);
      s.cols = Math.max(1, Math.floor(s.w / pitch));
      s.rows = Math.max(1, Math.floor(s.h / pitch));
      s.ox = (s.w - (s.cols - 1) * pitch) / 2 - pitch * 0.21;
      s.oy = (s.h - (s.rows - 1) * pitch) / 2 - pitch * 0.21;
      s.level = new Float32Array(s.cols * s.rows);
      s.color = getComputedStyle(host).color;
      draw();
    };
    const observer = new ResizeObserver(resize);
    observer.observe(host);
    resize();
    // Redraw in the new color when the theme changes.
    const themes = new MutationObserver(() => {
      s.color = getComputedStyle(host).color;
      draw();
    });
    themes.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["class", "style", "data-theme"],
    });
    return () => {
      observer.disconnect();
      themes.disconnect();
      window.cancelAnimationFrame(s.frame);
      s.frame = 0;
    };
  }, [canvasRef, hostRef, pitch, draw]);

  return {
    point(x: number, y: number) {
      state.current.pointer = { x, y };
      wake();
    },
    leave() {
      state.current.pointer = null;
      wake();
    },
    ripple(x: number, y: number, strength = 1) {
      state.current.ripples.push({ x, y, t: 0, strength });
      wake();
    },
    twinkle(on: boolean) {
      state.current.twinkle = on;
      wake();
    },
    center() {
      return { x: state.current.w / 2, y: state.current.h / 2 };
    },
  };
}

/**
 * A pill button made of tiny pixels. They light up around the pointer and
 * ring out from a press; while the prompt is written they twinkle, then the
 * prompt goes to the clipboard and a check swaps in before the button resets.
 */
export function PixelPromptButton({
  prompt,
  label = "Copy prompt",
  writingLabel = "Writing prompt",
  copiedLabel = "Copied",
  failedLabel = "Couldn't copy",
  variant = "ink",
  size = "md",
  icon = "copy",
  writeMs = 900,
  resetMs = 1800,
  pitch = 5,
  onCopied,
  className,
  disabled,
  onClick,
  onPointerMove,
  onPointerLeave,
  ...props
}: PixelPromptButtonProps) {
  const buttonRef = useRef<HTMLButtonElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const field = usePixelField(canvasRef, buttonRef, pitch);
  const [phase, setPhase] = useState<Phase>("idle");
  const alive = useRef(true);
  const timer = useRef(0);

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
      window.clearTimeout(timer.current);
    };
  }, []);

  const run = async (from: { x: number; y: number }) => {
    if (phase === "writing") {
      return;
    }
    window.clearTimeout(timer.current);
    field.ripple(from.x, from.y);
    setPhase("writing");
    field.twinkle(true);
    const started = performance.now();
    let next: Phase = "failed";
    try {
      const text = typeof prompt === "function" ? await prompt() : prompt;
      const wait = writeMs - (performance.now() - started);
      if (wait > 0) {
        await new Promise((resolve) => window.setTimeout(resolve, wait));
      }
      await navigator.clipboard.writeText(text);
      next = "copied";
      onCopied?.(text);
    } catch {
      next = "failed";
    }
    if (!alive.current) {
      return;
    }
    field.twinkle(false);
    const c = field.center();
    field.ripple(c.x, c.y, next === "copied" ? 0.9 : 0.4);
    setPhase(next);
    timer.current = window.setTimeout(() => {
      if (alive.current) {
        setPhase("idle");
      }
    }, resetMs);
  };

  const handleClick = (event: MouseEvent<HTMLButtonElement>) => {
    onClick?.(event);
    if (event.defaultPrevented) {
      return;
    }
    // A keyboard press has no pointer position, so it rings from the center.
    const rect = event.currentTarget.getBoundingClientRect();
    const from =
      event.detail === 0
        ? field.center()
        : { x: event.clientX - rect.left, y: event.clientY - rect.top };
    run(from).catch(() => undefined);
  };

  const labels: { id: Phase; text: string }[] = [
    { id: "idle", text: label },
    { id: "writing", text: writingLabel },
    { id: "copied", text: copiedLabel },
    { id: "failed", text: failedLabel },
  ];

  return (
    <button
      aria-busy={phase === "writing" || undefined}
      className={cn(
        "group/pixel relative isolate inline-flex shrink-0 items-center justify-center overflow-hidden rounded-full font-medium outline-none transition-[transform,box-shadow,border-color] duration-150 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background active:scale-[0.97] disabled:pointer-events-none disabled:opacity-50 motion-reduce:transition-none motion-reduce:active:scale-100",
        SIZES[size],
        VARIANTS[variant],
        className,
      )}
      disabled={disabled}
      onClick={handleClick}
      onPointerLeave={(event: PointerEvent<HTMLButtonElement>) => {
        onPointerLeave?.(event);
        field.leave();
      }}
      onPointerMove={(event: PointerEvent<HTMLButtonElement>) => {
        onPointerMove?.(event);
        const rect = event.currentTarget.getBoundingClientRect();
        field.point(event.clientX - rect.left, event.clientY - rect.top);
      }}
      ref={buttonRef}
      type="button"
      {...props}
    >
      <span
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 -z-10"
      >
        <canvas className="block size-full" ref={canvasRef} />
      </span>
      <span aria-hidden="true" className="relative size-4 shrink-0">
        <StateIcon icon={icon} phase={phase} />
      </span>
      {/* Every label sits in one cell, so the button never changes width. */}
      <span aria-hidden="true" className="grid">
        {labels.map((item) => (
          <span
            className={cn(
              "col-start-1 row-start-1 whitespace-nowrap text-left transition-[opacity,translate] duration-200 motion-reduce:transition-none",
              item.id === phase
                ? "translate-y-0 opacity-100"
                : "pointer-events-none translate-y-1 opacity-0",
            )}
            key={item.id}
          >
            {item.text}
          </span>
        ))}
      </span>
      <span className="sr-only">
        {labels.find((item) => item.id === phase)?.text}
      </span>
      <span aria-live="polite" className="sr-only">
        {phase === "copied" ? "Prompt copied" : ""}
        {phase === "failed" ? "The prompt could not be copied" : ""}
      </span>
    </button>
  );
}

/** The icon for the current phase, crossfading between them. */
function StateIcon({
  icon,
  phase,
}: {
  icon: "copy" | "sparkle";
  phase: Phase;
}) {
  const rest = phase === "idle" || phase === "failed";
  const show = (on: boolean) =>
    cn(
      "absolute inset-0 size-4 transition-[opacity,scale,rotate] duration-200 motion-reduce:transition-none",
      on ? "scale-100 opacity-100" : "scale-50 opacity-0",
    );
  return (
    <>
      <svg
        aria-hidden="true"
        className={show(rest && icon === "copy")}
        fill="none"
        stroke="currentColor"
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth={1.8}
        viewBox="0 0 16 16"
      >
        <rect height={9} rx={2} width={9} x={5} y={5} />
        <path d="M11 5V3.5A1.5 1.5 0 0 0 9.5 2h-6A1.5 1.5 0 0 0 2 3.5v6A1.5 1.5 0 0 0 3.5 11H5" />
      </svg>
      <svg
        aria-hidden="true"
        className={cn(
          show(phase === "writing" || (rest && icon === "sparkle")),
          phase === "writing" &&
            "animate-spin [animation-duration:2.4s] motion-reduce:animate-none",
        )}
        fill="currentColor"
        viewBox="0 0 16 16"
      >
        <path d="M8 1.5c.4 2.9 1.6 4.1 4.5 4.5-2.9.4-4.1 1.6-4.5 4.5-.4-2.9-1.6-4.1-4.5-4.5 2.9-.4 4.1-1.6 4.5-4.5Z" />
        <path d="M12.5 10c.2 1.3.7 1.8 2 2-1.3.2-1.8.7-2 2-.2-1.3-.7-1.8-2-2 1.3-.2 1.8-.7 2-2Z" />
      </svg>
      <svg
        aria-hidden="true"
        className={show(phase === "copied")}
        fill="none"
        stroke="currentColor"
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth={2}
        viewBox="0 0 16 16"
      >
        <path d="m3 8.5 3.2 3L13 4.5" />
      </svg>
    </>
  );
}
