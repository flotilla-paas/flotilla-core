import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ServiceCreateForm, initialServiceValues, validateServiceForm } from "@/components/ServiceCreateForm";

describe("ServiceCreateForm", () => {
  it("validates required fields by source", () => {
    expect(validateServiceForm(initialServiceValues).name).toBeTruthy();
    const errors = validateServiceForm({ ...initialServiceValues, name: "web", source: "git" });
    expect(errors.repo_url).toBeTruthy();
    const dbErrors = validateServiceForm({ ...initialServiceValues, name: "db", type: "database", source: "image", image: "postgres:16" });
    expect(dbErrors.engine).toBeTruthy();
  });

  it("submits create and deploy", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    render(<ServiceCreateForm onSubmit={onSubmit} />);
    await user.type(screen.getByLabelText("Name"), "web");
    await user.type(screen.getByLabelText("Image"), "nginx:alpine");
    await user.click(screen.getByRole("button", { name: "Create & deploy" }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ name: "web", image: "nginx:alpine", source: "image" }), true);
  });

  it("shows API errors", () => {
    render(<ServiceCreateForm onSubmit={vi.fn()} error="name already exists" />);
    expect(screen.getByRole("alert")).toHaveTextContent("name already exists");
  });
});
