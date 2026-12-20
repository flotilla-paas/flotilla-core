import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ApiClient } from "@/lib/api";
import type * as M from "@/lib/model";
import type { MetricPoint } from "@/lib/types";
import { ActionDialog, Logs, Metrics, OperationDetail, ServiceView } from "@/components/ConsoleApp";

const service: M.ServiceView = {
  id: "svc_1",
  name: "web",
  slug: "web",
  project: "prj_1",
  env: "env_1",
  type: "database",
  source: "image",
  runtime: { source: "image", image: "postgres:16", repo: "", ref: "", path: "", port: 5432, health: "/", command: "", replicas: 1, engine: "postgres", dataPath: "" },
  active: "rel_1",
  desired: "rel_1",
  releases: [
    { id: "rel_1", time: Date.parse("2026-01-02T00:00:00Z"), status: "Active", runtime: { source: "image", image: "postgres:16", repo: "", ref: "", path: "", port: 5432, health: "/", command: "", replicas: 1, engine: "postgres", dataPath: "" }, keys: [], attachments: [] },
    { id: "rel_0", time: Date.parse("2026-01-01T00:00:00Z"), status: "Inactive", runtime: { source: "image", image: "postgres:16", repo: "", ref: "", path: "", port: 5432, health: "/", command: "", replicas: 1, engine: "postgres", dataPath: "" }, keys: [], attachments: [] },
  ],
  vars: [{ key: "DATABASE_URL", secret: true, time: Date.parse("2026-01-01T00:00:00Z") }],
  domains: [{ id: "dom_1", host: "db.production.example.com", managed: true, dns: "Active", cert: "Active" }],
  attachments: [],
  backups: [],
};

const emptyModel: M.Model = { projects: [{ id: "prj_1", name: "demo", slug: "demo", environments: [{ id: "env_1", project_id: "prj_1", name: "Production", slug: "production", created_at: "" }] }], services: [service], operations: [], tokens: [], archives: [], nodes: [], admin: "admin" };

function fakeClient(overrides: Partial<ApiClient> = {}): ApiClient {
  return {
    get: vi.fn().mockResolvedValue({}),
    list: vi.fn().mockResolvedValue([]),
    post: vi.fn().mockResolvedValue({ id: "op_1", service_id: "svc_1", kind: "scale", status: "pending", stage: "queued", created_at: "", updated_at: "" }),
    put: vi.fn().mockResolvedValue({}),
    delete: vi.fn().mockResolvedValue({}),
    request: vi.fn().mockResolvedValue({ id: "op_2", service_id: "svc_1", kind: "destroy", status: "pending", stage: "queued", created_at: "", updated_at: "" }),
    ...overrides,
  } as unknown as ApiClient;
}

