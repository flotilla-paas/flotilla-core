import os from "node:os";
import path from "node:path";
import { randomUUID } from "node:crypto";
import { fileURLToPath } from "node:url";
type StateValue = string | { readonly [key: string]: StateValue };
type DoneEvent = { readonly type: `done.${string}`; readonly state: string };
type Snapshot<C> = { readonly value: StateValue; readonly context: C };
type Chart<C, E, F> = { readonly id: string; readonly root: any };

function matches(value: StateValue, path: string): boolean {
  const parts = path.split(".");
  let cur: StateValue = value;
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i];
    if (typeof cur === "string") return i === parts.length - 1 && cur === part;
    if (!(part in cur)) return false;
    cur = cur[part];
  }
  return true;
}

type JsonSchema = Record<string, unknown>;
interface EventTypeContract { type: string; description: string; payload: JsonSchema; }
type DeliveryState = "armed" | "pending" | "delivering" | "acked" | "dead_lettered" | "skipped";

type JobTerminalInfo = {
  jobId: string;
  status: "succeeded" | "failed" | "cancelled" | "interrupted";
  exitCode: number | null;
  signal: string | null;
  error: string | null;
  finished: string;
  log: string;
  nextJobId?: string;
};

type WakeInput = { session?: string; prompt: string; maxRetries?: number; model?: string };

export type WorkflowInput = {
  workflowId: string;
  group: string;
  cwd?: string;
  ownerSession?: string;
  wake?: WakeInput;
  ticketPath: string;
  repoRoot?: string;
  baseRef?: string;
  branch?: string;
  worktreeDir?: string;
  artifactsDir?: string;
  scriptsDir?: string;
  codeReviewDir?: string;
  provider?: string;
  model?: string;
  maxFixRounds?: number;
  verifyScript?: string;
};

export type Event =
  | ({ type: "job.terminal" } & JobTerminalInfo)
  | { type: "cancel"; finished?: string }
  | { type: "delivery.begin"; now: string }
  | { type: "delivery.ack" }
  | { type: "delivery.fail"; error: string; retryAt: string | null }
  | DoneEvent;

export type Effect =
  | { type: "job.launch"; jobId: string; argv: readonly string[]; cwd: string; group: string }
  | { type: "job.stop"; jobId: string }
  | { type: "wake.deliver"; workflowId: string; attempt: number; state: string; wake: NonNullable<Context["wake"]> }
  | { type: "notify.dead_letter"; workflowId: string; group: string; state: string; error?: string | null };

type Context = {
  workflowId: string;
  group: string;
  ownerSession: string | null;
  ticketPath: string;
  ticketArtifact: string;
  repoRoot: string;
  baseRef: string;
  branch: string;
  worktreeDir: string;
  artifactsDir: string;
  scriptsDir: string;
  codeReviewDir: string;
  provider: string;
  model: string;
  verifyScript: string;
  maxAttempts: number;
  attempt: number;
  activeJobId: string | null;
  terminalState: "completed" | "failed" | "cancelled" | null;
  error: string | null;
  finished: string | null;
  wake: NonNullable<WorkflowInput["wake"]> | null;
  deliveryAttempts: number;
  maxRetries: number;
  nextDeliveryAt: string | null;
  lastDeliveryError: string | null;
  notified: boolean;
};

const DEFAULT_SCRIPTS_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "scripts", "ticket-to-pr");
const DEFAULT_CODE_REVIEW_DIR = path.join(os.homedir(), "git", "pi-tools", "skills", "code-review");

function isMatchingJob(c: Context, e: Event): e is Extract<Event, { type: "job.terminal" }> {
  return e.type === "job.terminal" && c.activeJobId === e.jobId;
}

function runScript(c: Context, script: string, args: readonly string[]): readonly string[] {
  return ["/bin/bash", path.join(c.scriptsDir, script), ...args];
}

function gateArgs(c: Context): readonly string[] {
  return [
    "/usr/bin/python3",
    path.join(c.scriptsDir, "verify_gate.py"),
    "check",
    c.worktreeDir,
    c.verifyScript,
    path.join(c.artifactsDir, "verify-baseline.json"),
    path.join(c.artifactsDir, "verify-report.json"),
    path.join(c.artifactsDir, "verify.log"),
  ];
}

