# 0003 — Deploy-only git remote / embedded git server

Status: future idea for discussion (v1.x+). Not planned for v1.0.

## Context

The original product pitch includes `git push flotilla main` as the canonical
deploy action. v1.0 will use provider webhooks (GitHub/GitLab-compatible HMAC
webhook with branch filter) to trigger the existing build/deploy pipeline.
A later option is shipping a git remote so users can push directly to
Flotilla without depending on a hosted git provider.

## What this should not become

Do not build a general-purpose code host (repository browsing, issues, pull
requests, teams, webhooks, CI, package registry, or a GitHub/GitLab
replacement). That is a separate product with a large security, storage, and
availability surface, and it distracts from the deployment and operator
experience.

## Narrow candidate

If evaluated later, scope it as a **deploy-only git remote**:

- An optional SSH or HTTP receive endpoint per service/environment that accepts
  a push for the tracked branch and triggers the existing async build/deploy
  pipeline.
- Authentication via existing API tokens/deploy keys; no interactive code
  hosting surface.
- Reuse the existing release/build model, branch filter, and webhook
  pipeline; the git remote is transport, not a second deploy path.
- Clear feedback to the pusher (hook output/CLI link to operation status).
- Package it as an optional component; self-hosted Flotilla remains usable
  with ordinary hosted remotes and webhooks.

## Questions to settle before considering it

- Is provider webhook push-to-deploy enough for the target users, or is a
  Flotilla-hosted remote a real adoption blocker?
- SSH forced-command/token design vs HTTP smart protocol, and how TLS/domains
  and abuse controls fit the platform boundary.
- Where repository data lives and how it interacts with backups, secrets,
  and multi-node execution.

## Decision filter

Defer while webhook push-to-deploy proves the workflow. Only revisit if user
research shows the dependency on GitHub/GitLab is a concrete blocker for the
core dogfood/self-hosted use case.
