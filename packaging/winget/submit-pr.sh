#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
Usage: packaging/winget/submit-pr.sh vX.Y.Z [manifest-dir]

Creates or updates the Clawmeter WinGet PR from a generated manifest directory.

Environment:
  GH_TOKEN              GitHub token that can push to the WinGet fork and open PRs
  WINGET_FORK_REPO     Fork repo, default: tnunamak/winget-pkgs
  WINGET_UPSTREAM_REPO Upstream repo, default: microsoft/winget-pkgs
  WINGET_BRANCH        Branch name when no Clawmeter PR is open,
                       default: add-clawmeter-<version>
  WINGET_WORK_ROOT     Scratch root, default: ~/.tmp
  WINGET_DRY_RUN=1     Prepare the branch locally but do not push or open/edit a PR
EOF
}

if [[ $# -lt 1 || $# -gt 2 ]]; then
  usage
  exit 2
fi

tag="$1"
version="${tag#v}"
package_id="tnunamak.Clawmeter"
manifest_dir="${2:-packaging/winget/out/manifests/t/tnunamak/Clawmeter/${version}}"
fork_repo="${WINGET_FORK_REPO:-tnunamak/winget-pkgs}"
upstream_repo="${WINGET_UPSTREAM_REPO:-microsoft/winget-pkgs}"
fork_owner="${fork_repo%%/*}"
branch="${WINGET_BRANCH:-add-clawmeter-${version}}"
work_root="${WINGET_WORK_ROOT:-${HOME}/.tmp}"
dry_run="${WINGET_DRY_RUN:-0}"
target_parent="manifests/t/tnunamak/Clawmeter"
ownership_marker='<!-- clawmeter-winget-submit:v1 -->'

package_exists_upstream() {
  local response
  if response="$(gh api --include "repos/${upstream_repo}/contents/${target_parent}" 2>/dev/null)"; then
    return 0
  fi
  if [[ "$response" =~ ^HTTP/[^[:space:]]+[[:space:]]+404([[:space:]]|$) ]]; then
    return 1
  fi
  echo "upstream package lookup failed" >&2
  return 2
}

open_package_prs() {
  gh api "repos/${upstream_repo}/pulls" \
    -X GET \
    -f state=open \
    -f per_page=100 \
    --paginate \
    --jq '.[] | select(.head.repo.full_name == "'"${fork_repo}"'") | select((.title | startswith("New package: '"${package_id}"' version ")) or (.title | startswith("New version: '"${package_id}"' version "))) | [.number, .title, .html_url, .head.ref] | @tsv'
}

current_branch_pr() {
  gh api "repos/${upstream_repo}/pulls" \
    -X GET \
    -f "head=${fork_owner}:${branch}" \
    -f state=open \
    --jq '.[0].number // empty'
}

require_owned_pr() {
  local number="$1" pr_body
  if [[ ! "$number" =~ ^[0-9]+$ ]] ||
      ! pr_body="$(gh api "repos/${upstream_repo}/pulls/${number}" --jq '.body // ""')"; then
    echo "refusing to submit: could not verify pull request ownership" >&2
    return 1
  fi
  if ! grep -Fxq -- "$ownership_marker" <<<"$pr_body"; then
    echo "refusing to submit: pull request not created by this script (#${number})" >&2
    return 1
  fi
}

if [[ ! -d "$manifest_dir" ]]; then
  echo "missing manifest directory: $manifest_dir" >&2
  exit 1
fi
manifest_dir="$(cd "$manifest_dir" && pwd)"

# Generated installer manifests use unquoted, single-line scalar values.
# Reject unfamiliar or ambiguous forms rather than guessing a release asset.
shopt -s nullglob
installer_manifests=("$manifest_dir"/*.installer.yaml "$manifest_dir"/*.installer.yml)
shopt -u nullglob
if (( ${#installer_manifests[@]} != 1 )) ||
    [[ "${installer_manifests[0]}" != "$manifest_dir/$package_id.installer.yaml" ||
       ! -f "${installer_manifests[0]}" || -L "${installer_manifests[0]}" ]]; then
  echo "refusing to submit: expected exactly one selected installer manifest for $package_id" >&2
  exit 1
fi
if ! installer_url="$(awk -v package="$package_id" -v version="$version" '
  function scalar(text) {
    sub(/^[^:]*:[[:space:]]*/, "", text)
    sub(/[[:space:]]+$/, "", text)
    return text
  }
  /^PackageIdentifier:/ { identifiers++; if (scalar($0) != package) invalid = 1 }
  /^PackageVersion:/ { versions++; if (scalar($0) != version) invalid = 1 }
  /^ManifestType:/ { types++; if (scalar($0) != "installer") invalid = 1 }
  function end_record() {
    if (record && urls_in_record != 1) invalid = 1
    record = urls_in_record = 0
  }
  /^Installers:[[:space:]]*$/ {
    end_record()
    lists++
    in_installers = 1
    entry_indent = -1
    next
  }
  /^[^[:space:]#-][^:]*:/ {
    end_record()
    in_installers = 0
  }
  in_installers && /^[ ]*-[ ]+/ {
    match($0, /^[ ]*/)
    indent = RLENGTH
    if (entry_indent == -1) entry_indent = indent
    if (indent == entry_indent) {
      end_record()
      record = 1
      records++
    }
  }
  /^[ ]*(-[ ]+)?InstallerUrl[[:space:]]*:/ {
    if (!in_installers || !record) { invalid = 1; next }
    match($0, /^[ ]*/)
    if ($0 ~ /^[ ]*-/ ? RLENGTH != entry_indent : RLENGTH != entry_indent + 2) { invalid = 1; next }
    urls_in_record++
    value = scalar($0)
    # An HTTPS bare URI with no whitespace or formatting characters.
    if (value !~ /^https:\/\/[A-Za-z0-9.-]+(:[0-9]+)?\/[A-Za-z0-9._~:%\/?&=+#@!$*,;-]+$/) invalid = 1
    if (url != "" && url != value) invalid = 1
    url = value
  }
  END {
    end_record()
    if (invalid || identifiers != 1 || versions != 1 || types != 1 || lists != 1 || records == 0 || url == "") exit 1
    print url
  }
' "${installer_manifests[0]}")"; then
  echo "refusing to submit: installer manifest package, version, or InstallerUrl is invalid or ambiguous" >&2
  exit 1
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "missing dependency: gh" >&2
  exit 1
fi
if ! command -v git >/dev/null 2>&1; then
  echo "missing dependency: git" >&2
  exit 1
fi
if [[ "$dry_run" != "1" && -z "${GH_TOKEN:-}" ]]; then
  echo "GH_TOKEN is required unless WINGET_DRY_RUN=1" >&2
  exit 1
fi

if package_exists_upstream; then
  kind="New version"
else
  lookup_status=$?
  [[ "$lookup_status" -eq 1 ]] || exit "$lookup_status"
  kind="New package"
fi

existing_package_pr_output="$(open_package_prs)"
existing_package_prs=()
if [[ -n "$existing_package_pr_output" ]]; then
  mapfile -t existing_package_prs <<<"$existing_package_pr_output"
fi
if (( ${#existing_package_prs[@]} > 1 )); then
  echo "refusing to submit: multiple open ${package_id} WinGet PRs already exist" >&2
  printf '  %s\n' "${existing_package_prs[@]}" >&2
  exit 1
fi
if (( ${#existing_package_prs[@]} == 1 )); then
  existing_package_pr="${existing_package_prs[0]}"
  existing_number="$(cut -f1 <<<"$existing_package_pr")"
  require_owned_pr "$existing_number"
  existing_title="$(cut -f2 <<<"$existing_package_pr")"
  pending_version="${existing_title##* version }"
  if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ || ! "$pending_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "refusing to replace an open PR with an unrecognized version" >&2
    exit 1
  fi
  newest="$(printf '%s\n' "$version" "$pending_version" | sort -V | tail -n 1)"
  if [[ "$newest" != "$version" ]]; then
    echo "refusing to replace newer pending version ${pending_version} with ${version}" >&2
    exit 1
  fi
  existing_url="$(cut -f3 <<<"$existing_package_pr")"
  branch="$(cut -f4 <<<"$existing_package_pr")"
  echo "Reusing open WinGet PR #${existing_number}: ${existing_url}"
  echo "Updating branch ${fork_repo}:${branch} to ${package_id} ${version}."
fi

# Check the selected head before touching any branch, including in dry-run.
existing_pr="$(current_branch_pr)"
if [[ -n "${existing_number:-}" && "$existing_pr" != "$existing_number" ]]; then
  echo "refusing to submit: open pull request changed during verification" >&2
  exit 1
fi
if [[ -n "$existing_pr" && -z "${existing_number:-}" ]]; then
  require_owned_pr "$existing_pr"
fi

mkdir -p "$work_root"
workdir="$(mktemp -d "${work_root%/}/winget-pkgs.XXXXXX")"
cleanup() {
  if [[ "${WINGET_KEEP_WORKTREE:-0}" != "1" ]]; then
    rm -rf "$workdir"
  else
    echo "kept worktree: $workdir"
  fi
}
trap cleanup EXIT

if [[ "$dry_run" != "1" ]]; then
  gh auth setup-git >/dev/null
  # Sync through GitHub so the automation token never needs workflow scope just
  # to carry upstream workflow changes into the fork.
  gh api --method POST "repos/${fork_repo}/merge-upstream" -f branch=master >/dev/null
fi

gh repo clone "$fork_repo" "$workdir" -- --filter=blob:none --sparse
cd "$workdir"
git sparse-checkout set manifests/t/tnunamak/Clawmeter
git remote add upstream "https://github.com/${upstream_repo}.git" 2>/dev/null || true
git fetch upstream master --depth=1
git fetch origin "$branch" --depth=1 || true
git checkout -B "$branch" upstream/master

target_dir="${target_parent}/${version}"
rm -rf "$target_dir"
mkdir -p "$target_parent"
cp -R "$manifest_dir" "$target_dir"

title="${kind}: ${package_id} version ${version}"

git add "$target_dir"
if git diff --cached --quiet; then
  echo "No WinGet manifest changes for ${package_id} ${version}."
  exit 0
else
  git commit -m "$title"
fi

body="$(cat <<EOF
${ownership_marker}

## Package Details

- Package: ${package_id}
- Version: ${version}
- Release: https://github.com/tnunamak/clawmeter/releases/tag/${tag}
- Installer: ${installer_url}

Clawmeter is a system tray and CLI quota meter for AI coding tools.
EOF
)"

if [[ "$dry_run" == "1" ]]; then
  echo "Dry run: would push ${fork_repo}:${branch}"
  echo "Dry run: would create/update PR against ${upstream_repo}:master"
  echo "PR title: ${title}"
  exit 0
fi

git push --force-with-lease origin "$branch"

if [[ -n "$existing_pr" ]]; then
  gh pr edit "$existing_pr" --repo "$upstream_repo" --title "$title" --body "$body"
  echo "Updated PR: https://github.com/${upstream_repo}/pull/${existing_pr}"
else
  gh pr create \
    --repo "$upstream_repo" \
    --base master \
    --head "${fork_owner}:${branch}" \
    --title "$title" \
    --body "$body"
fi