function prepareArgv(c: Context): readonly string[] {
  return runScript(c, "prepare.sh", [
    c.repoRoot,
    c.baseRef,
    c.branch,
    c.worktreeDir,
    c.artifactsDir,
    c.ticketPath,
    c.verifyScript,
    path.join(c.scriptsDir, "verify_gate.py"),
    c.scriptsDir,
  ]);
}

function implementArgv(c: Context, mode: "implement" | "fix"): readonly string[] {
  return runScript(c, "implement.sh", [
    c.worktreeDir,
    c.artifactsDir,
    c.ticketArtifact,
    String(c.attempt),
    mode,
    c.provider,
    c.model,
  ]);
}

function reviewArgv(c: Context): readonly string[] {
  return runScript(c, "review.sh", [
    c.worktreeDir,
    c.baseRef,
    c.artifactsDir,
    String(c.attempt),
    c.provider,
    c.model,
    c.codeReviewDir,
  ]);
}

function packageArgv(c: Context): readonly string[] {
  return runScript(c, "package-pr.sh", [
    c.worktreeDir,
    c.baseRef,
    c.artifactsDir,
    c.branch,
  ]);
}

function launch(c: Context, argv: readonly string[], cwd: string): Effect {
  return {
    type: "job.launch",
    jobId: c.activeJobId!,
    argv,
    cwd,
    group: c.group,
  };
}

function failedContext(c: Context, e: Extract<Event, { type: "job.terminal" }>, message: string): Context {
  return {
    ...c,
    activeJobId: null,
    terminalState: "failed",
    error: e.error ?? message,
    finished: e.finished,
  };
}

function nextAttemptContext(c: Context): Context {
  return {
    ...c,
    activeJobId: randomUUID(),
    attempt: c.attempt + 1,
    error: null,
  };
}

export const eventTypes: readonly EventTypeContract[] = [
  {
    type: "cancel",
    description: "Cancel the workflow and stop its active child job.",
    payload: { type: "object", additionalProperties: false, properties: { finished: { type: "string" } } },
  },
];

