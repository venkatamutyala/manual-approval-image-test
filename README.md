
# Manual Workflow Approval

[![ci](https://github.com/GlueOps/manual-approval/actions/workflows/ci.yaml/badge.svg)](https://github.com/GlueOps/manual-approval/actions/workflows/ci.yaml)

> **Forked from [trstringer/manual-approval](https://github.com/trstringer/manual-approval)** by Thomas Stringer and its contributors, under the MIT license.
> This fork builds the action from source at a pinned commit, so pinning `GlueOps/manual-approval@<commit-sha>` pins every line of code that runs. Each release also publishes a [prebuilt image](#prebuilt-image) with build provenance, pinned by digest.

Pause a GitHub Actions workflow until approvers approve it by commenting on an issue. Unlike [environment reviews](https://docs.github.com/en/actions/managing-workflow-runs/reviewing-deployments), it needs no environments and works on private repositories without GitHub Enterprise.

1. The action opens an issue that lists the approvers and assigns them. Approvers need at least read access to the repository the issue is opened in.
2. Approvers comment an approve word (`approve`, `approved`, `lgtm`, `yes`) or a deny word (`deny`, `denied`, `no`). Case doesn't matter, and a trailing `.` or `!` is fine.
3. Once enough approvers approve, the step passes. If one denies first, it fails (unless `fail-on-denial: false`). Once an approval counts, that approver's later comments, deny included, are ignored; editing or deleting the approving comment before enough approvals are in still changes the count.
4. The action closes the issue with a comment saying how it ended.

## How this fork differs

If you're coming from upstream [`trstringer/manual-approval@v1`](https://github.com/trstringer/manual-approval), this is what changes. Inputs keep their names. Rows marked **Action** may need a change in your workflow; see [Migrating from upstream](#migrating-from-upstream).

| Area | Upstream v1 | This fork | What it means for you |
|---|---|---|---|
| `approval-status` values | `approved`, `denied` | Also `timed-out`, `cancelled`, `error` | **Action:** check `== 'approved'`, not `!= 'denied'`; a timeout, cancel or error would pass that check. |
| `timeout-minutes` input (under `with:`) | Ignored | Stops waiting and fails as `timed-out`; comments after the deadline don't count | **Action:** if you still set it from upstream, it now takes effect. |
| Team the token can't read | Treated as a username, so whoever owned that login could approve | Rejected unless that login can be assigned issues in the repo | **Action:** `GITHUB_TOKEN` can't read teams; use an App token with organization Members: read ([Tokens](#tokens)). |
| What runs | A prebuilt image pulled by a tag that can be moved | Built from this repo's Dockerfile at the commit you pin, or a [prebuilt image](#prebuilt-image) you pin by digest | **Action:** building needs a Linux runner that can build images and reach `mirror.gcr.io` and `gcr.io`, and adds 25 to 40 seconds; the prebuilt image skips both ([Runner requirements](#runner-requirements)). |
| GitHub API fails while waiting | Reported as `denied`; with `fail-on-denial: false` the step passed | After 6 failed polls in a row: `error`, always fails, issue closed | An outage can't wave a deploy through. |
| Custom words | Regular expressions; a trailing comma made a bare `.` count as approval | Matched literally; empty entries ignored; a word that's both approve and deny is rejected | A typo in your word list can't create an approval. |
| Same approver in different case | `alice` and `Alice` could count as two approvals | Counts once | One person can't meet a minimum of 2 alone. |
| Bad inputs | Some, like `@alice` or a negative minimum, opened an issue that could never be approved | Checked before the issue opens; format problems are reported together | Mistakes fail fast with a clear message. |
| Run cancelled, or a job or step `timeout-minutes` hit | Closed the issue on SIGINT; no `approval-status` | Handles SIGINT and SIGTERM, reports `cancelled`, closes the issue | Later steps can tell the run was cancelled. |
| Who approved | Not reported | `approved-by` output, plus a log of each approval with its link and time | You can check or record who approved. |
| Rate limits | A rate-limit error ended the wait | Waits for the reset; unchanged polls use conditional requests that don't count against the limit | Long waits use much less of the token's hourly quota. |
| Versions | Moving `@v1` tag | No moving tags; pin the SHA of a release tag | You choose when to upgrade; Renovate or Dependabot can do it. |

Base images are pinned by digest and Go modules are vendored, so the build uses no unpinned code.

## Pinning a version

There is no `@v1` or `@v2` tag to follow. Pin the commit SHA of a release tag:

```sh
git ls-remote --tags https://github.com/GlueOps/manual-approval v2.0.0
```

```yaml
- uses: GlueOps/manual-approval@<commit-sha> # v2.0.0
```

Only pin SHAs that a release tag in this repo points to: a commit from any fork of it also resolves under this repo's name. Renovate (`helpers:pinGitHubActionDigests`) and Dependabot both keep a pinned SHA with a `# vX.Y.Z` comment up to date.

## Prebuilt image

Each release also publishes `ghcr.io/glueops/manual-approval:vX.Y.Z` for amd64 and arm64. Using it skips the image build: the runner pulls about 4 MB in a few seconds and doesn't need `mirror.gcr.io` or `gcr.io`. Pin the tag and its digest:

```yaml
- id: approval
  uses: docker://ghcr.io/glueops/manual-approval:v2.1.0@sha256:<digest>
  with:
    secret: ${{ github.TOKEN }}
    approvers: alice,bob
```

Inputs, outputs and defaults are the same as `uses: GlueOps/manual-approval@<commit-sha>`, with one difference: the runner doesn't check input names, so a misspelled input is silently ignored.

Get the digest of a release (the `Digest:` line), and check that this repo's release workflow built it from the release's commit:

```sh
docker buildx imagetools inspect ghcr.io/glueops/manual-approval:v2.1.0
git ls-remote --tags https://github.com/GlueOps/manual-approval v2.1.0
gh attestation verify oci://ghcr.io/glueops/manual-approval@sha256:<digest> \
  --repo GlueOps/manual-approval \
  --source-digest <commit-sha> \
  --signer-workflow GlueOps/manual-approval/.github/workflows/release-please.yaml \
  --source-ref refs/heads/main
```

Renovate keeps the tag and digest up to date; Dependabot doesn't update `docker://` steps. Always pin the digest: a tag can be pushed again, a digest can't change.

## Quickstart

Put the approval in its own job: the runner builds the action's image during **Set up job**, even if the approval step is later skipped. It needs a Linux runner that can build Docker images (see [Runner requirements](#runner-requirements)), or use the [prebuilt image](#prebuilt-image).

```yaml
jobs:
  approve:
    runs-on: ubuntu-latest
    permissions:
      issues: write # all the gate needs
    timeout-minutes: 70
    outputs:
      approved-by: ${{ steps.approval.outputs.approved-by }}
    steps:
      - id: approval
        uses: GlueOps/manual-approval@<commit-sha> # v2.0.0
        with:
          secret: ${{ github.TOKEN }}
          approvers: alice,bob
          minimum-approvals: 1
          issue-title: Deploy v1.3.5 to production
          timeout-minutes: 60

  deploy:
    needs: approve
    runs-on: ubuntu-latest
    steps:
      - run: echo "approved by $APPROVED_BY"
        env:
          APPROVED_BY: ${{ needs.approve.outputs.approved-by }}
```

## Runner requirements

- Linux runners with Docker, amd64 or arm64. Windows and macOS runners aren't supported.
- ARC runners in Kubernetes mode can't run Docker actions and aren't supported.
- `uses: GlueOps/manual-approval@<commit-sha>` builds the image. That needs BuildKit (the `docker-buildx` plugin, the default since Docker 23; Ubuntu's `docker.io` package doesn't install it), pulls base images from `mirror.gcr.io` and `gcr.io`, and adds about 25 to 40 seconds to the job.
- The [prebuilt image](#prebuilt-image) is pulled from `ghcr.io` (blobs come from `pkg-containers.githubusercontent.com`) in a few seconds.
- Either way, the action then talks only to the GitHub API.

## Outcomes

| `approval-status` | When | Step result |
|---|---|---|
| `approved` | Enough approvers approved | passes |
| `denied` | An approver denied, or the issue was closed with `close-issue-means-denial: true` | fails; passes with `fail-on-denial: false` |
| `timed-out` | No decision before `timeout-minutes` | always fails |
| `cancelled` | The run was cancelled, or a step or job `timeout-minutes` fired | always fails |
| `error` | The GitHub API failed on 6 polls in a row, or another error after the issue was opened | always fails |

Gate later steps on `approval-status == 'approved'`, never on `!= 'denied'`: with `continue-on-error` or `if: always()`, the other failing outcomes would get through. If the step fails before the issue exists (an input error, an unreadable body file, or an issue that can't be created, for example without `issues: write`), no outputs are set.

## Inputs

| Input | Default | Description |
|---|---|---|
| `secret` | required | Token used to open and read the issue. See [Tokens](#tokens). |
| `approvers` | required | Comma-separated GitHub usernames, app bots (`name[bot]`) or org team slugs. |
| `minimum-approvals` | all | How many approvers must approve. `0` also means all. |
| `timeout-minutes` | none | Stop waiting after this many minutes (1 to 50400). See [Timeout](#timeout). |
| `issue-title` | `Manual approval required for workflow run <id>` | Issue title. |
| `issue-body` | | Extra text, posted as comments on the issue. Inputs are limited to about 10 KB; use a file for more. |
| `issue-body-file-path` | | File whose contents are posted as comments instead of `issue-body`. Check out the repo in the same job first. |
| `issue-labels` | | Comma-separated labels for the issue. |
| `exclude-workflow-initiator-as-approver` | `false` | Drop the person who started the run (`GITHUB_ACTOR`) from the approvers. |
| `fail-on-denial` | `true` | Fail the step on a denial. |
| `close-issue-means-denial` | `false` | Treat closing the issue without a decision as a denial. |
| `additional-approved-words` | | Comma-separated extra approve words. |
| `additional-denied-words` | | Comma-separated extra deny words. |
| `allow-comment-reasons` | `false` | Only the first line must be the decision word; later lines can explain it. |
| `polling-interval-seconds` | `10` | Seconds between polls. |
| `target-repository` | this repo | Open the issue in another repository (set both target inputs). |
| `target-repository-owner` | this owner | Owner of `target-repository`. |

The action checks every input before opening the issue and reports all format problems at once. For example: an approver like `@alice`, `org/team` or names separated by spaces instead of commas; no approvers left after team expansion and initiator exclusion; a `minimum-approvals` below 0 or above the number of unique approvers; or a value it can't parse. Empty entries, such as a trailing comma, are ignored.

**Words** are matched literally (not as regular expressions), ignoring case and a trailing `.` or `!` in the comment. Emoji work too; GitHub stores some as text (`:shipit:`) and some as Unicode (✅), so copy them out of a real comment. A word that is only punctuation, contains a line break, or is both an approve and a deny word (built-in words included) is rejected.

**Issue body:** long text is split into 64 KiB comments. A very large file means many API calls and can hit GitHub's secondary rate limit; keep files under about 125 KB.

## Outputs

| Output | Description |
|---|---|
| `issue-number`, `issue-url` | The approval issue. |
| `approval-status` | One of the [outcomes](#outcomes). |
| `approved-by` | Comma-separated approvers whose approvals counted, in order; empty unless `approved`. Names are as listed in `approvers` (or team member logins), never free text. |
| `approval-comment` | The comment that met the minimum, including any explanation; empty if not approved or over 64 KiB. |

`approval-comment` is text an approver wrote. Pass it through `env:` and quote it; never put `${{ steps.x.outputs.approval-comment }}` inside `run:`, where an approver could inject commands. To require one specific approver:

```yaml
if: contains(format(',{0},', steps.approval.outputs.approved-by), ',alice,')
```

The run log records each counted approval (or the denial) with its comment link and GitHub time, and marks edited comments. While waiting it prints a heartbeat every 5 minutes with approvals so far and the expiry.

## Timeout

Set `timeout-minutes` to stop waiting after that many minutes. Unset means no timeout: the action waits until the job is cancelled or hits its own timeout.

- The deadline starts when the issue is created, and the issue shows when it expires.
- At the deadline the action checks the issue once more, so a decision made just before it still counts. Comments posted or edited after the deadline (by GitHub's clock) don't count.
- With no decision, the issue is closed with a comment saying how many approvals came in, and the step fails as `timed-out`.
- A step or job `timeout-minutes` stops the action, which reports `cancelled`. If you set one, make it a few minutes longer than the input. Jobs default to 360 minutes on every runner type, and GitHub-hosted jobs can't run longer than that; self-hosted jobs stop after 5 days.

## Tokens

| Use | Token | Permissions |
|---|---|---|
| Issue in the same repo, user approvers | `GITHUB_TOKEN` | `issues: write` |
| Issue in another repo | GitHub App token or fine-grained PAT | Issues: read and write on the target repo |
| Team approvers | GitHub App token | Issues: read and write, plus organization Members: read |

Teams are looked up in the organization that owns the workflow's repository. An entry that isn't a team the token can read must be a user who can be assigned issues in the repository the issue is opened in, or the action fails before opening the issue. So a team the token can't read (no Members: read, or a team in another org) is an error, not a username someone else could own. App bots (`name[bot]`) skip that check. On Forgejo, team lookups by name aren't available, so list users.

Tokens expire: an App installation token after 1 hour, `GITHUB_TOKEN` after 24 hours. A longer wait ends with `error` (the polls start failing), not `timed-out`, and the issue stays open because the token can no longer close it.

```yaml
- id: token
  uses: actions/create-github-app-token@<commit-sha> # v3.x
  with:
    client-id: ${{ vars.APP_CLIENT_ID }}
    private-key: ${{ secrets.APP_PRIVATE_KEY }}
- uses: GlueOps/manual-approval@<commit-sha> # v2.0.0
  with:
    secret: ${{ steps.token.outputs.token }}
    approvers: release-team
    timeout-minutes: 50 # under the 1-hour App token lifetime
```

## Migrating from upstream

For the full list of differences, see [How this fork differs](#how-this-fork-differs).

1. Replace `trstringer/manual-approval@v1` with `GlueOps/manual-approval@<commit-sha> # v2.0.0` (see [Pinning a version](#pinning-a-version)). Input names are unchanged.
2. Check the runner can build the image: it adds 25 to 40 seconds and needs BuildKit, `mirror.gcr.io` and `gcr.io` (see [Runner requirements](#runner-requirements)). Or use the [prebuilt image](#prebuilt-image), which skips the build, like upstream's image did.
3. Make every check of `approval-status` compare against `'approved'`; it can now also be `timed-out`, `cancelled` or `error`.
4. Remove `timeout-minutes` from `with:` unless you want it to take effect.

## Limitations

- A waiting job holds a concurrent job slot and keeps its runner busy, which costs money on paid runners.
- GitHub allows 10 assignees per issue, and teams can't be assigned, only their members.
- Only the first 30 members of a team are read.
- A hard kill (SIGKILL, a lost runner) can leave the issue open.
- Anyone with write access, and any token with `issues: write` on the repository (other workflows, Apps), can edit an approver's comment before the deadline; the log marks edited comments.
- On a re-run, `exclude-workflow-initiator-as-approver` drops the person who started the original run, not the person who re-ran it, so whoever re-ran it can approve their own re-run.

## Development

See [AGENTS.md](AGENTS.md) for the repo layout, the `make` targets (all run in Docker), and the rules for contributing.
