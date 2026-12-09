"use client";

import { motion, useInView, useReducedMotion } from "motion/react";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";

import { cn } from "@/lib/utils";

export type ServiceMapStatus = "healthy" | "warning" | "critical" | "idle";

export interface ServiceMapMetric {
  label: string;
  /** The number, drawn in the strong text color. */
  value: ReactNode;
  /** Text right after the value, drawn muted, such as "ms" or "k Reqs". */
  unit?: string;
}

export interface ServiceMapNode {
  id: string;
  /** The id of the node that sends this one its traffic. Leave it out on the root. */
  parent?: string;
  title: string;
  /** An icon before the title, drawn at 14px. */
  icon?: ReactNode;
  status?: ServiceMapStatus;
  /** Text in the status badge. Defaults to the status name. */
  statusLabel?: string;
  /** Label and value rows under the title. */
  metrics?: ServiceMapMetric[];
  /** The card's center, in percent of the map's width. */
  x: number;
  /** The card's center, in percent of the map's height. */
  y: number;
}

export interface ServiceMapProps {
  nodes: ServiceMapNode[];
  /** A small label in the top-left corner, such as when the numbers were read. */
  caption?: ReactNode;
  /**
   * Send a beam of light down each connection, from parent to child, while
   * the map is on screen.
   * @defaultValue true
   */
  animated?: boolean;
  /**
   * The narrowest width the map lays out at, in pixels. Below it, the map
   * scrolls sideways.
   * @defaultValue 520
   */
  minWidth?: number;
  /**
   * Names the map for screen readers.
   * @defaultValue "Service map"
   */
  ariaLabel?: string;
  className?: string;
}

const STATUS: Record<
  ServiceMapStatus,
  { label: string; dot: string; badge: string }
> = {
  healthy: {
    label: "Healthy",
    dot: "bg-success",
    badge:
      "border-success/25 bg-success/10 text-[color-mix(in_oklab,var(--color-success)_55%,var(--foreground))]",
  },
  warning: {
    label: "Warning",
    dot: "bg-warning",
    badge:
      "border-warning/30 bg-warning/10 text-[color-mix(in_oklab,var(--color-warning)_55%,var(--foreground))]",
  },
  critical: {
    label: "Critical",
    dot: "bg-destructive",
    badge: "border-destructive/25 bg-destructive/10 text-destructive",
  },
  idle: {
    label: "Idle",
    dot: "bg-muted-foreground",
    badge: "border-border bg-muted text-muted-foreground",
  },
};

interface Point {
  x: number;
  y: number;
}

interface Box {
  cx: number;
  cy: number;
  left: number;
  right: number;
  top: number;
  bottom: number;
}

interface Measured {
  width: number;
  height: number;
  cards: Record<string, { width: number; height: number }>;
  overflowing: boolean;
}

interface Edge {
  id: string;
  d: string;
  length: number;
  start: Point;
  end: Point;
}

/** How far below its parent a shared horizontal line runs, at most. */
const BUS_DROP = 16;
const CORNER_RADIUS = 8;

/** The beam is three strokes on one leading edge: a bright head and two fading tails. */
const BEAM = [
  { length: 56, width: 1.5, opacity: 0.12 },
  { length: 28, width: 1.5, opacity: 0.35 },
  { length: 10, width: 2, opacity: 1 },
];
const BEAM_TAIL = 56;
/** Pixels per second. */
const BEAM_SPEED = 120;

const distance = (a: Point, b: Point) => Math.hypot(b.x - a.x, b.y - a.y);

/** Drops repeated and collinear points, so every remaining corner is a real turn. */
function simplify(vertices: Point[]): Point[] {
  const out: Point[] = [];
  for (const point of vertices) {
    const last = out.at(-1);
    if (last && distance(last, point) < 0.5) {
      continue;
    }
    const prev = out.at(-2);
    if (
      prev &&
      last &&
      ((Math.abs(prev.x - last.x) < 0.5 && Math.abs(last.x - point.x) < 0.5) ||
        (Math.abs(prev.y - last.y) < 0.5 && Math.abs(last.y - point.y) < 0.5))
    ) {
      out[out.length - 1] = point;
    } else {
      out.push(point);
    }
  }
  return out;
}

