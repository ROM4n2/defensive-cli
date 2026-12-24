#!/usr/bin/env bash
# Synthetic merge commits; no remote, no credentials, no real branch edits.
set -euo pipefail
script=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/docs-only.sh
policy=$(dirname "$script")/docs-only-paths.txt
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
git init -q -b main "$tmp/repo"
cd "$tmp/repo"
git config user.name fixture
git config user.email fixture@example.invalid
git config commit.gpgsign false
git config core.autocrlf false
git config core.filemode true
mkdir -p .github/ci
cp "$policy" .github/ci/docs-only-paths.txt
printf 'readme\n' > README.md
printf 'readme en\n' > README.en.md
printf 'code\n' > app.go
git add .
git commit -qm base
base=$(git rev-parse HEAD)

expect() {
    local want=$1 got
    shift
    got=$(bash "$script" "$@")
    if [[ "$got" != "$want" ]]; then
        printf 'expected %s, got %s (%s)\n' "$want" "$got" "$*" >&2
        exit 1
    fi
}
start() {
    git checkout -q --detach "$base"
    git checkout -qb "pr-$1"
}
finish() {
    local head
    git add -A
    git commit -qm change
    head=$(git rev-parse HEAD)
    git checkout -q --detach "$base"
    git merge --no-ff --no-edit -q "$head"
    expect "$1" pull_request "$base" "$head"
}

start prose
echo more >> README.md
echo more >> README.en.md
finish docs
head=$(git rev-parse HEAD^2)
expect full push "$base" "$head"
expect full workflow_call "$base" "$head"
expect full merge_group "$base" "$head"
expect full pull_request "$head" "$base"
# A required Git read failure cannot be treated as no changed files.
git_bin=$(command -v git)
mkdir "$tmp/bin"
cat > "$tmp/bin/git" <<'SH'
#!/usr/bin/env bash
[[ "$1" != diff ]] || exit 128
exec "$FIXTURE_GIT_BIN" "$@"
SH
chmod +x "$tmp/bin/git"
FIXTURE_GIT_BIN="$git_bin" PATH="$tmp/bin:$PATH" expect full pull_request "$base" "$head"
expect full pull_request 0000000000000000000000000000000000000000 "$head"

start mixed
echo more >> README.md
echo more >> app.go
finish full

start add
echo new > new.md
finish full

start delete
rm README.md
finish full

start rename
git mv README.md renamed.md
finish full

start mode
chmod +x README.md
finish full

start strange
printf 'weird\n' > $'README.md\nextra'
finish full

start policy
echo app.go >> .github/ci/docs-only-paths.txt
echo more >> app.go
finish full

start empty
git commit -q --allow-empty -m empty
empty_head=$(git rev-parse HEAD)
git checkout -q --detach "$base"
git merge --no-ff --no-edit -q "$empty_head"
expect full pull_request "$base" "$empty_head"

git checkout -q --detach "$head"
expect full pull_request "$base" "$head"

# A missing base policy or a failed Git read must not produce docs scope.
git checkout -q --detach "$base"
git rm -q .github/ci/docs-only-paths.txt
git commit -qm 'base without policy'
missing=$(git rev-parse HEAD)
git checkout -qb pr-no-policy
echo more >> README.md
git add README.md
git commit -qm change
no_policy_head=$(git rev-parse HEAD)
git checkout -q --detach "$missing"
git merge --no-ff --no-edit -q "$no_policy_head"
expect full pull_request "$missing" "$no_policy_head"

echo 'docs-only classifier fixtures passed'
