import { describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError, resolveApiBase } from "@/lib/api";

describe("ApiClient", () => {
  it("resolves API base for console hosts without hardcoding production", () => {
    expect(resolveApiBase(undefined, { hostname: "console.flotilla.test", origin: "https://console.flotilla.test", protocol: "https:" })).toBe("https://api.flotilla.test");
    expect(resolveApiBase("https://example.test/api/v1", { hostname: "console.x", origin: "https://console.x", protocol: "https:" })).toBe("https://example.test/api/v1");
  });

  it("reads session CSRF token and sends it on cookie mutations", async () => {
    const fetchImpl = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ admin: { id: "adm_1", username: "admin" }, csrf_token: "csrf_123" }), { status: 200, headers: { "Content-Type": "application/json" } }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ id: "op_1" }), { status: 202, headers: { "Content-Type": "application/json" } }));
    const client = new ApiClient("https://api.example.test", { fetchImpl: fetchImpl as unknown as typeof fetch });
    const session = await client.getSession();
    expect(session.authenticated).toBe(true);
    await client.post("/services/svc_1/deploy", {});
    const [, init] = fetchImpl.mock.calls[1] as [string, RequestInit];
    expect((init.headers as Record<string, string>)["X-CSRF-Token"]).toBe("csrf_123");
    expect(init.credentials).toBe("include");
  });

  it("parses standard error envelope and request id", async () => {
    const fetchImpl = vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: { code: "conflict", message: "already exists" }, request_id: "req_9" }), { status: 409, headers: { "Content-Type": "application/json", "X-Request-Id": "req_header" } }));
    const client = new ApiClient("https://api.example.test", { fetchImpl: fetchImpl as unknown as typeof fetch });
    await expect(client.post("/projects", { name: "x" })).rejects.toMatchObject({ status: 409, code: "conflict", requestId: "req_9", message: "already exists" });
  });

  it("redirects to login on 401", async () => {
    const onUnauthorized = vi.fn();
    const fetchImpl = vi.fn().mockResolvedValue(new Response("", { status: 401 }));
    const client = new ApiClient("https://api.example.test", { fetchImpl: fetchImpl as unknown as typeof fetch, onUnauthorized });
    await expect(client.get("/projects")).rejects.toBeInstanceOf(ApiError);
    expect(onUnauthorized).toHaveBeenCalledOnce();
  });
});