/** A path through right-angle vertices with rounded corners, and its length. */
function roundedPath(vertices: Point[]) {
  const points = simplify(vertices);
  const first = points[0] as Point;
  const d = [`M${first.x} ${first.y}`];
  let length = 0;
  for (let i = 1; i < points.length; i++) {
    length += distance(points[i - 1] as Point, points[i] as Point);
  }
  for (let i = 1; i < points.length - 1; i++) {
    const prev = points[i - 1] as Point;
    const corner = points[i] as Point;
    const next = points[i + 1] as Point;
    const r = Math.min(
      CORNER_RADIUS,
      distance(prev, corner) / 2,
      distance(corner, next) / 2,
    );
    const towards = (to: Point) => {
      const span = distance(corner, to) || 1;
      return {
        x: corner.x + ((to.x - corner.x) / span) * r,
        y: corner.y + ((to.y - corner.y) / span) * r,
      };
    };
    const enter = towards(prev);
    const exit = towards(next);
    d.push(
      `L${enter.x} ${enter.y}`,
      `Q${corner.x} ${corner.y} ${exit.x} ${exit.y}`,
    );
  }
  const last = points.at(-1) as Point;
  d.push(`L${last.x} ${last.y}`);
  return { d: d.join(" "), length, start: first, end: last };
}

function sameMeasure(a: Measured, b: Measured) {
  const ids = Object.keys(b.cards);
  return (
    a.width === b.width &&
    a.height === b.height &&
    a.overflowing === b.overflowing &&
    ids.length === Object.keys(a.cards).length &&
    ids.every(
      (id) =>
        a.cards[id]?.width === b.cards[id]?.width &&
        a.cards[id]?.height === b.cards[id]?.height,
    )
  );
}

function cardBox(node: ServiceMapNode, measured: Measured): Box | undefined {
  const size = measured.cards[node.id];
  if (!size) {
    return;
  }
  const cx = (node.x / 100) * measured.width;
  const cy = (node.y / 100) * measured.height;
  return {
    cx,
    cy,
    left: cx - size.width / 2,
    right: cx + size.width / 2,
    top: cy - size.height / 2,
    bottom: cy + size.height / 2,
  };
}

/** Each node with a parent on the map, with both cards' boxes. */
function connections(nodes: ServiceMapNode[], measured: Measured) {
  const boxes = new Map<string, Box>();
  for (const node of nodes) {
    const box = cardBox(node, measured);
    if (box) {
      boxes.set(node.id, box);
    }
  }
  return nodes.flatMap((node) => {
    const parent = node.parent ? boxes.get(node.parent) : undefined;
    const child = boxes.get(node.id);
    return node.parent && parent && child
      ? [{ id: node.id, parentId: node.parent, parent, child }]
      : [];
  });
}

/**
 * One connection per child. A child below its parent hangs off a horizontal
 * line shared with its siblings; a child beside its parent is met side to side.
 */
function buildEdges(nodes: ServiceMapNode[], measured: Measured): Edge[] {
  const links = connections(nodes, measured);

  // Siblings share one horizontal line, as high as the nearest child allows.
  const busY = new Map<string, number>();
  for (const { parentId, parent, child } of links) {
    if (child.top > parent.bottom) {
      const y =
        parent.bottom + Math.min(BUS_DROP, (child.top - parent.bottom) / 2);
      busY.set(parentId, Math.min(busY.get(parentId) ?? y, y));
    }
  }

  return links.map(({ id, parentId, parent, child }) => {
    if (child.top > parent.bottom) {
      const y = busY.get(parentId) ?? parent.bottom;
      return {
        id,
        ...roundedPath([
          { x: parent.cx, y: parent.bottom },
          { x: parent.cx, y },
          { x: child.cx, y },
          { x: child.cx, y: child.top },
        ]),
      };
    }
    const toRight = child.cx >= parent.cx;
    const from = { x: toRight ? parent.right : parent.left, y: parent.cy };
    const to = { x: toRight ? child.left : child.right, y: child.cy };
    const midX = (from.x + to.x) / 2;
    return {
      id,
      ...roundedPath([from, { x: midX, y: from.y }, { x: midX, y: to.y }, to]),
    };
  });
}

