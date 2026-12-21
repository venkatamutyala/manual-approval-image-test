# AGENTS.md

GlueOps/manual-approval is a GitHub Action that pauses a workflow until listed approvers approve it by commenting on an issue the action opens. It is a hardened fork of [trstringer/manual-approval](https://github.com/trstringer/manual-approval) (MIT). The goal of the fork: pinning `GlueOps/manual-approval@<commit-sha>` pins every byte that runs.

## Repo map

| Path | What it is |
|---|---|
| `action.yaml` | Action definition. `runs.image: Dockerfile`: the runner builds the image from this repo on every run. |
| `Dockerfile` | The image consumers run. Base images pinned by digest; Go modules come from `vendor/`. |
| `main.go`, `approval.go`, `approvers.go`, `constants.go`, `approvalstatus.go` | The action (Go). |
| `*_test.go` | Unit tests against an `httptest` fake. Never call the real GitHub API from tests. |
| `vendor/`, `go.mod`, `go.sum` | Committed dependencies. `vendor/` is what ships. |
| `tools/Dockerfile` | Pinned dev/CI images (Go toolchain, golangci-lint, BuildKit) used by the Makefile and workflows. Not shipped. |
| `.github/workflows/` | CI, CodeQL, dependency review, Scorecard, release-please (also publishes the prebuilt image), and E2E (runs the real action, opening and closing issues in this repo assigned to the approver it names). |
| `renovate.json` | Repo rules for the org's Renovate bot (dependency update PRs). |
| `release-please-config.json`, `.release-please-manifest.json`, `CHANGELOG.md` | Release automation state, owned by release-please. |

## Build and test

Everything runs in Docker; nothing needs Go installed on the host. Bind mounts need a path the Docker daemon can see.

```sh
make tidy        # go mod tidy + go mod vendor (writes go.mod, go.sum, vendor/)
make tidy-check  # fails if go.mod, go.sum or vendor/ differ from a fresh tidy + vendor
make test        # go vet + go test -race
make lint        # golangci-lint
make build       # docker build -t manual-approval:dev .
```

CI runs the same targets, plus a smoke job that runs the image and the action (`uses: ./`) with bad input. The E2E workflow runs the real action against this repo's issues to check timeouts and cancels.

## Rules

- **Credits stay.** Never remove or alter the copyright notices or the MIT permission text in `LICENSE`, the credits to Thomas Stringer and the upstream contributors, or the "Forked from" notes in `README.md`. Add GlueOps lines; don't replace theirs. CI checks all three.
- **`action.yaml` builds from source.** It must keep `image: Dockerfile`; CI fails on any `docker://` reference. The prebuilt image is a separate way in (`uses: docker://ghcr.io/glueops/manual-approval:vX.Y.Z@sha256:…`), published by the `publish-image` job in `release-please.yaml` for each release.
- **Never delete image versions** in `ghcr.io/glueops/manual-approval` or add a cleanup policy: consumers pin their digests, and deleting untagged versions breaks the multi-arch indexes.
- **Pin everything.** Base images by digest (`name:tag@sha256:…`, multi-arch index digest); GitHub Actions by full commit SHA with a `# vX.Y.Z` comment; dependencies vendored. After changing `go.mod`, run `make tidy` and commit `vendor/`. Keep the Go version in `Dockerfile` and `tools/Dockerfile` the same (CI checks).
- **Never use `pull_request_target` or `workflow_run`.** CI builds and runs PR code: fork PR code must never get a write token, and CI never gets secrets. The E2E workflow gets `issues: write` only on same-repo PRs, pushes to `main` and manual runs.
- **Commits and PRs.** Squash merge; the PR title is the commit, so it must be a Conventional Commit (`feat:`, `fix:`, `build:`, `ci:`, `docs:`, `refactor:`, `test:`, `chore:`, `deps:`). Never write the literal CI skip marker (`[skip ci]` and its variants) in a commit message or PR body: GitHub then skips every workflow for that commit.
- **Releases.** release-please keeps an open release PR that collects merged changes; merging it tags `vX.Y.Z` and publishes the GitHub release. Every commit type shows in the changelog, so any merged PR is released; `feat` bumps the minor, everything else the patch, and `!` or a `BREAKING CHANGE:` footer the major. For breaking changes, put the final commit text in a `BEGIN_COMMIT_OVERRIDE` … `END_COMMIT_OVERRIDE` block in the PR body. Don't hand-edit `CHANGELOG.md` or `.release-please-manifest.json`.
- **Renovate PRs** come with the skip marker in their commit (org config), so CI doesn't run on them by itself. Before approving one, push an empty commit (`git commit --allow-empty -m "ci: run checks"`) and wait for CI, especially when it changes `vendor/` or a Dockerfile. Keep Renovate's PR title.
- **Who merges.** AI agents open PRs; a human merges. Agents never merge, push to `main`, or rewrite pushed history.
- **Consumers pin release SHAs.** There is no moving `v1`/`v2` tag. Users pin the commit SHA a `vX.Y.Z` release tag points to (a SHA from a fork also resolves under this repo's name).
- **Keep the Go module path** `github.com/trstringer/manual-approval`, so upstream fixes cherry-pick cleanly.

## Tracking upstream

Check [upstream](https://github.com/trstringer/manual-approval) by hand from time to time and cherry-pick fixes worth having (`git remote add upstream https://github.com/trstringer/manual-approval`). There is no automated sync. Cherry-pick with `git cherry-pick -x`, and keep `Co-authored-by: <upstream author>` and a link to the upstream commit or PR in the squash message, so the original author keeps credit. Never take upstream's `action.yaml` image line, Dockerfile, or release process as-is.

## Decisions

Settled; reviewers shouldn't re-raise these.

- **Build from source** costs about 25–40s per job and needs BuildKit (the Dockerfile cross-compiles with `--platform=$BUILDPLATFORM`, which Docker's legacy builder can't parse). ARC in Kubernetes mode can't build Dockerfile actions and is unsupported.
- **Prebuilt image, pinned by consumers:** `runs.image` can't take an input, so `action.yaml` doesn't reference the image and no digest is kept in the repo. Consumers pin `vX.Y.Z@sha256:…` themselves (Renovate updates it); the GitHub build-provenance attestation ties a digest to the release workflow on `main`. Images are built with cross-compiling (no QEMU) and without BuildKit attestations.
- **Builder image from `mirror.gcr.io`** (same digest as Docker Hub) because consumers can't `docker login` before the runner builds the action. Runtime egress: `mirror.gcr.io` and `gcr.io` only. Google gives no SLA for the mirror.
- **Container runs as root** (distroless static root variant). GitHub requires the default user for Docker actions.
- **Release-please** (GlueOps template: `public-release-please` App token scoped to this repo, plain `vX.Y.Z` tags, every commit type in the changelog). The manifest started at upstream's last release, 1.13.1, with `bootstrap-sha` at the import commit so upstream's history isn't re-listed; the first fork release was v2.0.0.
- **Outcomes** (from v2): `approved` exits 0; `denied` exits 1, or 0 with `fail-on-denial: false`; `timed-out`, `cancelled` and `error` always exit 1. `0` for `minimum-approvals` means all approvers.
- **API failures:** the wait ends as `error` after 6 failed polls in a row (about a minute at the default 10s interval), with no extra time window. A longer GitHub outage fails the gate and approvers approve again on a new run. Rate-limit waits don't count.
- **Timeout:** `timeout-minutes` unset means no timeout. No warnings for values over 360 or for `minimum-approvals: 0`; the README explains job timeouts and token lifetimes instead.
- **E2E opens real issues:** each run opens and closes two issues labelled `e2e`, assigned to the maintainer in `APPROVER` (who gets notified). Fork PRs and Dependabot skip it. Change the maintainer by editing `APPROVER`; a hard-killed job can leave an issue open.
- **Edited comments** keep counting until the deadline (edit forgery stays deferred); edits after the deadline don't count.
- **CodeQL uses host Go** via `actions/setup-go`, an accepted exception to "everything in Docker", because CodeQL traces a host `go build -mod=vendor` (manual build mode; autobuild would run `make`).
- **harden-runner removed.** CI holds no secrets; audit mode blocks nothing and block mode is a fragile allowlist.
- **No code owners** for now (single maintainer); the org ruleset requires one approving review.
- **Renovate, not Dependabot** (the org-wide `public-glueops-renovatebot`), with the org's commit types (`deps:` for patch and digest updates, `feat(deps):` for minor and major). It updates the same image in both Dockerfiles in one PR, so the CI Go-version check passes, and re-vendors Go modules. `renovate.json` adds `go mod tidy` and import-path rewrites, updates pre-commit hooks through a regex manager that keeps `rev: <sha> # vX.Y.Z` (the built-in pre-commit manager replaces the SHA with a tag), and collapses go-github majors into one PR. GitHub's Dependabot security alerts stay on.
- **Alpine suffix:** Renovate keeps the builder's `-alpineX.Y` tag suffix, so when golang stops publishing that suffix, bump it by hand (the Go-version check will flag the drift).
- **Accepted risks:**
  - The release-please App private key is an org secret visible to all GlueOps repos, so any org writer could read it from a branch workflow.
  - Base-image CVE fixes reach consumers only through a new release.
  - Image tags can be pushed again: any repo writer can push to the package from a branch workflow, and a re-run of `publish-image` ("Re-run failed jobs"; "Re-run all jobs" skips it) moves the release's tags to a new build. Consumers pinned by digest aren't affected; the attestation shows which workflow and ref built a digest.
  - A hard kill (SIGKILL, lost runner) can leave an approval issue open.
- **Deferred:** comment spam on a public repo (100 or more comments on the approval issue turns off conditional polling, so a long wait can use up the token's hourly quota; it can't forge an approval); comment-edit forgery (repo writers can edit an approver's comment); team pagination beyond 30 members; assignee fallback; permission-based and CODEOWNERS-based approvers; `GITHUB_TRIGGERING_ACTOR` for initiator exclusion.
