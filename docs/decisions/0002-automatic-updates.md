# 0002: How twisty keeps its dependencies current and its containers published

- Status: Proposed (recommendation: option A)
- Issue: YOBR-217

## Scope

This repo is responsible for two things only: keeping its dependencies up to date, and publishing the image and chart when they change. Deploying a release is out of scope here.

## Context

Nothing here pins versions automatically today; no Dependabot or Renovate config exists. What gets updated:

| # | Use case | Where it is pinned |
|---|----------|--------------------|
| 1 | Go modules | `go.mod` |
| 2 | Go toolchain | `.tool-versions`, `go.mod`, `Dockerfile` (`golang:1.27`) |
| 3 | Dockerfile base images | `Dockerfile` (`distroless/static-debian12`) |
| 4 | GitHub Actions | `.github/workflows/*.yml` |
| 5 | Helm chart third-party images | `deploy/helm/twisty/values.yaml` (Valhalla, Overpass) |

Publishing is already automatic on a `v*` tag (`image.yml`, `chart.yml`). An update is "done" here when it is merged, CI is green, and a tag has published the image and chart.

## Decision drivers

- Covers all five use cases, or says which it does not.
- Low upkeep: no new service to run.
- Updates reach a tagged, published image and chart without manual steps, with a human only for breaking changes.
- CI (`image.yml`, `chart.yml`, tests) is the safety net, so the tool must open normal PRs.

## Options

### A. Dependabot
Add `.github/dependabot.yml` with `gomod`, `docker`, `github-actions` and `helm` ecosystems, grouped weekly. An agent-assigned issue per update PR checks CI and merges, then cuts the release tag.

- Pros: GitHub-native, free, nothing to host. Covers 1, 3 and 4 well, and 2 for `go.mod` and `Dockerfile`.
- Cons: Does not read `.tool-versions`. Unverified whether the `helm` ecosystem bumps image tags inside `values.yaml` (use case 5). Breaking-change detection is semver only.

### B. Renovate
Renovate app or workflow with a shared preset.

- Pros: Covers all five, including `.tool-versions` (`asdf` manager) and `values.yaml` images (`helm-values` manager). Better grouping and a dependency dashboard.
- Cons: Another app and token to trust and configure. Bigger config.

### C. Dependabot plus auto-merge on green CI
- Pros: Fewest moving parts.
- Cons: No tag or published image follows the merge, and a Valhalla or Overpass bump (use case 5) could trigger a long region rebuild unreviewed.

## Per use case

| # | Dependabot (A) | Renovate (B) | Breaking means | Human gate |
|---|----------------|--------------|----------------|------------|
| 1 Go modules | Yes | Yes | Major version, or tests fail | Only if breaking |
| 2 Go toolchain | Partial (no `.tool-versions`) | Yes | Tests fail on the new Go | Only if breaking |
| 3 Base images | Yes | Yes | Debian major bump, tag scheme change | Only if breaking |
| 4 GitHub Actions | Yes | Yes | Major tag | Only if breaking |
| 5 Helm images | To verify | Yes | Any bump that needs a region rebuild | Always |

## Recommendation

Option A. Add a small scheduled check for `.tool-versions`, and verify use case 5 in a trial PR; if either gap is large, switch detection to B.

## Decisions for you

1. Option A, B or C?
2. Should Valhalla and Overpass bumps always go to a human?
3. Should the agent cut the release tag after merging, or does a human?
