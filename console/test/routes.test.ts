import { describe, expect, it } from "vitest";
import { parseRoute, routeHash } from "@/lib/routes";
import { filterLogLines, parseLogQuery, parseSSEBlock } from "@/lib/logs";
import { downsampleSeries, formatBytes, isMetricRange } from "@/lib/metrics";
import { canCancel, formatBytes as modelBytes, mapOperation, stages, utc, type ServiceView } from "@/lib/model";
import type { Operation } from "@/lib/types";

const rawOperation: Operation = {
  id: "op_1",
  service_id: "svc_1",
  project_id: "prj_1",
  environment_id: "env_1",
  kind: "deploy",
  status: "running",
  stage: "health_gate",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const service: ServiceView = {
  id: "svc_1",
  name: "web",
  slug: "web",
  project: "prj_1",
  env: "env_1",
  type: "web",
  source: "image",
  runtime: { source: "image", image: "nginx", repo: "", ref: "", path: "", port: 80, health: "/", command: "", replicas: 1, engine: "", dataPath: "" },
  releases: [],
  vars: [],
  domains: [],
  attachments: [],
  backups: [],
};

describe("routes and model helpers", () => {
  it("round-trips hash routes with opaque ids and escaped values", () => {
    const hash = routeHash({ project: "prj_1", env: "env_2", service: "svc_3", view: "releases", item: "" });
    expect(hash).toBe("#project=prj_1&env=env_2&service=svc_3&view=releases&item=");
    expect(parseRoute(hash)).toEqual({ project: "prj_1", env: "env_2", service: "svc_3", view: "releases", item: undefined });
  });

  it("defaults unknown or missing views safely", () => {
    expect(parseRoute("").view).toBe("services");
    expect(parseRoute("#view=bogus&item=op_9")).toEqual({ project: undefined, env: undefined, service: undefined, view: "bogus", item: "op_9" });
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
    expect(modelBytes(1536)).toBe("1.5 KB");
  });

  it("maps server operation stages, commit points, and errors", () => {
    const mapped = mapOperation(rawOperation, new Map([[service.id, service]]));
    expect(mapped.kind).toBe("Deploy");
    expect(mapped.stage).toBe("Health gate");
    expect(stages(mapped)).toContain("Route swap");
    expect(canCancel(mapped)).toBe(true);
    expect(canCancel({ ...mapped, rawStage: "route_swap", stage: "Route swap" })).toBe(false);
    expect(canCancel({ ...mapped, rawStatus: "succeeded" })).toBe(false);
    expect(utc(Date.parse("2026-01-01T12:34:56Z"))).toBe("2026-01-01 12:34 UTC");
    const failed = mapOperation({ ...rawOperation, status: "failed", failure_reason: "health_check_failed", message: "timed out" }, new Map());
    expect(failed.error).toContain("HEALTH CHECK FAILED");
    expect(failed.error).toContain("timed out");
  });
});
