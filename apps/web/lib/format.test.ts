import { describe, expect, it } from "vitest";

import {
  domainOf,
  formatConfidence,
  formatDate,
  formatDateTime,
  formatDuration,
  formatNumber,
  formatPercent,
  formatRelative,
  formatUsd,
  humanize,
  platformLabel,
} from "./format";

describe("numbers", () => {
  it("formats counts, money, percents and confidence", () => {
    expect(formatNumber(346)).toBe("346");
    expect(formatNumber(123456)).toBe("1,23,456");
    expect(formatNumber(null)).toBe("-");
    expect(formatUsd(0.5)).toBe("$0.50");
    expect(formatUsd(0.0012)).toBe("$0.0012");
    expect(formatUsd(0)).toBe("$0.00");
    expect(formatPercent(0.857)).toBe("86%");
    expect(formatConfidence(0.857)).toBe("0.86");
    expect(formatConfidence(null)).toBe("-");
  });
});

describe("dates in IST", () => {
  it("shows UTC instants in India Standard Time", () => {
    // 18:02 UTC is 23:32 IST on the same day.
    expect(formatDateTime("2026-12-09T18:02:14Z")).toBe("9 Dec 2026, 23:32");
    // 18:31 UTC is past midnight IST.
    expect(formatDate("2026-12-09T18:31:00Z")).toBe("10 Dec");
    expect(formatDateTime(null)).toBe("-");
    expect(formatDateTime("nonsense")).toBe("-");
  });

  it("describes relative times and durations", () => {
    const now = new Date("2026-12-10T00:00:00Z");
    expect(formatRelative("2026-12-09T23:59:50Z", now)).toBe("just now");
    expect(formatRelative("2026-12-09T23:57:00Z", now)).toBe("3 min ago");
    expect(formatRelative("2026-12-09T21:00:00Z", now)).toBe("3 h ago");
    expect(formatRelative("2026-12-07T00:00:00Z", now)).toBe("3 d ago");
    expect(formatRelative("2026-12-10T02:00:00Z", now)).toBe("in 2 h");
    expect(formatDuration("2026-12-09T18:02:14Z", "2026-12-09T18:03:19Z")).toBe(
      "1 min 05 s",
    );
    expect(formatDuration("2026-12-09T18:02:14Z", "2026-12-09T18:02:56Z")).toBe("42 s");
    expect(formatDuration(null, "x")).toBe("-");
  });
});

describe("labels", () => {
  it("turns API values into words", () => {
    expect(domainOf("https://www.youtube.com/watch?v=1")).toBe("youtube.com");
    expect(domainOf("not a url")).toBe("");
    expect(platformLabel("reddit")).toBe("Reddit");
    expect(humanize("low_confidence_mention")).toBe("Low confidence mention");
  });
});
