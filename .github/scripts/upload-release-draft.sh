#!/usr/bin/env bash
set -euo pipefail

tag=$1
title=$2
notes=$3
shift 3
repo=${GITHUB_REPOSITORY:?}

for asset in "$@"; do
  if [[ ! -s "$asset" ]]; then
    echo "::error::Missing or empty Release asset: $asset"
    exit 1
  fi
done

draft=$(gh release list --repo "$repo" --limit 1000 --json tagName,isDraft \
  | jq -r --arg tag "$tag" '.[] | select(.tagName == $tag) | .isDraft')
case "$draft" in
  false)
    echo "::error::Release $tag is already published."
    exit 1
    ;;
  true) ;;
  '')
    gh release create "$tag" --repo "$repo" --draft --verify-tag --title "$title" --notes "$notes"
    ;;
  *)
    echo "::error::More than one release matched $tag."
    exit 1
    ;;
esac

gh release upload "$tag" "$@" --repo "$repo" --clobber
release=$(gh release view "$tag" --repo "$repo" --json isDraft,assets,url)
for asset in "$@"; do
  size=$(stat -c '%s' "$asset")
  jq -e --arg name "${asset##*/}" --argjson size "$size" \
    '.isDraft and any(.assets[]; .name == $name and .size == $size and .state == "uploaded")' \
    <<<"$release" >/dev/null
done
jq -r '"Draft Release: " + .url' <<<"$release" >> "$GITHUB_STEP_SUMMARY"
