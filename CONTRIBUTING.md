# Contributing to idea-editor

Thanks for your interest! Contributions follow the "small, direct,
surgical" discipline: no drive-by formatting, refactors, or dependency
upgrades in the same PR as a fix.

## How to Contribute

1. Fork the repository and branch (`<type>/<short-desc>`).
2. Keep the change small and direct — one concern per PR.
3. Commit messages follow Conventional Commits (`feat:` / `fix:` / `docs:`
   / `test:` / `chore:`).
4. **Sign every commit with DCO**: `git commit -s` (adds `Signed-off-by`).
5. Run the gates locally before opening a PR:
   - Go side: `go test -count=1 ./...` (includes the boundary gate);
   - Frontend: `cd frontend && npm run test`.
6. CI runs the same gates plus serialized checks.

## DCO (Developer Certificate of Origin)

- Each commit's `Signed-off-by` declares the author may submit the code
  and agrees to its release under the project license (Apache-2.0).
- DCO is enforced via branch protection; unsigned PRs cannot merge.
- DCO over CLA, deliberately: lower barrier, per-commit declaration, no
  copyright assignment — practical for a small-maintainer project.

## Quality Baselines (from the workspace constitution)

- Layered architecture: domain does not depend on app/adapters/UI;
  cross-product local replaces are forbidden.
- Gates are never bypassed: `-count=1` is mandatory (cache-safe runs).
- New capabilities follow proposal → verification slice → implementation;
  no "drive-by features".

## Code of Conduct

- Be kind: critique code, not people.
- Maintainer response expectation: weekly cadence (not a promise); align
  on large changes via an issue before implementing.