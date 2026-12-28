#!/bin/bash
set -euo pipefail
{ set +x; } 2>/dev/null
unset GITHUB_TOKEN GH_TOKEN TAP_GITHUB_TOKEN

COMMONS_VERSION="${1:-}"
COMMONS_REPO="github.com/neetozone/neeto-cli-commons/v2"
ORG="neetozone"

if [ -z "$COMMONS_VERSION" ]; then
  echo "usage: bump.sh <commons version, e.g. v0.3.0>" >&2
  exit 1
fi

for tool in git go gh; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "Required tool not found on PATH: $tool" >&2
    exit 1
  fi
done

: "${GITHUB_ACCESS_TOKEN:?GITHUB_ACCESS_TOKEN is required to fetch neeto-cli-commons}"
export GOPRIVATE="github.com/neetozone/*"
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url.https://${GITHUB_ACCESS_TOKEN}@github.com/neetozone/.insteadOf"
export GIT_CONFIG_VALUE_0=https://github.com/neetozone/
# Only the mint script may see the signing key, not the Go tools and tests.
export -n GITHUB_BOT_PRIVATE_KEY
MINT_SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../assets" && pwd)/mint_github_app_token.sh"

mint_repo_token() {
  GITHUB_APP_TOKEN_REPOSITORIES="$1" GITHUB_APP_TOKEN_PERMISSIONS="$2" GITHUB_BOT_PRIVATE_KEY="${GITHUB_BOT_PRIVATE_KEY:-}" bash "$MINT_SCRIPT" --print
}

repo_git() {
  git -c "url.https://x-access-token:${token}@${repo_url#https://}.insteadOf=${repo_url}" "$@"
}

PRODUCTS=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' products.txt | grep -v '^$')
BRANCH="bump-neeto-cli-commons-${COMMONS_VERSION}"
WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT INT TERM

FAILED=""
OPENED=""
SKIPPED=""
UNPORTED=""

for repo in $PRODUCTS; do
  echo "=== $repo ==="
  target="$WORKDIR/$repo"

  if ! token=$(mint_repo_token "$repo" contents:read); then
    echo "$repo: could not mint a GitHub App token" >&2
    FAILED="$FAILED $repo"
    continue
  fi

  repo_url="https://github.com/${ORG}/${repo}.git"
  if ! repo_git clone --quiet "$repo_url" "$target"; then
    echo "$repo: clone failed" >&2
    FAILED="$FAILED $repo"
    continue
  fi

  set +e
  (
    set -euo pipefail
    cd "$target"

    git config core.hooksPath /dev/null
    git config user.name "neeto-automation-bot[bot]"
    git config user.email "329654883+neeto-automation-bot[bot]@users.noreply.github.com"
    git checkout -q -b "$BRANCH"

    if [ ! -f .neeto-cli.yml ]; then
      echo "$repo: no .neeto-cli.yml — this repo has not been ported to neeto-cli-commons yet" >&2
      exit 4
    fi
    if ! grep -q "${COMMONS_REPO}" go.mod; then
      echo "$repo: go.mod does not require ${COMMONS_REPO} — not ported yet" >&2
      exit 4
    fi

    go mod edit -require="${COMMONS_REPO}@${COMMONS_VERSION}"
    go mod tidy

    if grep -q '^commons_version:' .neeto-cli.yml; then
      sed -i.bak "s|^commons_version:.*|commons_version: ${COMMONS_VERSION}|" .neeto-cli.yml
      rm -f .neeto-cli.yml.bak
    else
      printf 'commons_version: %s\n' "${COMMONS_VERSION}" >> .neeto-cli.yml
    fi

    if ! grep -q "^	${COMMONS_REPO} ${COMMONS_VERSION}\$" go.mod; then
      echo "$repo: go mod tidy dropped ${COMMONS_VERSION} from go.mod" >&2
      exit 5
    fi

    go run "${COMMONS_REPO}/cmd/neeto-cli-sync"

    gofmt -l . | tee /tmp/bump_fmt && test ! -s /tmp/bump_fmt
    go build ./...
    go vet ./...
    go test ./...
    go run "${COMMONS_REPO}/cmd/neeto-cli-sync" --check

    if git diff --quiet; then
      echo "$repo: already on ${COMMONS_VERSION}, nothing to do"
      exit 3
    fi

    git add -A
    git commit -q -m "Bumped neeto-cli-commons to ${COMMONS_VERSION}"
    token=$(mint_repo_token "$repo" contents:write,pull_requests:write)
    repo_git push -q --force origin "${BRANCH}:${BRANCH}"

    export GH_TOKEN="$token" GITHUB_TOKEN="$token"

    existing=$(gh pr list --repo "${ORG}/${repo}" --head "$BRANCH" --state open --json number --jq '.[0].number')
    if [ -n "$existing" ]; then
      echo "$repo: PR #${existing} already open for ${BRANCH}"
      exit 0
    fi

    if ! gh label list --repo "${ORG}/${repo}" --search mergepr --json name --jq '.[].name' | grep -qx mergepr; then
      gh label create mergepr --repo "${ORG}/${repo}" --color d7e8e5 \
        --description "Upon successful completion of the CI, merge the PR."
    fi

    gh pr create \
      --repo "${ORG}/${repo}" \
      --base main \
      --head "$BRANCH" \
      --title "Bumped neeto-cli-commons to ${COMMONS_VERSION}" \
      --label patch \
      --label mergepr \
      --body "Picks up neeto-cli-commons ${COMMONS_VERSION}. The generated files were re-synced and the build, vet, gofmt and test suites all pass. Merging this with the patch label cuts the next release of this CLI."
  )
  status=$?
  set -e

  case $status in
    0) OPENED="$OPENED $repo" ;;
    3) SKIPPED="$SKIPPED $repo" ;;
    4) UNPORTED="$UNPORTED $repo" ;;
    *) echo "$repo: bump failed" >&2; FAILED="$FAILED $repo" ;;
  esac
done

echo
echo "Opened:${OPENED:- none}"
echo "Already current:${SKIPPED:- none}"
echo "Not ported yet:${UNPORTED:- none}"
if [ -n "$FAILED" ] || [ -n "$UNPORTED" ]; then
  echo "Failed:${FAILED:- none}" >&2
  exit 1
fi