function Beam({
  edge,
  delay,
  glow,
}: {
  edge: Edge;
  delay: number;
  glow: string;
}) {
  const travel = edge.length + BEAM_TAIL;
  const transition = {
    delay,
    duration: travel / BEAM_SPEED,
    ease: "linear" as const,
    repeat: Number.POSITIVE_INFINITY,
    repeatDelay: 1.4,
  };
  return (
    <g className="text-foreground">
      {BEAM.map((layer) => (
        <motion.path
          animate={{ strokeDashoffset: layer.length - travel }}
          d={edge.d}
          filter={layer.length === 10 ? `url(#${glow})` : undefined}
          initial={{ strokeDashoffset: layer.length }}
          key={layer.length}
          stroke="currentColor"
          strokeDasharray={`${layer.length} ${travel + 100}`}
          strokeOpacity={layer.opacity}
          strokeWidth={layer.width}
          transition={transition}
        />
      ))}
    </g>
  );
}

function StatusBadge({
  status,
  label,
}: {
  status: ServiceMapStatus;
  label?: string;
}) {
  const style = STATUS[status];
  return (
    <span
      className={cn(
        "ml-auto inline-flex shrink-0 items-center gap-1 rounded-full border px-1.5 py-px font-medium text-[10px] leading-4",
        style.badge,
      )}
    >
      <span
        aria-hidden="true"
        className={cn("size-1.5 rounded-full", style.dot)}
      />
      {label ?? style.label}
    </span>
  );
}

/**
 * A root service and the services it sends traffic to, as cards on a dotted
 * canvas joined by right-angle lines. Each card carries a status badge and
 * label and value rows, and a beam of light runs down every line.
 */
