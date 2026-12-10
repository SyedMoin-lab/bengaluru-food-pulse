import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";

import { keys } from "./keys";
import { applyEvent, parseEvent, patchJobs, patchRun, staleKeys } from "./live";
import type { RunDetailResponse, RunJobsResponse } from "./types";

const jobs: RunJobsResponse = {
  run_id: 1,
  jobs: [
    {
      id: 10,
      run_id: 1,
      target_id: 1,
      river_job_id: 2,
      status: "queued",
      attempts: 0,
      items_new: 0,
      items_updated: 0,
      quota_used: 0,
      error: null,
      created_at: "2026-12-09T18:02:14Z",
      started_at: null,
      finished_at: null,
    },
  ],
};

describe("parseEvent", () => {
  it("accepts Pulse events and rejects anything else", () => {
    expect(
      parseEvent('{"type":"job_status","run_id":1,"job_id":10,"status":"running","at":"x"}'),
    ).toMatchObject({ type: "job_status", job_id: 10 });
    expect(parseEvent('{"type":"other"}')).toBeNull();
    expect(parseEvent("not json")).toBeNull();
    expect(parseEvent("null")).toBeNull();
  });
});

describe("patchJobs", () => {
  it("moves a job to the event's status", () => {
    const out = patchJobs(jobs, {
      type: "job_status",
      run_id: 1,
      job_id: 10,
      status: "running",
      at: "x",
    });
    expect(out?.jobs[0]?.status).toBe("running");
    expect(jobs.jobs[0]?.status).toBe("queued");
  });

  it("keeps the same object when nothing matches", () => {
    const event = { type: "job_status" as const, job_id: 99, status: "failed", at: "x" };
    expect(patchJobs(jobs, event)).toBe(jobs);
    expect(patchJobs(undefined, event)).toBeUndefined();
  });

  it("records the error a job failed with", () => {
    const out = patchJobs(jobs, {
      type: "job_status",
      job_id: 10,
      status: "failed",
      error: "HTTP 500",
      at: "x",
    });
    expect(out?.jobs[0]).toMatchObject({ status: "failed", error: "HTTP 500" });
  });
});

describe("patchRun", () => {
  const detail = {
    run: { id: 1, status: "running" },
    job_counts: {},
  } as unknown as RunDetailResponse;

  it("updates only the matching run", () => {
    expect(
      patchRun(detail, { type: "run_status", run_id: 1, status: "succeeded", at: "x" })?.run
        .status,
    ).toBe("succeeded");
    expect(
      patchRun(detail, { type: "run_status", run_id: 2, status: "failed", at: "x" }),
    ).toBe(detail);
  });
});

describe("staleKeys and applyEvent", () => {
  it("marks the run, lists and dashboard stale for job events", () => {
    const stale = staleKeys({ type: "counters", run_id: 3, at: "x" });
    expect(stale).toContainEqual(keys.run(3));
    expect(stale).toContainEqual(keys.stats);
    expect(stale).toContainEqual(keys.items);
  });

  it("marks quotas and rails stale for breaker events", () => {
    const stale = staleKeys({ type: "breaker", platform: "reddit", at: "x" });
    expect(stale).toEqual([keys.quotas, keys.rails, keys.exceptions]);
  });

  it("patches the cached jobs and invalidates the run", () => {
    const client = new QueryClient();
    client.setQueryData(keys.runJobs(1), jobs);
    applyEvent(client, {
      type: "job_status",
      run_id: 1,
      job_id: 10,
      status: "succeeded",
      at: "x",
    });
    expect(
      client.getQueryData<RunJobsResponse>(keys.runJobs(1))?.jobs[0]?.status,
    ).toBe("succeeded");
    expect(client.getQueryState(keys.runJobs(1))?.isInvalidated).toBe(true);
  });
});
