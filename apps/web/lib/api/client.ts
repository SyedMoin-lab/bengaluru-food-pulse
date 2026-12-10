import type {
  ApiErrorBody,
  ApproveResponse,
  BudgetResponse,
  CreateTargetBody,
  CreateTargetResponse,
  DailyStatsResponse,
  ExceptionsQuery,
  ExceptionsResponse,
  Health,
  ItemsQuery,
  ItemsResponse,
  ItemView,
  ItemViews,
  MentionsQuery,
  MentionsResponse,
  PatchRestaurantBody,
  PatchRestaurantResponse,
  PatchTargetBody,
  PlanResponse,
  PolicyResponse,
  QuotasResponse,
  RailsResponse,
  RegionsResponse,
  RestaurantsQuery,
  RestaurantsResponse,
  RunDetailResponse,
  RunJobsResponse,
  RunNowBody,
  RunNowResponse,
  RunsResponse,
  Snapshot,
  TargetResponse,
  TargetsResponse,
} from "./types";

/** The Go API's address (HTTP_ADDR in .env, :8080 by default). */
export const API_URL = (
  process.env.NEXT_PUBLIC_API_URL ?? "http://localhost:8080"
).replace(/\/+$/, "");

/** A non-2xx answer from the API, with its JSON body when it had one. */
export class ApiError extends Error {
  readonly status: number;
  readonly body: ApiErrorBody | null;

