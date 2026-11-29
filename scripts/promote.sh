#!/usr/bin/env bash
# promote.sh: Promotes main into release using a merge commit (--merge) so
# scripts/next-version.sh preserves Conventional Commit history cleanly.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

cd "${ROOT_DIR}"

git fetch origin main release

if git merge-base --is-ancestor origin/main origin/release; then
  echo "release is already up to date with main."
  exit 0
fi

PR_URL=$(gh pr create --base release --head main \
  --title "chore(release): promote main to release" \
  --body "Promote verified main changes to release using a merge commit so SemVer derivation preserves Conventional Commits." \
  || gh pr list --base release --head main --state open --json url -q '.[0].url')

PR_NUM=$(gh pr list --base release --head main --state open --json number -q '.[0].number')
if [[ -z "${PR_NUM}" ]]; then
  echo "Failed to resolve open promotion PR number (${PR_URL})." >&2
  exit 1
fi

echo "Promoting via PR #${PR_NUM}: ${PR_URL}"
gh pr merge "${PR_NUM}" --merge
echo "Promoted main to release cleanly."
