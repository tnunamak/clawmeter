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
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "The tag must look like v1.2.3, not: ${tag}" >&2
  exit 2
fi
version="${tag#v}"
package_id="tnunamak.Clawmeter"
manifest_dir="${2:-packaging/winget/out/manifests/t/tnunamak/Clawmeter/${version}}"
fork_repo="${WINGET_FORK_REPO:-tnunamak/winget-pkgs}"
upstream_repo="${WINGET_UPSTREAM_REPO:-microsoft/winget-pkgs}"
fork_owner="${fork_repo%%/*}"
branch="${WINGET_BRANCH:-add-clawmeter-${version}}"
work_root="${WINGET_WORK_ROOT:-${HOME}/.tmp}"
dry_run="${WINGET_DRY_RUN-0}"
case "$dry_run" in
  0|1) ;;
  *) echo "WINGET_DRY_RUN must be 0 or 1" >&2; exit 2 ;;
esac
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
    --jq '.[] | select(.head.repo.full_name == "'"${fork_repo}"'") | select((.title | startswith("New package: '"${package_id}"' version ")) or (.title | startswith("New version: '"${package_id}"' version "))) | [.number, .title, .html_url, .head.ref, .head.sha] | @tsv'
}

pending_package_version() {
  local pr_number="$1" head_sha="$2" files file relative found_path="" found_version="" content current_head
  [[ "$pr_number" =~ ^[1-9][0-9]*$ && "$head_sha" =~ ^[a-f0-9]{40}$ ]] || return 1
  files="$(gh api "repos/${upstream_repo}/pulls/${pr_number}/files" -X GET -f per_page=100 --paginate \
    --jq '.[] | select(.status != "removed") | .filename' 2>/dev/null)" || return 1
  while IFS= read -r file; do
    [[ "$file" == "$target_parent/"*"/$package_id.installer.yaml" ]] || continue
    relative="${file#"$target_parent"/}"
    relative="${relative%"/$package_id.installer.yaml"}"
    [[ "$relative" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && -z "$found_path" ]] || return 1
    found_path="$file"
    found_version="$relative"
  done <<<"$files"
  [[ -n "$found_path" ]] || return 1

  content="$(gh api "repos/${fork_repo}/contents/${found_path}?ref=${head_sha}" \
    -H 'Accept: application/vnd.github.raw+json' 2>/dev/null)" || return 1
  # The mutable PR file list is not a substitute for the immutable head.
  current_head="$(gh api "repos/${upstream_repo}/pulls/${pr_number}" --jq '.head.sha' 2>/dev/null)" || return 1
  [[ "$current_head" == "$head_sha" ]] || return 1
  awk -v package="$package_id" -v version="$found_version" '
    function scalar(text) {
      sub(/^[^:]*:[[:space:]]*/, "", text)
      sub(/[[:space:]]+$/, "", text)
      return text
    }
    /^PackageIdentifier:/ { identifiers++; if (scalar($0) != package) invalid = 1 }
    /^PackageVersion:/ { versions++; if (scalar($0) != version) invalid = 1 }
    /^ManifestType:/ { types++; if (scalar($0) != "installer") invalid = 1 }
    END {
      if (invalid || identifiers != 1 || versions != 1 || types != 1) exit 1
      print version
    }
  ' <<<"$content"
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

require_not_older_than_pending() {
  local number="$1" head_sha="$2" pending_version newest
  if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
      ! pending_version="$(pending_package_version "$number" "$head_sha")"; then
    echo "refusing to replace an open PR with an unrecognized version" >&2
    exit 1
  fi
  newest="$(printf '%s\n' "$version" "$pending_version" | sort -V | tail -n 1)"
  if [[ "$newest" != "$version" ]]; then
    echo "refusing to replace newer pending version ${pending_version} with ${version}" >&2
    exit 1
  fi
}

if [[ ! -d "$manifest_dir" ]]; then
  echo "missing manifest directory: $manifest_dir" >&2
  exit 1
fi
manifest_dir="$(cd "$manifest_dir" && pwd)"
snapshot_root="$(mktemp -d)"
workdir=""
cleanup() {
  rm -rf -- "$snapshot_root"
  if [[ -n "$workdir" ]]; then
    if [[ "${WINGET_KEEP_WORKTREE:-0}" != "1" ]]; then
      rm -rf -- "$workdir"
    else
      echo "kept worktree: $workdir"
    fi
  fi
}
trap cleanup EXIT

valid_manifest_set() (
  local dir="$1" name
  shopt -s nullglob dotglob
  local entries=("$dir"/*)
  (( ${#entries[@]} == 3 )) || return 1
  for name in "$package_id.yaml" "$package_id.installer.yaml" "$package_id.locale.en-US.yaml"; do
    [[ -f "$dir/$name" && ! -L "$dir/$name" ]] || return 1
  done
)
snapshot_dir="$snapshot_root/manifests"
if ! valid_manifest_set "$manifest_dir" ||
    ! cp -a -- "$manifest_dir" "$snapshot_dir" ||
    ! valid_manifest_set "$snapshot_dir"; then
  echo "refusing to submit: incomplete manifest set for $package_id $version" >&2
  exit 1
fi
manifest_dir="$snapshot_dir"

# Check the snapshot's complete package/version identity before any upstream
# lookup. Minimal dry-run fixtures may omit both fields, as before.
for manifest in "$manifest_dir/$package_id.yaml" "$manifest_dir/$package_id.installer.yaml" "$manifest_dir/$package_id.locale.en-US.yaml"; do
  locale=0
  [[ "$manifest" != "$manifest_dir/$package_id.locale.en-US.yaml" ]] || locale=1
  if ! awk -v package="$package_id" -v version="$version" -v dry="$dry_run" -v locale="$locale" '
    function scalar(text) {
      sub(/^[^:]*:[[:space:]]*/, "", text)
      sub(/[[:space:]]+$/, "", text)
      return text
    }
    /^PackageIdentifier:/ { identifiers++; if (scalar($0) != package) invalid = 1 }
    /^PackageVersion:/ { versions++; if (scalar($0) != version) invalid = 1 }
    locale {
      key = $0
      sub(/[[:space:]]*:.*$/, "", key)
      single = sprintf("%c", 39)
      if (key == "PackageName" || key == "\"PackageName\"" || key == single "PackageName" single) {
        names++
        if (scalar($0) != "Clawmeter") invalid = 1
      }
    }
    END {
      full_identity = identifiers == 1 && versions == 1
      minimal_dry_run = dry == 1 && identifiers == 0 && versions == 0
      if (invalid || (!full_identity && !minimal_dry_run)) exit 1
      if (locale && names != 1 && !(minimal_dry_run && names == 0)) exit 1
    }
  ' "$manifest"; then
    echo "refusing to submit: manifest package, name, or version is invalid in ${manifest##*/}" >&2
    exit 1
  fi
done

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

# Generated manifests have full identity metadata. A dry-run fixture may omit
# all three fields; its exact filename and requested version still select it.
shopt -s nullglob
installer_manifests=("$manifest_dir"/*.installer.yaml "$manifest_dir"/*.installer.yml)
shopt -u nullglob
if (( ${#installer_manifests[@]} != 1 )) ||
    [[ "${installer_manifests[0]}" != "$manifest_dir/$package_id.installer.yaml" ||
       ! -f "${installer_manifests[0]}" || -L "${installer_manifests[0]}" ]]; then
  echo "refusing to submit: expected exactly one selected installer manifest for $package_id" >&2
  exit 1
fi
if ! installer_url="$(awk -v package="$package_id" -v version="$version" -v dry="$dry_run" '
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
    asset_path = value
    sub(/[?#].*$/, "", asset_path)
    if (asset_path ~ /\/$/) invalid = 1
    if (url != "" && url != value) invalid = 1
    url = value
  }
  END {
    end_record()
    full_identity = identifiers == 1 && versions == 1 && types == 1
    minimal_dry_run = dry == 1 && identifiers == 0 && versions == 0 && types == 0
    if (invalid || (!full_identity && !minimal_dry_run) || lists != 1 || records == 0 || url == "") exit 1
    print url
  }
' "${installer_manifests[0]}")"; then
  echo "refusing to submit: installer manifest package, version, or InstallerUrl is invalid or ambiguous" >&2
  exit 1
fi

release_url="https://github.com/tnunamak/clawmeter/releases/download/${tag}"
case "$installer_url" in
  "$release_url/ClawmeterSetup.exe"|"$release_url/clawmeter-windows-amd64.exe") ;;
  *) echo "refusing to submit: InstallerUrl does not name a Clawmeter release asset for $tag" >&2; exit 1 ;;
esac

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
existing_head=""
if (( ${#existing_package_prs[@]} == 1 )); then
  existing_package_pr="${existing_package_prs[0]}"
  existing_number="$(cut -f1 <<<"$existing_package_pr")"
  require_owned_pr "$existing_number"
  existing_head="$(cut -f5 <<<"$existing_package_pr")"
  require_not_older_than_pending "$existing_number" "$existing_head"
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
  # A script-owned PR whose title was edited is not in the title listing. It gets the same version check and head lease.
  require_owned_pr "$existing_pr"
  if ! existing_head="$(gh api "repos/${upstream_repo}/pulls/${existing_pr}" --jq '.head.sha')" ||
      [[ ! "$existing_head" =~ ^[a-f0-9]{40}$ ]]; then
    echo "refusing to submit: could not read the open pull request head" >&2
    exit 1
  fi
  require_not_older_than_pending "$existing_pr" "$existing_head"
fi

# The push may only replace the fork branch as it is now. With a pull request that is its validated head. With none, a branch created by someone
# else after this point must not be overwritten: lease on the branch as read here, or on its absence (an empty lease means "must not exist").
lease_head="$existing_head"
if [[ -z "$lease_head" && "$dry_run" != "1" ]]; then
  if branch_ref="$(gh api "repos/${fork_repo}/git/ref/heads/${branch}" --jq '.object.sha' 2>&1)"; then
    if [[ ! "$branch_ref" =~ ^[a-f0-9]{40}$ ]]; then
      echo "refusing to submit: could not read the fork branch head" >&2
      exit 1
    fi
    lease_head="$branch_ref"
  elif [[ "$branch_ref" != *"(HTTP 404)"* ]]; then
    echo "refusing to submit: could not read the fork branch head" >&2
    exit 1
  fi
fi

mkdir -p "$work_root"
workdir="$(mktemp -d "${work_root%/}/winget-pkgs.XXXXXX")"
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

printf -v installer_line '\n- Installer: %s' "$installer_url"

body="$(cat <<EOF
${ownership_marker}

## Package Details

- Package: ${package_id}
- Version: ${version}
- Release: https://github.com/tnunamak/clawmeter/releases/tag/${tag}${installer_line}

Clawmeter is a system tray and CLI quota meter for AI coding tools.
EOF
)"

if [[ "$dry_run" == "1" ]]; then
  echo "Dry run: would push ${fork_repo}:${branch}"
  echo "Dry run: would create/update PR against ${upstream_repo}:master"
  echo "PR title: ${title}"
  printf "PR body:\n%s\n" "$body"
  exit 0
fi

git push "--force-with-lease=refs/heads/${branch}:${lease_head}" origin "$branch"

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
