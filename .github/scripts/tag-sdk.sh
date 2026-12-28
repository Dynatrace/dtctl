#!/usr/bin/env bash
# Tags sdk/vX.Y.Z at the commit of the dtctl release TAG, when that release raised
# the sdk version; when it did not, checks that the existing sdk tag holds the
# same sdk/. Idempotent: an existing, matching tag is left alone.
#
# Used by .github/workflows/release.yml, in the release-please job right after a
# release is created (before the next release PR is opened) and in the tag-sdk
# job (a re-check, or the retag_sdk recovery).
#
# Env: GH_TOKEN (contents: write), REPO (owner/name), TAG (vX.Y.Z).
set -euo pipefail
# TAG can come from a hand-typed recovery input, and a Go module tag is
# effectively permanent once the proxy observes it. Reject anything that is
# not a release tag rather than minting a ref nobody can retract.
# Hyphens are disallowed inside the prerelease on purpose: that is what
# rejects a Go pseudo-version (v0.0.0-00010101000000-000000000000) while
# still accepting a release candidate (v0.36.0-rc.1). Kept in a variable
# because an inline =~ pattern is parsed differently by other shells.
release_tag_re='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$'
if [[ ! "$TAG" =~ $release_tag_re ]]; then
  echo "::error::Refusing to tag: '$TAG' is not a release tag (vX.Y.Z[-rc.N])."
  exit 1
fi
# Resolve the commit release-please tagged, rather than trusting HEAD.
# /commits/<ref> dereferences to a commit whether the tag is lightweight
# or annotated; Go needs the tag to point at the commit either way.
sha=$(gh api "repos/$REPO/commits/$TAG" --jq '.sha')
echo "Release $TAG is at $sha"
# The sdk's own version, as the release commit's manifest records it.
sdk_version=$(gh api "repos/$REPO/contents/.release-please-manifest.json?ref=$sha" \
  -H "Accept: application/vnd.github.raw" | jq -r '.sdk')
sdk_tag="sdk/v$sdk_version"
if [[ ! "v$sdk_version" =~ $release_tag_re ]]; then
  echo "::error::The manifest at $TAG has no valid sdk version ('$sdk_version')."
  exit 1
fi
# The sdk/ tree of a commit: equal trees mean identical sdk/ contents.
sdk_tree() { gh api "repos/$REPO/git/trees/$1" --jq '.tree[] | select(.path == "sdk") | .sha'; }
if existing=$(gh api "repos/$REPO/commits/$sdk_tag" --jq '.sha' 2>/dev/null); then
  # The release did not raise the sdk version. The require then names this
  # older tag, so its sdk/ must be the release's sdk/.
  if [ "$(sdk_tree "$existing")" != "$(sdk_tree "$sha")" ]; then
    echo "::error::$sdk_tag exists at $existing, but sdk/ changed between it and $TAG. The release requires a tag without those changes: release the sdk in a follow-up release."
    exit 1
  fi
  echo "$sdk_tag already exists and sdk/ is unchanged — nothing to do."
  exit 0
fi
# A missing tag is created only at the release that raised the sdk
# version. Otherwise the tag belongs at an earlier release, and tagging
# this commit would give that release a different sdk/.
parent=$(gh api "repos/$REPO/commits/$sha" --jq '.parents[0].sha')
prev_version=$(gh api "repos/$REPO/contents/.release-please-manifest.json?ref=$parent" \
  -H "Accept: application/vnd.github.raw" | jq -r '.sdk')
if [ "$prev_version" = "$sdk_version" ]; then
  echo "::error::$sdk_tag is missing, but $TAG did not raise the sdk version ($sdk_version before and after). Dispatch with retag_sdk set to the release that raised it."
  exit 1
fi
gh api "repos/$REPO/git/refs" \
  -f "ref=refs/tags/$sdk_tag" \
  -f "sha=$sha" >/dev/null
echo "Created $sdk_tag at $sha"
