import type { QueryClient, QueryKey } from "@tanstack/react-query";

import { keys } from "./keys";
import type {
  CrawlJob,
  EventType,
  JobStatus,
  PulseEvent,
  RunDetailResponse,
  RunJobsResponse,
  RunStatus,
} from "./types";

export const EVENT_TYPES: EventType[] = [
  "run_status",
  "job_status",
  "counters",
  "quota",
  "breaker",
  "llm",
];

/** Parses one SSE data payload; null when it is not a Pulse event. */
export function parseEvent(data: string): PulseEvent | null {
  try {
    const value = JSON.parse(data) as Partial<PulseEvent>;
    if (!value || typeof value.type !== "string") return null;
    if (!EVENT_TYPES.includes(value.type as EventType)) return null;
    return value as PulseEvent;
  } catch {
    return null;
  }
}

/** Applies a job_status event to a cached jobs list (pure). */
export function patchJobs(
  data: RunJobsResponse | undefined,
  event: PulseEvent,
): RunJobsResponse | undefined {
  if (!data || event.job_id === undefined || !event.status) return data;
  let changed = false;
  const jobs = data.jobs.map((job): CrawlJob => {
    if (job.id !== event.job_id) return job;
    changed = true;
    return {
      ...job,
      status: event.status as JobStatus,
      error: event.error ?? job.error,
    };
  });
  return changed ? { ...data, jobs } : data;
}

/** Applies a run_status event to a cached run detail (pure). */
export function patchRun(
  data: RunDetailResponse | undefined,
  event: PulseEvent,
): RunDetailResponse | undefined {
  if (!data || !event.status || data.run.id !== event.run_id) return data;
  return { ...data, run: { ...data.run, status: event.status as RunStatus } };
}

/**
 * Which cached queries an event makes stale. Exported for tests; the live
 * hook invalidates each of these prefixes.
 */
export function staleKeys(event: PulseEvent): QueryKey[] {
  const out: QueryKey[] = [];
  switch (event.type) {
    case "run_status":
      out.push(keys.runs, keys.stats, keys.exceptions, keys.items);
      break;
    case "job_status":
    case "counters":
      if (event.run_id !== undefined) out.push(keys.run(event.run_id));
      out.push(keys.runsList(), keys.stats, keys.rails, keys.quotas);
      if (event.type === "job_status") out.push(keys.exceptions);
      if (event.type === "counters") out.push(keys.items);
      break;
    case "quota":
    case "breaker":
      out.push(keys.quotas, keys.rails, keys.exceptions);
      break;
    case "llm":
      out.push(keys.budget, keys.stats, keys.rails, keys.restaurants);
      out.push(keys.mentions, keys.reviewQueue);
      break;
  }
  return out;
}

/** Updates the TanStack Query cache for one live event. */
export function applyEvent(client: QueryClient, event: PulseEvent): void {
  if (event.run_id !== undefined) {
    const runId = event.run_id;
    if (event.type === "job_status") {
      client.setQueryData<RunJobsResponse>(keys.runJobs(runId), (data) =>
        patchJobs(data, event),
      );
    }
    if (event.type === "run_status") {
      client.setQueryData<RunDetailResponse>(keys.run(runId), (data) =>
        patchRun(data, event),
      );
    }
  }
  for (const queryKey of staleKeys(event)) {
    void client.invalidateQueries({ queryKey });
  }
}