export const chart: Chart<Context, Event, Effect> = {
  id: "ticket-to-pr",
  root: {
    type: "parallel",
    states: {
      work: {
        type: "compound",
        initial: "active",
        states: {
          active: {
            type: "compound",
            initial: "preparing",
            on: {
              cancel: {
                target: "cancelling",
                guard: (c) => c.activeJobId !== null,
                effects: [(c) => (c.activeJobId ? { type: "job.stop", jobId: c.activeJobId } : null)],
              },
            },
            states: {
              preparing: {
                on: {
                  "job.terminal": [
                    {
                      target: "implementing",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return { ...c, activeJobId: randomUUID(), error: null };
                      },
                      effects: [(c) => (c.activeJobId ? launch(c, implementArgv(c, "implement"), c.worktreeDir) : null)],
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `prepare stage ${e.status}`) : c),
                    },
                  ],
                },
              },
              implementing: {
                on: {
                  "job.terminal": [
                    {
                      target: "verifying",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return { ...c, activeJobId: randomUUID(), error: null };
                      },
                      effects: [(c) => (c.activeJobId ? launch(c, gateArgs(c), c.worktreeDir) : null)],
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `implement stage ${e.status}`) : c),
                    },
                  ],
                },
              },
              verifying: {
                on: {
                  "job.terminal": [
                    {
                      target: "reviewing",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return { ...c, activeJobId: randomUUID(), error: null };
                      },
                      effects: [(c) => (c.activeJobId ? launch(c, reviewArgv(c), c.worktreeDir) : null)],
                    },
                    {
                      target: "fixing",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded" && e.exitCode === 1 && c.attempt < c.maxAttempts,
                      assign: (c, e) => (e.type === "job.terminal" ? nextAttemptContext(c) : c),
                      effects: [(c) => (c.activeJobId ? launch(c, implementArgv(c, "fix"), c.worktreeDir) : null)],
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `verification failed after ${c.attempt} attempt(s)`) : c),
                    },
                  ],
                },
              },
              fixing: {
                on: {
                  "job.terminal": [
                    {
                      target: "verifying",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return { ...c, activeJobId: randomUUID(), error: null };
                      },
                      effects: [(c) => (c.activeJobId ? launch(c, gateArgs(c), c.worktreeDir) : null)],
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `fix stage ${e.status}`) : c),
                    },
                  ],
                },
              },
              reviewing: {
                on: {
                  "job.terminal": [
                    {
                      target: "packaging",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return { ...c, activeJobId: randomUUID(), error: null };
                      },
                      effects: [(c) => (c.activeJobId ? launch(c, packageArgv(c), c.worktreeDir) : null)],
                    },
                    {
                      target: "fixing",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded" && e.exitCode === 10 && c.attempt < c.maxAttempts,
                      assign: (c, e) => (e.type === "job.terminal" ? nextAttemptContext(c) : c),
                      effects: [(c) => (c.activeJobId ? launch(c, implementArgv(c, "fix"), c.worktreeDir) : null)],
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `review failed after ${c.attempt} attempt(s)`) : c),
                    },
                  ],
                },
              },
              packaging: {
                on: {
                  "job.terminal": [
                    {
                      target: "stage_completed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status === "succeeded",
                      assign: (c, e) => {
                        if (e.type !== "job.terminal") return c;
                        return {
                          ...c,
                          activeJobId: null,
                          terminalState: "completed",
                          error: null,
                          finished: e.finished,
                        };
                      },
                    },
                    {
                      target: "stage_failed",
                      guard: (c, e) => isMatchingJob(c, e) && e.status !== "succeeded",
                      assign: (c, e) => (e.type === "job.terminal" ? failedContext(c, e, `package stage ${e.status}`) : c),
                    },
                  ],
                },
              },
              stage_completed: { type: "final" },
              stage_failed: { type: "final" },
            },
          },
          cancelling: {
            on: {
              "job.terminal": {
                target: "cancelled",
                guard: (c, e) => isMatchingJob(c, e),
                assign: (c, e) => {
                  if (e.type !== "job.terminal") return c;
                  return {
                    ...c,
                    activeJobId: null,
                    terminalState: "cancelled",
                    error: null,
                    finished: e.finished,
                  };
                },
              },
            },
          },
          completed: { type: "final" },
          failed: { type: "final" },
          cancelled: { type: "final" },
        },
      },
      delivery: {
        type: "compound",
        initial: "armed",
        states: {
          armed: {
            on: {
              "done.work": [
                { target: "pending", guard: (c) => c.wake !== null },
                { target: "skipped" },
              ],
            },
          },
          pending: {
            on: {
              "delivery.begin": {
                target: "delivering",
                guard: (c) => c.wake !== null && c.deliveryAttempts < c.maxRetries,
                assign: (c) => ({
                  ...c,
                  deliveryAttempts: c.deliveryAttempts + 1,
                  nextDeliveryAt: null,
                }),
                effects: [(c) => {
                  if (!c.wake || !c.terminalState) return null;
                  return { type: "wake.deliver", workflowId: c.workflowId, attempt: c.deliveryAttempts, state: c.terminalState, wake: c.wake };
                }],
              },
            },
          },
          delivering: {
            on: {
              "delivery.ack": {
                target: "acked",
                assign: (c) => ({ ...c, lastDeliveryError: null, nextDeliveryAt: null }),
              },
              "delivery.fail": [
                {
                  target: "pending",
                  guard: (c) => c.deliveryAttempts < c.maxRetries,
                  assign: (c, e) => ({
                    ...c,
                    lastDeliveryError: e.type === "delivery.fail" ? e.error : c.lastDeliveryError,
                    nextDeliveryAt: e.type === "delivery.fail" ? e.retryAt : c.nextDeliveryAt,
                  }),
                },
                {
                  target: "dead_lettered",
                  assign: (c, e) => ({
                    ...c,
                    lastDeliveryError: e.type === "delivery.fail" ? e.error : c.lastDeliveryError,
                    nextDeliveryAt: null,
                    notified: true,
                  }),
                  effects: [(c) => (
                    c.terminalState
                      ? { type: "notify.dead_letter", workflowId: c.workflowId, group: c.group, state: c.terminalState, error: c.lastDeliveryError }
                      : null
                  )],
                },
              ],
            },
          },
          acked: { type: "final" },
          dead_lettered: { type: "final" },
          skipped: { type: "final" },
        },
      },
    },
  },
};

const activeNode = chart.root.states!.work.states!.active as {
  on: Record<string, unknown>;
};
activeNode.on["done.active"] = [
  { target: "completed", guard: (_c: Context, e: Event) => e.type === "done.active" && e.state === "stage_completed" },
  { target: "failed" },
];

