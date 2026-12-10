"use client";

import { useQueryClient } from "@tanstack/react-query";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";

import { applyEvent, EVENT_TYPES, eventsUrl, parseEvent } from "@/lib/api";
import type { PulseEvent } from "@/lib/api/types";

export type LiveStatus = "connecting" | "open" | "reconnecting";

type Listener = (event: PulseEvent) => void;

interface LiveEventsValue {
  status: LiveStatus;
  /** Events received since the page opened, newest last (capped at 200). */
  recent: PulseEvent[];
  subscribe: (listener: Listener) => () => void;
}

const LiveEventsContext = createContext<LiveEventsValue | null>(null);

/**
 * One EventSource on GET /api/events for the whole app. Each event updates
 * the TanStack Query cache (applyEvent) and reaches every subscriber.
 * EventSource reconnects on its own after a drop.
 */
export function LiveEventsProvider({ children }: { children: ReactNode }) {
  const client = useQueryClient();
  const [status, setStatus] = useState<LiveStatus>("connecting");
  const [recent, setRecent] = useState<PulseEvent[]>([]);
  const listeners = useRef(new Set<Listener>());

  useEffect(() => {
    const source = new EventSource(eventsUrl());
    const onEvent = (message: MessageEvent<string>) => {
      const event = parseEvent(message.data);
      if (!event) return;
      applyEvent(client, event);
      setRecent((list) => [...list.slice(-199), event]);
      for (const listener of listeners.current) listener(event);
    };
    source.onopen = () => setStatus("open");
    source.onerror = () => setStatus("reconnecting");
    for (const type of EVENT_TYPES) source.addEventListener(type, onEvent);
    return () => {
      for (const type of EVENT_TYPES) {
        source.removeEventListener(type, onEvent);
      }
      source.close();
    };
  }, [client]);

  const value: LiveEventsValue = {
    status,
    recent,
    subscribe: (listener) => {
      listeners.current.add(listener);
      return () => {
        listeners.current.delete(listener);
      };
    },
  };

  return (
    <LiveEventsContext.Provider value={value}>
      {children}
    </LiveEventsContext.Provider>
  );
}

function useLiveContext(): LiveEventsValue {
  const value = useContext(LiveEventsContext);
  if (!value) {
    throw new Error("useLiveEvents must be used inside LiveEventsProvider");
  }
  return value;
}

/** The SSE connection state, for a status dot. */
export function useLiveStatus(): LiveStatus {
  return useLiveContext().status;
}

/**
 * Live events, optionally for one run. Returns the events seen since the
 * page opened and calls `onEvent` for each new one.
 */
export function useLiveEvents(
  options: { runId?: number; onEvent?: Listener } = {},
): PulseEvent[] {
  const { recent, subscribe } = useLiveContext();
  const { runId, onEvent } = options;
  const handler = useRef(onEvent);
  useEffect(() => {
    handler.current = onEvent;
  }, [onEvent]);

  useEffect(
    () =>
      subscribe((event) => {
        if (runId !== undefined && event.run_id !== runId) return;
        handler.current?.(event);
      }),
    [subscribe, runId],
  );

  return runId === undefined
    ? recent
    : recent.filter((event) => event.run_id === runId);
}
