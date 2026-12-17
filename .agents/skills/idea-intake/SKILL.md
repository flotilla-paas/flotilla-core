---
name: idea-intake
description: Evaluate new Flotilla product, feature, architecture, or process ideas against the product guideposts and decide accept, defer, future-note, or no. Use when the user proposes an idea, asks "should we build", "where does this belong", "earmark", "future idea", "what's on the docket", or adds something to scope.
---

# Idea intake

Treat every incoming idea as a proposal, not a committed requirement. The default posture is focused: accept only ideas that make the core Flotilla loop, Console/CLI dogfooding, reliability, security, or platform contract materially better. Jobs-style focus means saying no to many good ideas so the few essential ones become excellent.

## Process

1. **Restate the idea and the job it serves.**
   - Write one paragraph: what it is, who it is for, what concrete problem or workflow it improves, and whether it is required now or merely attractive.
   - Identify whether it solves a demonstrated blocker or a hypothetical future need.
   - Completion: the idea is stated in user/workflow terms without implementation detail.

2. **Run the decision filter.**
   - Evaluate against every question in the filter below.
   - Check the product guideposts: Service as the unit of thought; Kubernetes stays an implementation detail; opinionated defaults with escape hatches; UI-first, never UI-only; exact prior-state rollback; secrets never leak; self-hostable/portable intent.
   - Completion: each filter question has an explicit yes/no answer with one line of evidence.

3. **Choose one verdict.**
   - **Accept for current milestone**: directly advances the current roadmap milestone and belongs in its active scope.
   - **Defer to a later milestone**: worthwhile, but depends on prerequisites, migrations, or dogfood evidence; put it on the appropriate later roadmap.
   - **Future idea**: interesting but outside current product focus; record as a future note for discussion, not a commitment.
   - **No**: product-inside-product, violates guideposts, adds disproportionate surface, or a narrower existing mechanism already solves it. State the no plainly and explain what would change the answer.
   - Completion: exactly one verdict is selected, with the strongest reason for and against it stated.

4. **Define the narrow wedge and non-goals.**
   - For accept/defer/future, name the smallest useful version and what it must explicitly not become.
   - Prefer existing APIs, webhooks, extensions, or external tools over new core surfaces.
   - Require optional/reversible designs rather than baking speculative complexity into the core model.
   - Completion: the proposal has a narrow scope boundary and at least one explicit non-goal.

5. **Record the decision in the single source of truth.**
   - Accepted into a milestone: update the relevant `ROADMAP-*.md` workstream and, if it changes schemas/API/CLI/Console/backend, add a row to the migration ledger in `ROADMAP-v1.md`.
   - Deferred or future discussion: add a bullet to the appropriate later roadmap section, and create the next numbered `docs/future/NNNN-kebab-slug.md` note when the idea needs design context. Use the existing future-note format: `Status`, `Context`, `Idea`, scope boundary / what it should not become, open questions, and decision filter. Link it from the roadmap.
   - Rejected for current scope: record the no in the conversation; only create notes for ideas worth revisiting. Do not clutter roadmaps with every rejected idea.
   - Completion: docs are updated when the verdict is accept/defer/future, and no implementation code was written.

6. **Report back.**
   - Give the verdict first, then the filter reasoning, the narrowest scope/non-goals, where it was recorded, and open questions.
   - If the user only asked for discussion, present the proposed decision and ask before editing docs or code.
   - Completion: the reply makes the decision and its scope boundary unambiguous.

## Decision filter

1. **Core loop/dogfood:** Does it directly improve deploying, observing, recovering, or operating Flotilla's own site/Console and supporting infra?
2. **Product surface:** Does it create a second product inside Flotilla (for example a general code host, full monitoring suite, billing system, or marketplace)?
3. **Simpler mechanism:** Can an existing API, webhook, extension, CLI command, or external tool solve the job with less new core surface?
4. **Optional/reversible:** Is it a narrow optional capability, or does it bake assumptions into the core data model and UI?
5. **Evidence:** Is this a concrete blocker or repeated pain, or a speculative "wouldn't it be cool"?
6. **Guidepost violation:** Does it leak Kubernetes vocabulary into the default UX, weaken secret handling, make the UI-only path diverge from the API/CLI, or break portability?

A weak yes to question 1, a yes to question 2, or a guidepost violation defaults to defer or no.

## Recording format

Future notes live under `docs/future/` with sequential numbers and short kebab-case names. Include at minimum:

```markdown
# NNNN — Title

Status: future idea, candidate for <milestone>. Not planned for <current milestone>.

## Context

## Idea

## Narrow candidate / scope boundary

## What this should not become

## Open questions

## Decision filter
```

Keep roadmap entries short; the future note holds the reasoning. The migration ledger in `ROADMAP-v1.md` tracks changes that alter persisted schemas, API shapes, CLI/Console surfaces, or backend translation.

## Boundaries

- Do not write implementation code, create branches, or open PRs from idea intake unless the user explicitly approves implementation.
- Keep product thesis, pricing, and competitive strategy out of the public repo; technical future notes are fine.
- Revisit a deferred or rejected idea only when the user requests it or when dogfooding evidence changes the filter answers.