  constructor(status: number, body: ApiErrorBody | null, fallback: string) {
    super(body?.error ?? fallback);
    this.name = "ApiError";
    this.status = status;
    this.body = body;
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

type QueryValue = string | number | boolean | null | undefined;

/** Builds "?a=1&b=x" from defined, non-empty values only. */
export function toQuery(params: Record<string, QueryValue> = {}): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const text = search.toString();
  return text ? `?${text}` : "";
}

export function apiUrl(
  path: string,
  params?: Record<string, QueryValue>,
): string {
  return `${API_URL}${path}${toQuery(params)}`;
}

export interface RequestOptions {
  signal?: AbortSignal;
  /** Injected in tests. */
  fetchImpl?: typeof fetch;
}

async function request<T>(
  method: "GET" | "POST" | "PATCH",
  path: string,
  init: {
    params?: Record<string, QueryValue>;
    body?: unknown;
  } & RequestOptions = {},
): Promise<T> {
  const doFetch = init.fetchImpl ?? fetch;
  let response: Response;
  try {
    response = await doFetch(apiUrl(path, init.params), {
      method,
      signal: init.signal,
      headers:
        init.body === undefined
          ? { Accept: "application/json" }
          : { Accept: "application/json", "Content-Type": "application/json" },
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
    });
  } catch (cause) {
    if (cause instanceof DOMException && cause.name === "AbortError") {
      throw cause;
    }
    throw new ApiError(
      0,
      null,
      `Cannot reach the API at ${API_URL}. Is the Go server running?`,
    );
  }

  const text = await response.text();
  let json: unknown = null;
  if (text) {
    try {
      json = JSON.parse(text);
    } catch {
      json = null;
    }
  }
  if (!response.ok) {
    throw new ApiError(
      response.status,
      (json as ApiErrorBody | null) ?? null,
      `${method} ${path} failed with HTTP ${response.status}`,
    );
  }
  return json as T;
}

/** One function per API endpoint (docs/API.md). */
export const api = {
  health: (o?: RequestOptions) => request<Health>("GET", "/health", o),

  // targets
  targets: (
    params: { platform?: string; enabled?: boolean } = {},
    o?: RequestOptions,
  ) => request<TargetsResponse>("GET", "/api/targets", { params, ...o }),
  createTarget: (body: CreateTargetBody, o?: RequestOptions) =>
    request<CreateTargetResponse>("POST", "/api/targets", { body, ...o }),
  patchTarget: (id: number, body: PatchTargetBody, o?: RequestOptions) =>
    request<TargetResponse>("PATCH", `/api/targets/${id}`, { body, ...o }),

  // runs
  runNow: (body: RunNowBody = {}, o?: RequestOptions) =>
    request<RunNowResponse>("POST", "/api/runs", { body, ...o }),
  runs: (
    params: { limit?: number; before_id?: number } = {},
    o?: RequestOptions,
  ) => request<RunsResponse>("GET", "/api/runs", { params, ...o }),
  run: (id: number, o?: RequestOptions) =>
    request<RunDetailResponse>("GET", `/api/runs/${id}`, o),
  runJobs: (id: number, o?: RequestOptions) =>
    request<RunJobsResponse>("GET", `/api/runs/${id}/jobs`, o),

  // reference and status
  regions: (o?: RequestOptions) =>
    request<RegionsResponse>("GET", "/api/regions", o),
  quotas: (o?: RequestOptions) =>
    request<QuotasResponse>("GET", "/api/quotas", o),
  budget: (o?: RequestOptions) =>
    request<BudgetResponse>("GET", "/api/budget", o),

  // items
  items: (params: ItemsQuery = {}, o?: RequestOptions) =>
    request<ItemsResponse>("GET", "/api/items", {
      params: { ...params },
      ...o,
    }),
  item: <V extends ItemView>(id: number, view: V, o?: RequestOptions) =>
    request<ItemViews[V]>("GET", `/api/items/${id}`, {
      params: { view },
      ...o,
    }),
  snapshot: (id: number, o?: RequestOptions) =>
    request<Snapshot>("GET", `/api/snapshots/${id}`, o),

  // restaurants and mentions
  restaurants: (params: RestaurantsQuery = {}, o?: RequestOptions) =>
    request<RestaurantsResponse>("GET", "/api/restaurants", {
      params: { ...params },
      ...o,
    }),
  patchRestaurant: (
    id: number,
    body: PatchRestaurantBody,
    o?: RequestOptions,
  ) =>
    request<PatchRestaurantResponse>("PATCH", `/api/restaurants/${id}`, {
      body,
      ...o,
    }),
  mentions: (params: MentionsQuery = {}, o?: RequestOptions) =>
    request<MentionsResponse>("GET", "/api/mentions", {
      params: { ...params },
      ...o,
    }),
  reviewQueue: (
    params: { limit?: number; offset?: number } = {},
    o?: RequestOptions,
  ) => request<MentionsResponse>("GET", "/api/review-queue", { params, ...o }),

  // dashboard
  statsDaily: (days = 14, o?: RequestOptions) =>
    request<DailyStatsResponse>("GET", "/api/stats/daily", {
      params: { days },
      ...o,
    }),
  rails: (o?: RequestOptions) =>
    request<RailsResponse>("GET", "/api/health/rails", o),
  exceptions: (params: ExceptionsQuery = {}, o?: RequestOptions) =>
    request<ExceptionsResponse>("GET", "/api/exceptions", {
      params: { ...params },
      ...o,
    }),
  policy: (o?: RequestOptions) =>
    request<PolicyResponse>("GET", "/api/policy", o),

  // prompt plans
  plan: (prompt: string, o?: RequestOptions) =>
    request<PlanResponse>("POST", "/api/prompts/plan", {
      body: { prompt },
      ...o,
    }),
  approve: (runId: number, o?: RequestOptions) =>
    request<ApproveResponse>("POST", `/api/prompts/${runId}/approve`, o),
};

/** The SSE stream's URL (GET /api/events), optionally for one run. */
export function eventsUrl(runId?: number): string {
  return apiUrl("/api/events", { run_id: runId });
}

const REDDIT_IMAGE_HOSTS = ["i.redd.it", "preview.redd.it"];

/** True for Reddit-hosted images, which the UI links to instead of loading. */
export function isRedditImage(url: string): boolean {
  try {
    const host = new URL(url).hostname.toLowerCase();
    return REDDIT_IMAGE_HOSTS.some(
      (allowed) => host === allowed || host.endsWith(`.${allowed}`),
    );
  } catch {
    return false;
  }
}

/** Every image goes through the backend proxy; never straight to a CDN. */
export function imageProxyUrl(url: string): string {
  return apiUrl("/api/image-proxy", { u: url });
}