export function ServiceMap({
  nodes,
  caption,
  animated = true,
  minWidth = 520,
  ariaLabel = "Service map",
  className,
}: ServiceMapProps) {
  const scrollerRef = useRef<HTMLElement>(null);
  const canvasRef = useRef<HTMLDivElement>(null);
  const cardsRef = useRef(new Map<string, HTMLLIElement>());
  const refCallbacks = useRef(
    new Map<string, (card: HTMLLIElement | null) => void>(),
  );
  const observerRef = useRef<ResizeObserver | null>(null);
  const glowId = `${useId().replace(/[^a-zA-Z0-9_-]/g, "")}-glow`;
  const [measured, setMeasured] = useState<Measured | null>(null);
  // The server never knows the reader's motion setting, and the lines are
  // only drawn after measuring, so nothing here can differ on hydration.
  const reduceMotion = useReducedMotion() ?? false;
  const onScreen = useInView(scrollerRef, { amount: 0.2 });

  const measure = useCallback(() => {
    const canvas = canvasRef.current;
    const scroller = scrollerRef.current;
    if (!(canvas && scroller)) {
      return;
    }
    const cards: Measured["cards"] = {};
    for (const [id, card] of cardsRef.current) {
      cards[id] = { width: card.offsetWidth, height: card.offsetHeight };
    }
    const next: Measured = {
      width: canvas.clientWidth,
      height: canvas.clientHeight,
      cards,
      overflowing: scroller.scrollWidth > scroller.clientWidth + 1,
    };
    setMeasured((current) =>
      current && sameMeasure(current, next) ? current : next,
    );
  }, []);

  useEffect(() => {
    const observer = new ResizeObserver(measure);
    observerRef.current = observer;
    for (const element of [scrollerRef.current, canvasRef.current]) {
      if (element) {
        observer.observe(element);
      }
    }
    for (const card of cardsRef.current.values()) {
      observer.observe(card);
    }
    return () => {
      observer.disconnect();
      observerRef.current = null;
    };
  }, [measure]);

  // One stable ref per card, so React attaches it once. Cards added later are
  // watched as they mount, so the lines follow them.
  const cardRef = (id: string) => {
    let callback = refCallbacks.current.get(id);
    if (!callback) {
      callback = (card: HTMLLIElement | null) => {
        const previous = cardsRef.current.get(id);
        if (previous && previous !== card) {
          observerRef.current?.unobserve(previous);
          cardsRef.current.delete(id);
        }
        if (card) {
          cardsRef.current.set(id, card);
          observerRef.current?.observe(card);
        }
      };
      refCallbacks.current.set(id, callback);
    }
    return callback;
  };

  const edges = useMemo(
    () => (measured ? buildEdges(nodes, measured) : []),
    [nodes, measured],
  );
  const titles = new Map(nodes.map((node) => [node.id, node.title]));
  const live = animated && !reduceMotion && onScreen;

  return (
    <section
      aria-label={ariaLabel}
      className={cn(
        "relative h-80 overflow-x-auto overflow-y-hidden rounded-lg border bg-background outline-none focus-visible:ring-2 focus-visible:ring-ring",
        className,
      )}
      ref={scrollerRef}
      tabIndex={measured?.overflowing ? 0 : undefined}
    >
      <div className="relative h-full" ref={canvasRef} style={{ minWidth }}>
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 bg-[radial-gradient(circle,color-mix(in_oklch,var(--foreground)_14%,transparent)_1px,transparent_0)] bg-size-[14px_14px]"
        />

        {caption ? (
          <p className="absolute top-2.5 left-2.5 rounded-md border bg-card px-2 py-1 text-[11px] text-muted-foreground shadow-xs">
            {caption}
          </p>
        ) : null}

        {edges.length > 0 ? (
          <motion.svg
            animate={{ opacity: 1 }}
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 size-full overflow-visible"
            fill="none"
            initial={{ opacity: 0 }}
            transition={{ duration: 0.4 }}
          >
            <defs>
              <filter
                height="300%"
                id={glowId}
                width="300%"
                x="-100%"
                y="-100%"
              >
                <feGaussianBlur result="blur" stdDeviation="2" />
                <feMerge>
                  <feMergeNode in="blur" />
                  <feMergeNode in="SourceGraphic" />
                </feMerge>
              </filter>
            </defs>
            <g className="stroke-muted-foreground/40" strokeWidth={1}>
              {edges.map((edge) => (
                <path d={edge.d} key={edge.id} />
              ))}
            </g>
            {live
              ? edges.map((edge, index) => (
                  <Beam
                    delay={index * 0.45}
                    edge={edge}
                    glow={glowId}
                    key={edge.id}
                  />
                ))
              : null}
            <g className="fill-muted-foreground">
              {edges.flatMap((edge) => [
                <circle
                  cx={edge.start.x}
                  cy={edge.start.y}
                  key={`${edge.id}-start`}
                  r={2}
                />,
                <circle
                  cx={edge.end.x}
                  cy={edge.end.y}
                  key={`${edge.id}-end`}
                  r={2}
                />,
              ])}
            </g>
          </motion.svg>
        ) : null}

        <ul className="absolute inset-0">
          {nodes.map((node) => (
            <li
              className="absolute w-max min-w-40 max-w-60 -translate-x-1/2 -translate-y-1/2 rounded-lg border bg-card p-1 text-card-foreground shadow-xs"
              key={node.id}
              ref={cardRef(node.id)}
              style={{ left: `${node.x}%`, top: `${node.y}%` }}
            >
              <div className="flex min-w-0 items-center gap-1.5 px-1.5 py-1">
                {node.icon ? (
                  <span
                    aria-hidden="true"
                    className="flex size-3.5 shrink-0 items-center justify-center text-muted-foreground [&_svg]:size-3.5"
                  >
                    {node.icon}
                  </span>
                ) : null}
                <p className="min-w-0 truncate font-medium text-xs">
                  {node.title}
                  {node.parent && titles.has(node.parent) ? (
                    <span className="sr-only">
                      , receives traffic from {titles.get(node.parent)}
                    </span>
                  ) : null}
                </p>
                {node.status ? (
                  <StatusBadge label={node.statusLabel} status={node.status} />
                ) : null}
              </div>
              {node.metrics?.length ? (
                <dl className="mt-0.5 divide-y rounded-md border bg-muted/40">
                  {node.metrics.map((metric) => (
                    <div
                      className="flex items-baseline justify-between gap-4 px-2 py-1.5 text-[11px]"
                      key={metric.label}
                    >
                      <dt className="truncate text-muted-foreground">
                        {metric.label}
                      </dt>
                      <dd className="shrink-0 font-mono tabular-nums">
                        <span className="font-semibold text-foreground">
                          {metric.value}
                        </span>
                        {metric.unit ? (
                          <span className="text-muted-foreground">
                            {metric.unit}
                          </span>
                        ) : null}
                      </dd>
                    </div>
                  ))}
                </dl>
              ) : null}
            </li>
          ))}
        </ul>
      </div>
    </section>
  );
}