describe("Console interactions", () => {
  it("env values are write-only and setting a variable uses a password input", async () => {
    const user = userEvent.setup();
    const modal = vi.fn();
    const { unmount } = render(<ServiceView client={fakeClient()} s={service} view="env" model={emptyModel} status="Live" modal={modal} openOp={vi.fn()} retry={vi.fn()} openRelease={vi.fn()} openTab={vi.fn()} verifyDomain={vi.fn()} createBackup={vi.fn()} downloadBackup={vi.fn()} notice={vi.fn()} offline={false}/>);
    expect(screen.getByText("DATABASE_URL")).toBeInTheDocument();
    expect(screen.getByText(/write-only/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Set variable" }));
    expect(modal).toHaveBeenCalledWith("env-set");
    unmount();
    render(<ActionDialog action={{ kind: "env-set" }} service={service} model={emptyModel} project="prj_1" env="env_1" offline={false} close={vi.fn()} submit={vi.fn()}/>);
    expect(screen.getByLabelText(/New value/)).toHaveAttribute("type", "password");
  });

  it("rollback confirmation compares active and target releases", () => {
    render(<ActionDialog action={{ kind: "rollback", item: "rel_0" }} service={service} model={emptyModel} project="prj_1" env="env_1" offline={false} close={vi.fn()} submit={vi.fn()}/>);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Current active");
    expect(dialog).toHaveTextContent("rel_1");
    expect(dialog).toHaveTextContent("Rollback target");
    expect(dialog).toHaveTextContent("rel_0");
  });

  it("destroy requires exact name and purge confirmation for databases", async () => {
    const user = userEvent.setup();
    const submit = vi.fn().mockResolvedValue(undefined);
    render(<ActionDialog action={{ kind: "destroy" }} service={service} model={emptyModel} project="prj_1" env="env_1" offline={false} close={vi.fn()} submit={submit}/>);
    const destroy = screen.getByRole("button", { name: "Destroy service" });
    expect(destroy).toBeDisabled();
    await user.type(screen.getByLabelText("Type web to confirm"), "web");
    expect(destroy).toBeDisabled();
    await user.click(screen.getByLabelText("Delete persistent data"));
    expect(destroy).toBeEnabled();
    await user.click(destroy);
    await waitFor(() => expect(submit).toHaveBeenCalledOnce());
    const formData = submit.mock.calls[0][0] as FormData;
    expect(formData.get("name")).toBe("web");
    expect(formData.get("purge")).toBe("on");
  });

  it("renders live logs from the API stream and filters them", async () => {
    const client = fakeClient({
      streamLogs: vi.fn(async (_id: string, _params: unknown, onEvent: (event: string, data: string) => void) => {
        onEvent("log", "alpha ready");
        onEvent("log", "beta failed");
      }),
    });
    const user = userEvent.setup();
    render(<Logs client={client} service={service} offline={false}/>);
    expect(await screen.findByText("alpha ready")).toBeInTheDocument();
    expect(screen.getByText("beta failed")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Filter text"), "alpha");
    expect(screen.queryByText("beta failed")).not.toBeInTheDocument();
    expect(screen.getByText("alpha ready")).toBeInTheDocument();
    expect(screen.getByText(/Latest 1,000 lines maximum/)).toBeInTheDocument();
  });

  it("renders metrics from API samples and requests selected ranges", async () => {
    const sample: MetricPoint = {
      sampled_at: "2026-01-01T00:00:00Z",
      cpu_percent: 12.5,
      mem_used_bytes: 512 * 1024,
      mem_limit_bytes: 1024 * 1024,
      network_rx_bytes: 2048,
      network_tx_bytes: 1024,
      restart_count: 0,
    };
    const get = vi.fn().mockResolvedValue({ samples: [sample] });
    const user = userEvent.setup();
    render(<Metrics client={fakeClient({ get })} service={{ ...service, type: "web" }}/>);
    expect(await screen.findByText("12.5%")).toBeInTheDocument();
    expect(screen.getByText("512.0 KB / 1.0 MB")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "5m" }));
    await waitFor(() => expect(get).toHaveBeenCalledWith("/services/svc_1/metrics", expect.any(URLSearchParams)));
    const lastCall = get.mock.calls.at(-1);
    expect((lastCall?.[1] as URLSearchParams).get("range")).toBe("5m");
  });

  it("operation detail exposes cancel before commit and retry after failure", async () => {
    const cancel = vi.fn();
    const retry = vi.fn();
    const user = userEvent.setup();
    const active = {
      id: "op_1", service: "svc_1", name: "web", project: "prj_1", env: "env_1", kind: "Deploy", status: "Running", stage: "Health gate", time: Date.now(), events: [{ id: 1, time: Date.now(), stage: "Queued", message: "Operation accepted" }], rawKind: "deploy", rawStage: "health_gate", rawStatus: "running",
    };
    const { rerender } = render(<OperationDetail operation={active} service={service} back={vi.fn()} retry={retry} cancel={cancel} openRelease={vi.fn()} environment={vi.fn()}/>);
    expect(screen.getAllByText(/Health gate/).length).toBeGreaterThan(0);
    await user.click(screen.getByRole("button", { name: "Cancel operation" }));
    expect(cancel).toHaveBeenCalledOnce();
    rerender(<OperationDetail operation={{ ...active, status: "Failed", rawStatus: "failed", error: "HEALTH CHECK FAILED — timed out" }} service={service} back={vi.fn()} retry={retry} cancel={cancel} openRelease={vi.fn()} environment={vi.fn()}/>);
    expect(screen.getByRole("alert")).toHaveTextContent("timed out");
    await user.click(screen.getByRole("button", { name: "Retry operation" }));
    expect(retry).toHaveBeenCalledOnce();
  });
});
