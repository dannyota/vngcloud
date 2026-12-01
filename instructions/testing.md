# Testing

Run the checks the change requires and report their actual results. Local verification includes the race suite; CI does not replace `make check`.

## Test design

Write the failing behavior test before the fix. Inspect the existing code and tests first. Tests must be deterministic: inject clocks and randomness, use `httptest` servers, and never call the real API in unit tests. Never retry a flaky test into a pass.

Model and decoding changes need a decode test through the SDK using a sanitized raw response in `testdata/`, not decoded SDK output. Raw responses reveal unknown fields that decoding can silently drop. Follow [live data](live-data.md#sanitizing-fixtures) for sanitation and fixture provenance.

Every write API needs tests for its request body, success response, and each documented error status. Auth, credential, debug-output, and error tests enforce the [security rules](security.md#secure-defaults).

## Required checks

|Change|Check|
|-|-|
|Every commit, including docs|`make check`: race tests, vet, lint, lengths, workflow policy and Wiki publication regressions, and script tests|
|Any Go change|`make check` and the contract's focused checks|
|Model or decoding change|SDK decode test using a sanitized raw fixture in `testdata/`|
|Public API change|Matching wiki page; breaking changes also update `RELEASE_NOTES.md`, per [documentation](documentation.md#public-surface-and-wiki)|
|Wiki change|Inspect `Page-Name.md` links; use `make wiki-preview` for publication layout|
|Dependency or Go version change|`make vuln`|
|Tool pins|`make tools-outdated`, under [tool policy](security.md#tools-and-scanners)|
|Workflow change|`make ci-workflows-check` and the actionlint command below|
|Document move or rewrite|`git diff --check`, `bash scripts/check-lengths.sh`, source-to-destination coverage, and local link/anchor inspection|
|Release|Green CI on the exact commit under [release](release.md#release-gates)|

CI also checks both live-tag vet passes, tidy no-op, SDK dependency boundaries, Windows/macOS vet, generated-doc freshness, wiki preview, govulncheck, full-history gitleaks, and gosec through golangci-lint. Keep these gates. CodeQL reports Go findings as code-scanning alerts under the trigger rules below; it is not part of `CI required`, a required validation run, or a merge or release gate. The manager checks exact-head results under [landing](workflow.md#landing-a-slice); a failed, skipped, cancelled, missing, or pending required validation run does not pass. Review-only work is optional and cannot replace or waive an actual validation run.

## Workflow triggers

CI runs for every PR targeting master, every master push, and manual dispatch, including docs-only changes. It retains all existing checks and adds offline workflow regressions. `CI required` always evaluates the Go, lint, and security job results and their tested SHA; failed or skipped dependencies fail the aggregate. Every source-validation checkout selects the PR head or event SHA, disables persisted credentials, and asserts and records source identity.

|Workflow|Master PR and push paths|Other events|
|-|-|-|
|CI|All paths|Manual|
|CodeQL|All master pushes; no PR runs|Monday 03:00 UTC and manual|
|Tools|`.tool-versions`, `go.mod`, `go.sum`, workflows, `scripts/tools-outdated.sh`, `scripts/test-tools-outdated.py`, `scripts/check-workflow-pins.py`, `scripts/test-ci-workflows.py`|Weekly schedule and manual|
|Wiki|`docs/wiki/**`, `scripts/wiki-sync.sh`, `scripts/test-wiki-publication.py`, `.github/workflows/wiki.yml`, `scripts/ci-evidence.py`, `scripts/test-ci-evidence.py`|Manual read-only preview|

The [release binaries](../docs/design/release-binaries.md) workflow is the only other job with write permissions; `scripts/test-ci-workflows.py` pins its trigger, gates, and per-job permissions. CI publishes the Wiki only on a push to current master after `CI required` succeeds. The `Wiki publish` job checks the checkout against the event SHA and the Go job's tested SHA, uses the master-only `wiki` environment, and alone receives job-scoped `contents: write`. The `wiki-publish-${{ github.sha }}` group permits one running publisher per source SHA without cancellation; different SHAs use separate groups. Stale-source rejection and manager-serialized landings control ordering across SHAs. The script checks public master before cloning and immediately before pushing. Every other event previews; the separate Wiki workflow always renders a read-only preview, and CI retains its unconditional preview. Manual publishing is forbidden.

Run `make ci-workflows-check` for offline regression tests and `actionlint` from the worktree root with the manager-provided tool for YAML and Actions syntax validation. `python3 scripts/test-ci-workflows.py` covers trigger paths, SHA pins and version comments, exact permissions, checkout credentials, fork token controls, exact-head assertions, aggregate failure and skipped-job results, and the sole gated publisher. `python3 scripts/test-wiki-publication.py` uses a Git stub to reject invalid source SHAs and stale or moving master without pushing, verify source and run provenance, and prevent credential leaks. These checks do not prove GitHub event delivery, publication, CodeQL uploads, or ruleset enforcement. The manager proves real PR and master runs, deliberate red runs, and settings separately under the [manual evidence procedure](workflow.md#manual-ci-evidence). Validation concurrency preserves each independent run and attempt; only the manager cancels superseded heads after checking their SHAs.

## Live verification

Live tests and helpers live in `livetest/`, separate from root unit tests. These compile-only and vet commands make no API calls:

```sh
go test -tags live -run '^$' ./livetest/
go test -tags livewrite -run '^$' ./livetest/
go vet -tags live ./...
go vet -tags livewrite ./...
```

`TestLiveEvidence404` (tag `live`) records the absence replies of decision-read routes for random nonexistent IDs, using GET only; it runs only with `VNGCLOUD_LIVE_EVIDENCE=1` and writes keys and kinds to `VNGCLOUD_EVIDENCE_OUT` inside a `0700` directory. Its results live in the [absence evidence](../docs/design/decision-reads-evidence.md) design.

Run `make live` or any other live verification only when the brief asks for live verification, including read-only runs. Only the manager performs authorized live verification under the [worktree credential rule](workflow.md#worktrees-and-parallel-work); workers report required live checks to the manager. `make live` calls the real API and needs `.env`; never read its values into context. Compilation is not live verification. Live writes also require the approvals, gates, serialization, and cleanup in [live data](live-data.md).
