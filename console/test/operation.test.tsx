import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { OperationPanel } from "@/components/OperationPanel";
import type { Operation } from "@/lib/types";

const base: Operation = {
  id: "op_1",
  service_id: "svc_1",
  kind: "deploy",
  status: "running",
  stage: "health_gate",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

describe("OperationPanel", () => {
  it("renders progress and cancels active operation", async () => {
    const onCancel = vi.fn();
    const user = userEvent.setup();
    render(<OperationPanel operation={base} onCancel={onCancel} events={[{ id: 1, operation_id: "op_1", kind: "stage", stage: "build", created_at: "2026-01-01T00:00:00Z", message: "building" }]} />);
    expect(screen.getByText(/health_gate/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel operation" }));
    expect(onCancel).toHaveBeenCalled();
  });

  it("shows failure and retry only for failed operations", async () => {
    const onRetry = vi.fn();
    const user = userEvent.setup();
    render(<OperationPanel operation={{ ...base, status: "failed", failure_reason: "health_gate", message: "unhealthy" }} onRetry={onRetry} />);
    expect(screen.getByRole("alert")).toHaveTextContent("unhealthy");
    await user.click(screen.getByRole("button", { name: "Retry operation" }));
    expect(onRetry).toHaveBeenCalled();
  });
});
