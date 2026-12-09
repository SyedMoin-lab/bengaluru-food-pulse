import { describe, expect, it, vi } from "vitest";

import {
  API_URL,
  ApiError,
  api,
  apiUrl,
  toQuery,
} from "./client";

function fakeFetch(status: number, body: unknown) {
  return vi.fn(async () =>
    new Response(body === undefined ? "" : JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json" },
    }),
  ) as unknown as typeof fetch;
}

describe("toQuery", () => {
  it("keeps defined, non-empty values only", () => {
    expect(
      toQuery({ a: 1, b: "x y", c: undefined, d: null, e: "", f: false }),
    ).toBe("?a=1&b=x+y&f=false");
    expect(toQuery({})).toBe("");
  });
});

describe("api", () => {
  it("calls the endpoint with query params and returns the JSON", async () => {
    const fetchImpl = fakeFetch(200, { items: [], next_cursor: null });
    const out = await api.items(
      { platform: "reddit", q: "biryani", region: 3 },
      { fetchImpl },
    );
    expect(out).toEqual({ items: [], next_cursor: null });
    expect(fetchImpl).toHaveBeenCalledWith(
      `${API_URL}/api/items?platform=reddit&q=biryani&region=3`,
      expect.objectContaining({ method: "GET" }),
    );
  });

  it("sends JSON bodies on POST and PATCH", async () => {
    const fetchImpl = fakeFetch(202, { run: { id: 7 }, enqueued: 5 });
    await api.runNow({ platforms: ["reddit"], max_pages: 1 }, { fetchImpl });
    const [, init] = (fetchImpl as unknown as ReturnType<typeof vi.fn>).mock
      .calls[0] as [string, RequestInit];
    expect(init.method).toBe("POST");
    expect(init.body).toBe('{"platforms":["reddit"],"max_pages":1}');
    expect((init.headers as Record<string, string>)["Content-Type"]).toBe(
      "application/json",
    );
  });

  it("asks for one item view", async () => {
    const fetchImpl = fakeFetch(200, { view: "raw", item_id: 1, snapshot: null });
    await api.item(1, "raw", { fetchImpl });
    expect(
      (fetchImpl as unknown as ReturnType<typeof vi.fn>).mock.calls[0][0],
    ).toBe(`${API_URL}/api/items/1?view=raw`);
  });

  it("turns an error answer into an ApiError with the body", async () => {
    const fetchImpl = fakeFetch(429, {
      error: "a run is already in progress",
    });
    const error = await api.runNow({}, { fetchImpl }).catch((e) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error.status).toBe(429);
    expect(error.message).toBe("a run is already in progress");
    expect(error.body).toEqual({ error: "a run is already in progress" });
  });

  it("reports an unreachable API as status 0", async () => {
    const fetchImpl = vi.fn(async () => {
      throw new TypeError("fetch failed");
    }) as unknown as typeof fetch;
    const error = await api.health({ fetchImpl }).catch((e) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error.status).toBe(0);
    expect(error.message).toContain("Cannot reach the API");
  });

  it("falls back to a generic message for a non-JSON error", async () => {
    const fetchImpl = vi.fn(
      async () => new Response("bad gateway", { status: 502 }),
    ) as unknown as typeof fetch;
    const error = await api.quotas({ fetchImpl }).catch((e) => e);
    expect(error.status).toBe(502);
    expect(error.body).toBeNull();
    expect(error.message).toBe("GET /api/quotas failed with HTTP 502");
  });
});

describe("urls", () => {
  it("builds API URLs", () => {
    expect(apiUrl("/health")).toBe(`${API_URL}/health`);
  });
});