function buildContext(input: WorkflowInput): Context {
  if (!input.ticketPath || typeof input.ticketPath !== "string") {
    throw new Error("ticketPath is required");
  }
  const repoRoot = path.resolve(input.repoRoot ?? input.cwd ?? process.cwd());
  const ticketPath = path.isAbsolute(input.ticketPath)
    ? input.ticketPath
    : path.resolve(repoRoot, input.ticketPath);
  const runsRoot = path.join(os.homedir(), ".local", "share", "pi-workflows", input.workflowId);
  const artifactsDir = input.artifactsDir ? path.resolve(input.artifactsDir) : path.join(runsRoot, "artifacts");
  const worktreeDir = input.worktreeDir ? path.resolve(input.worktreeDir) : path.join(runsRoot, "worktree");
  const scriptsDir = input.scriptsDir ? path.resolve(input.scriptsDir) : DEFAULT_SCRIPTS_DIR;
  const codeReviewDir = input.codeReviewDir ? path.resolve(input.codeReviewDir) : DEFAULT_CODE_REVIEW_DIR;
  const maxFixRounds = Number.isInteger(input.maxFixRounds) && (input.maxFixRounds ?? 0) >= 0 ? input.maxFixRounds! : 2;
  return {
    workflowId: input.workflowId,
    group: input.group,
    ownerSession: input.ownerSession ?? null,
    ticketPath,
    ticketArtifact: path.join(artifactsDir, "ticket.md"),
    repoRoot,
    baseRef: input.baseRef ?? "main",
    branch: input.branch ?? `ticket/${input.workflowId.slice(0, 8)}`,
    worktreeDir,
    artifactsDir,
    scriptsDir,
    codeReviewDir,
    provider: input.provider ?? "openrouter",
    model: input.model ?? "deepseek/deepseek-flash-latest",
    verifyScript: input.verifyScript ?? "verify.sh",
    maxAttempts: maxFixRounds + 1,
    attempt: 1,
    activeJobId: null,
    terminalState: null,
    error: null,
    finished: null,
    wake: input.wake ?? null,
    deliveryAttempts: 0,
    maxRetries: input.wake?.maxRetries ?? 5,
    nextDeliveryAt: null,
    lastDeliveryError: null,
    notified: false,
  };
}

export function createSnapshot(input: WorkflowInput): { snapshot: Snapshot<Context>; effects: readonly Effect[] } {
  const ctx = buildContext(input);
  ctx.activeJobId = randomUUID();
  const prepareJobId = ctx.activeJobId;
  const snapshot: Snapshot<Context> = {
    value: { work: { active: "preparing" }, delivery: "armed" },
    context: ctx,
  };
  return {
    snapshot,
    effects: [
      {
        type: "job.launch",
        jobId: prepareJobId,
        argv: prepareArgv(ctx),
        cwd: ctx.repoRoot,
        group: ctx.group,
      },
    ],
  };
}

export function isTerminal(snapshot: Snapshot<Context>): boolean {
  return matches(snapshot.value, "work.completed")
    || matches(snapshot.value, "work.failed")
    || matches(snapshot.value, "work.cancelled");
}

export function stateFromSnapshot(snapshot: Snapshot<Context>): string {
  if (matches(snapshot.value, "work.active.preparing")) return "preparing";
  if (matches(snapshot.value, "work.active.implementing")) return "implementing";
  if (matches(snapshot.value, "work.active.verifying")) return "verifying";
  if (matches(snapshot.value, "work.active.fixing")) return "fixing";
  if (matches(snapshot.value, "work.active.reviewing")) return "reviewing";
  if (matches(snapshot.value, "work.active.packaging")) return "packaging";
  if (matches(snapshot.value, "work.cancelling")) return "cancelling";
  if (matches(snapshot.value, "work.completed")) return "completed";
  if (matches(snapshot.value, "work.failed")) return "failed";
  return "cancelled";
}

export function deliveryFromSnapshot(snapshot: Snapshot<Context>): DeliveryState | null {
  if (matches(snapshot.value, "delivery.armed")) return "armed";
  if (matches(snapshot.value, "delivery.pending")) return "pending";
  if (matches(snapshot.value, "delivery.delivering")) return "delivering";
  if (matches(snapshot.value, "delivery.acked")) return "acked";
  if (matches(snapshot.value, "delivery.dead_lettered")) return "dead_lettered";
  return "skipped";
}

export function eventForJobTerminal(job: JobTerminalInfo): Event {
  return { type: "job.terminal", ...job };
}
