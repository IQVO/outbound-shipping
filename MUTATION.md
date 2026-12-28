# Mutation testing (gremlins)

> Standard: `.claude/rules/fleet/property-and-fuzz-testing.md` section 4. Configuration: `.gremlins.yaml`
> (gremlins v0.6.0, `workers: 1`, `timeout-coefficient: 30`, thresholds `efficacy: 99` and
> `mutant-coverage: 99`, plain numbers: a quoted value reads as 0 in gremlins v0.6.0 and never gates).

## Gates

| Gate | Where | What |
|---|---|---|
| `mutation-fast` (blocking, every PR and push) | `.github/workflows/ci.yml` | `gremlins unleash` on EACH domain package, one at a time, the first failing package fails the job: `shared outboundload shippingpackage billoflading loadreview despatchadvice receiverprofile palletplan palletpolicy`; `timeout-minutes: 30` |
| `make mutation` | `Makefile` (`MUTATION_FAST_PKGS`) | the same list and loop, locally |
| `mutation` (weekly, `harness:red` issue) | `.github/workflows/ci.yml` | `gremlins unleash ./internal/domain` (`make mutation-full`) |

The fast loop already covered every domain package before wave 2, so every class-A aggregate
(`outboundload`, `shippingpackage`, `billoflading`, see PBT.md "Model-based coverage") is mutated on every PR.
Wave 2 only raised the job's timeout from 15 to 30 minutes (the model-based tests run inside gremlins' test
command at rapid's default 100 checks) and added a comment that the CI list must equal `MUTATION_FAST_PKGS`.
`internal/application/usecases` is not mutated by gremlins (application layer, outside `internal/domain`);
its model test was checked with hand mutations (PBT.md).

## Measurement per package

Local, macOS, private `GOCACHE`, `go clean -testcache` before each run, `gremlins unleash ./internal/domain/<pkg>`
with the repo's `.gremlins.yaml` (exactly what CI runs). "Before" is origin/develop (70d29f5), "after" is this
branch.

| Package | Before: killed / lived / not covered | Before: efficacy / mutant coverage | After: killed / lived / not covered | After: efficacy / mutant coverage |
|---|---|---|---|---|
| `shared` | 2 / 0 / 0 | 100% / 100% | 2 / 0 / 0 | 100% / 100% |
| `outboundload` | 57 / 0 / 0 | 100% / 100% | 57 / 0 / 0 | 100% / 100% |
| `shippingpackage` | 40 / 0 / 0 | 100% / 100% | 40 / 0 / 0 | 100% / 100% |
| `billoflading` | 27 / 0 / 0 | 100% / 100% | 27 / 0 / 0 | 100% / 100% |
| `loadreview` | 88 / 0 / 0 | 100% / 100% | 88 / 0 / 0 | 100% / 100% |

Added to the loop later, measured the same way on origin/develop (254232f) with no test change needed:

| Package | Killed / lived / not covered | Efficacy / mutant coverage |
|---|---|---|
| `despatchadvice` | 20 / 0 / 0 | 100% / 100% |
| `receiverprofile` | 9 / 0 / 0 | 100% / 100% |
| `palletplan` | 66 / 0 / 0 | 100% / 100% |
| `palletpolicy` | 15 / 0 / 0 | 100% / 100% |

Every package passes the 99/99 gate; none is left out of the loop, no equivalent mutant is
recorded. (The `.gremlins.yaml` comment dated 2026-11-15 lists 52 mutants for `outboundload`; today's code
yields 57, all killed.)
