export interface ApiErrorEnvelope {
  error?: {
    code?: string;
    message?: string;
    details?: unknown;
  };
  request_id?: string;
}

export class ApiError extends Error {
  status: number;
  code: string;
  requestId: string;
  details: unknown;

  constructor(status: number, message: string, code = "", requestId = "", details: unknown = undefined) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.requestId = requestId;
    this.details = details;
  }
}

export interface ApiClientOptions {
  fetchImpl?: typeof fetch;
  onUnauthorized?: () => void;
  onEvent?: (event: string, data: string) => void;
}

export function resolveApiBase(configured?: string, loc?: Pick<Location, "hostname" | "origin" | "protocol">): string {
  if (configured && configured.trim() !== "") return configured.trim().replace(/\/$/, "");
  if (!loc) return "";
  if (loc.hostname.startsWith("console.")) {
    return `${loc.protocol}//api.${loc.hostname.slice("console.".length)}`;
  }
  if (loc.hostname.startsWith("api.")) return loc.origin;
  return `${loc.protocol}//api.${loc.hostname}`;
}

export function apiBaseFromEnv(): string {
  const configured = process.env.NEXT_PUBLIC_API_URL;
  const loc = typeof window === "undefined" ? undefined : window.location;
  return resolveApiBase(configured, loc);
}

export class ApiClient {
  readonly baseUrl: string;
  private fetchImpl: typeof fetch;
  private csrfToken = "";
  private onUnauthorized?: () => void;
  private onEvent?: (event: string, data: string) => void;

  constructor(baseUrl: string, options: ApiClientOptions = {}) {
    this.baseUrl = baseUrl.replace(/\/$/, "");
    this.fetchImpl = options.fetchImpl ?? fetch.bind(globalThis);
    this.onUnauthorized = options.onUnauthorized;
    this.onEvent = options.onEvent;
  }

  setCsrfToken(token: string) {
    this.csrfToken = token;
  }

  path(path: string, query?: URLSearchParams): string {
    const suffix = path.startsWith("/") ? path : `/${path}`;
    const qs = query && query.toString() ? `?${query.toString()}` : "";
    return `${this.baseUrl}/api/v1${suffix}${qs}`;
  }

  async request<T>(method: string, path: string, body?: unknown, query?: URLSearchParams): Promise<T> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET" && this.csrfToken) headers["X-CSRF-Token"] = this.csrfToken;
    let response: Response;
    try {
      response = await this.fetchImpl(this.path(path, query), {
        method,
        credentials: "include",
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
      });
    } catch {
      throw new ApiError(0, "Control plane is unreachable. Check your connection and retry.", "offline");
    }
    if (response.status === 401) {
      this.onUnauthorized?.();
      throw new ApiError(401, "Session expired. Sign in again.", "unauthenticated");
    }
    const requestId = response.headers.get("X-Request-Id") ?? "";
    if (!response.ok) {
      let envelope: ApiErrorEnvelope = {};
      try {
        envelope = (await response.json()) as ApiErrorEnvelope;
      } catch {
        envelope = {};
      }
      const message = envelope.error?.message || `Request failed (${response.status})`;
      throw new ApiError(
        response.status,
        message,
        envelope.error?.code ?? "",
        envelope.request_id || requestId,
        envelope.error?.details,
      );
    }
    if (response.status === 204) return undefined as T;
    const text = await response.text();
    if (!text) return undefined as T;
    return JSON.parse(text) as T;
  }

  async getSession() {
    const session = await this.request<{ admin?: { id: string; username: string }; authenticated?: boolean; csrf_token?: string }>("GET", "/auth/session");
    this.setCsrfToken(session.csrf_token ?? "");
    return { authenticated: Boolean(session.authenticated ?? session.admin), admin: session.admin, csrf_token: session.csrf_token ?? "" };
  }

  get<T>(path: string, query?: URLSearchParams) {
    return this.request<T>("GET", path, undefined, query);
  }

  post<T>(path: string, body: unknown = {}) {
    return this.request<T>("POST", path, body);
  }

  put<T>(path: string, body: unknown) {
    return this.request<T>("PUT", path, body);
  }

  patch<T>(path: string, body: unknown) {
    return this.request<T>("PATCH", path, body);
  }

  delete<T>(path: string) {
    return this.request<T>("DELETE", path);
  }

  async list<T>(path: string, key: string, query?: URLSearchParams): Promise<T[]> {
    const result: T[] = [];
    const params = new URLSearchParams(query?.toString() ?? "");
    const seen = new Set<string>();
    for (;;) {
      const page = await this.get<Record<string, unknown>>(path, params);
      const items = page[key];
      if (Array.isArray(items)) result.push(...(items as T[]));
      const next = typeof page.next_cursor === "string" ? page.next_cursor : "";
      if (!next) return result;
      if (seen.has(next)) throw new ApiError(500, "Pagination cursor repeated", "invalid_pagination");
      seen.add(next);
      params.set("cursor", next);
    }
  }

  async getText(path: string, query?: URLSearchParams): Promise<string> {
    let response: Response;
    try {
      response = await this.fetchImpl(this.path(path, query), {
        method: "GET",
        credentials: "include",
        headers: { Accept: "text/plain, text/event-stream" },
      });
    } catch {
      throw new ApiError(0, "Control plane is unreachable. Check your connection and retry.", "offline");
    }
    if (response.status === 401) {
      this.onUnauthorized?.();
      throw new ApiError(401, "Session expired. Sign in again.", "unauthenticated");
    }
    if (!response.ok) {
      let envelope: ApiErrorEnvelope = {};
      try {
        envelope = (await response.json()) as ApiErrorEnvelope;
      } catch {
        envelope = {};
      }
      throw new ApiError(response.status, envelope.error?.message || `Request failed (${response.status})`, envelope.error?.code ?? "", envelope.request_id ?? response.headers.get("X-Request-Id") ?? "");
    }
    return response.text();
  }

  downloadPath(backupId: string): string {
    return this.path(`/backups/${encodeURIComponent(backupId)}/download`);
  }

  async streamOperationEvents(operationId: string, lastEventId: number, signal?: AbortSignal): Promise<void> {
    const headers: Record<string, string> = { Accept: "text/event-stream" };
    if (lastEventId > 0) headers["Last-Event-ID"] = String(lastEventId);
    const response = await this.fetchImpl(this.path(`/operations/${encodeURIComponent(operationId)}/events`), {
      method: "GET",
      credentials: "include",
      headers,
      signal,
    });
    if (!response.ok || !response.body) {
      throw new ApiError(response.status, "Live operation stream unavailable");
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let index = buffer.indexOf("\n\n");
      while (index >= 0) {
        const block = buffer.slice(0, index);
        buffer = buffer.slice(index + 2);
        let event = "message";
        let data = "";
        for (const line of block.split("\n")) {
          if (line.startsWith("event:")) event = line.slice(6).trim();
          if (line.startsWith("data:")) data += line.slice(5).trim();
        }
        if (data) this.onEvent?.(event, data);
        index = buffer.indexOf("\n\n");
      }
    }
  }
}

export function errorText(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.requestId) return `${error.message} (request ${error.requestId})`;
    return error.message;
  }
  if (error instanceof Error) return error.message;
  return "Unexpected error";
}
