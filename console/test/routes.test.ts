import { describe, expect, it } from "vitest";
import { parseRoute, routeHref, servicePath } from "@/lib/routes";
import { filterLogLines, parseLogQuery, parseSSEBlock } from "@/lib/logs";
import { downsampleSeries, formatBytes, isMetricRange } from "@/lib/metrics";

describe("routes and helpers", () => {
  it("round-trips deep-linkable service routes", () => {
    const href = servicePath("shop", "production", "web", "releases");
    expect(href).toBe("/?project=shop&environment=production&service=web&tab=releases");
    expect(parseRoute(href.split("?")[1])).toEqual({ project: "shop", environment: "production", service: "web", operation: undefined, tab: "releases" });
  });

  it("falls back unknown tab and parses operation", () => {
    expect(parseRoute("?tab=bogus&operation=op_1").tab).toBe("overview");
    expect(routeHref({ operation: "op_1" })).toBe("/?operation=op_1");
  });

  it("caps log tail and filters lines", () => {
    const q = parseLogQuery("?tail=5000&filter=needle&since=5m");
    expect(q.tail).toBe(1000);
    expect(filterLogLines(["a", "needle one", "b", "needle two"], "needle", 1)).toEqual(["needle two"]);
    expect(parseSSEBlock("id: 7\nevent: log\ndata: hello\n")).toEqual({ event: "log", data: "hello", id: 7 });
  });

  it("validates metric ranges and downsamples", () => {
    expect(isMetricRange("1h")).toBe(true);
    expect(isMetricRange("2h")).toBe(false);
    expect(downsampleSeries([1, 2, 3, 4], 2)).toEqual([1.5, 3.5]);
    expect(formatBytes(2048)).toBe("2.0 KB");
  });
});
