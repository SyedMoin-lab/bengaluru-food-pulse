import type {
  ApiErrorBody,
  BudgetResponse,
  Health,
  ItemsQuery,
  ItemsResponse,
  ItemView,
  ItemViews,
  MentionsQuery,
  MentionsResponse,
  QuotasResponse,
  RestaurantsQuery,
  RestaurantsResponse,
  RunDetailResponse,
  RunJobsResponse,
  RunNowBody,
  RunNowResponse,
  RunsResponse,
  Snapshot,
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

  // status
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
  mentions: (params: MentionsQuery = {}, o?: RequestOptions) =>
    request<MentionsResponse>("GET", "/api/mentions", {
      params: { ...params },
      ...o,
    }),
};
