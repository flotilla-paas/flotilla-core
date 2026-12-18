import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ApiClient } from "@/lib/api";
import type { Service } from "@/lib/types";
import { AttachmentsTab, DomainsTab, EnvTab, LogsTab, MetricsTab, ReleasesTab, SettingsTab } from "@/components/ServiceTabs";

const service: Service = {
  id: "svc_1",
  project_id: "prj_1",
  environment_id: "env_1",
  name: "db",
  slug: "db",
  type: "database",
  source: "image",
  image: "postgres:16",
  container_port: 5432,
  health_path: "/",
  replicas: 1,
  active_release_id: "rel_1",
  desired_release_id: "rel_1",
  engine: "postgres",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function fakeClient(overrides: Partial<ApiClient> = {}): ApiClient {
  return {
    get: vi.fn(),
    list: vi.fn().mockResolvedValue([]),
    post: vi.fn().mockResolvedValue({ id: "op_1", service_id: "svc_1", kind: "scale", status: "pending", stage: "queued", created_at: "", updated_at: "" }),
    put: vi.fn().mockResolvedValue({}),
    delete: vi.fn().mockResolvedValue({}),
    request: vi.fn().mockResolvedValue({ id: "op_2", service_id: "svc_1", kind: "destroy", status: "pending", stage: "queued", created_at: "", updated_at: "" }),
    getText: vi.fn().mockResolvedValue("line one\nneedle line\n"),
    downloadPath: vi.fn().mockReturnValue("https://api.example.test/api/v1/backups/bkp_1/download"),
    ...overrides,
  } as unknown as ApiClient;
}

describe("Service tabs", () => {
  it("env is write-only and never shows values", async () => {
    const client = fakeClient({ get: vi.fn().mockResolvedValue({ env: [{ key: "DATABASE_URL", secret: true, updated_at: "2026-01-01T00:00:00Z" }] }) });
    render(<EnvTab client={client} service={service} onOperation={vi.fn()} />);
    expect(await screen.findByText("DATABASE_URL")).toBeInTheDocument();
    expect(screen.getByLabelText("Env value")).toHaveAttribute("type", "password");
    expect(screen.getByText(/write-only/i)).toBeInTheDocument();
  });

  it("rollback confirmation shows current and target release", async () => {
    const client = fakeClient({
      list: vi.fn().mockResolvedValue([
        { id: "rel_1", service_id: "svc_1", status: "active", created_at: "2026-01-01" },
        { id: "rel_0", service_id: "svc_1", status: "inactive", created_at: "2025-12-01" },
      ]),
    });
    const user = userEvent.setup();
    render(<ReleasesTab client={client} service={service} onOperation={vi.fn()} onChanged={vi.fn()} />);
    const buttons = await screen.findAllByRole("button", { name: "Roll back to this release" });
    await user.click(buttons[1]);
    expect(screen.getByRole("dialog", { name: "Confirm rollback" })).toHaveTextContent("rel_0");
    expect(screen.getByRole("dialog", { name: "Confirm rollback" })).toHaveTextContent("rel_1");
  });

  it("destroy requires typed name and purge checkbox for databases", async () => {
    const client = fakeClient({
      get: vi.fn().mockResolvedValue({ endpoint_url: "/api/v1/webhooks/git/svc_1", ref: "main" }),
    });
    const user = userEvent.setup();
    render(<SettingsTab client={client} service={service} onOperation={vi.fn()} onChanged={vi.fn()} />);
    const destroy = screen.getByRole("button", { name: "Destroy service" });
    expect(destroy).toBeDisabled();
    await user.type(screen.getByLabelText("Confirm service name"), "db");
    expect(destroy).toBeDisabled();
    await user.click(screen.getByLabelText("Delete database data"));
    expect(destroy).toBeEnabled();
    await user.click(destroy);
    await waitFor(() => expect(client.request).toHaveBeenCalledWith("DELETE", "/services/svc_1", { purge_data: true }));
  });

  it("renders logs with filter and tail cap", async () => {
    const client = fakeClient();
    render(<LogsTab client={client} service={service} />);
    expect(await screen.findByLabelText("Service logs")).toHaveTextContent("needle line");
    expect(screen.getByText(/at most 1000 lines/i)).toBeInTheDocument();
  });

  it("renders metric range controls and empty state", async () => {
    const client = fakeClient({ get: vi.fn().mockResolvedValue({ samples: [] }) });
    render(<MetricsTab client={client} service={service} />);
    expect(screen.getByRole("button", { name: "5m" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "24h" })).toBeInTheDocument();
    expect(await screen.findByText("No metrics yet")).toBeInTheDocument();
  });

  it("renders attachments without secret values", async () => {
    const client = fakeClient({ list: vi.fn().mockResolvedValue([{ id: "att_1", service_id: "svc_1", provider_id: "svc_db", env_key: "DATABASE_URL", created_at: "" }]) });
    render(<AttachmentsTab client={client} service={service} />);
    expect(await screen.findByText("svc_db")).toBeInTheDocument();
    expect(screen.getByText(/never shown here/i)).toBeInTheDocument();
  });

  it("renders domains with DNS and certificate info", async () => {
    const client = fakeClient({ list: vi.fn().mockResolvedValue([{ id: "dom_1", hostname: "app.example.com", managed: false, domain_type: "custom", status: "verified", dns_instructions: "A record 203.0.113.5", certificate_status: "active" }]) });
    render(<DomainsTab client={client} service={service} />);
    expect(await screen.findByText("app.example.com")).toBeInTheDocument();
    expect(screen.getByText(/203.0.113.5/)).toBeInTheDocument();
  });
});
