#!/bin/sh
# Build Calico from this checkout and publish an official release to
# bibibox/calico: draft with 5 assets -> verify draft, tag, names, count and
# SHA-256 -> publish -> verify the tag points at the source commit.
#
#   scripts/release.sh v0.1.0          build, then publish the release
#   scripts/release.sh v0.1.0 --dry    build only (into dist/), no network writes
#
# Publishing requires the GitHub CLI (gh) authenticated with write access to
# bibibox/calico, which must be public, and HEAD pushed to its main branch with
# its Linux and macOS tests passed (a push runs Linux only). An existing tag or
# release is never touched.
#
# install.sh downloads releases/latest/download/calico-<os>-<arch> and
# checksums.txt, so the asset names below are part of the contract.
set -eu

repo=bibibox/calico
bins="calico-darwin-amd64 calico-darwin-arm64 calico-linux-amd64 calico-linux-arm64"
assets="${bins} checksums.txt"

usage() { echo "usage: scripts/release.sh vX.Y.Z [--dry]" >&2; exit 2; }
sha256() { if command -v shasum >/dev/null 2>&1; then shasum -a 256 "$@"; else sha256sum "$@"; fi; }
release_ids() {
  gh api "repos/${repo}/releases?per_page=100" --paginate --jq ".[] | select(.tag_name == \"${version}\") | .id"
}

[ $# -ge 1 ] && [ $# -le 2 ] || usage
version=$1
dry=${2:-}
case "${dry}" in ''|--dry) ;; *) usage ;; esac
case "${version}" in *[!0-9.v]*) usage ;; esac
echo "${version}" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || usage
if [ "${version}" = v0.0.1 ]; then
  echo "v0.0.1 is reserved for the historical source release" >&2
  exit 2
fi
cd "$(dirname "${0}")/.."

if [ -z "${dry}" ]; then
  dirty=$(git status --porcelain)
  if [ -n "${dirty}" ]; then
    echo "commit your changes first: a release is built from what is committed" >&2
    exit 1
  fi
  visibility=$(gh api "repos/${repo}" --jq '.visibility')
  if [ "${visibility}" != public ]; then
    echo "${repo} is ${visibility:-of unknown visibility}, not public; refusing to publish" >&2
    exit 1
  fi
  rev=$(git rev-parse HEAD)
  pushed=$(gh api "repos/${repo}/compare/main...${rev}" --jq .status) || pushed=missing
  case "${pushed}" in
    identical|behind) ;;
    *) echo "${rev} is not on ${repo} main (${pushed}); push it first" >&2; exit 1 ;;
  esac
  passed=$(gh api "repos/${repo}/commits/${rev}/check-runs?per_page=100" --paginate --jq '.check_runs[] | select(.conclusion == "success") | .name')
  for os in ubuntu-latest macos-26-intel; do
    if ! echo "${passed}" | grep -Fqx "test (${os})"; then
      echo "test (${os}) has not passed on ${rev}; test the head of main with: gh workflow run test.yml --repo ${repo} --ref main" >&2
      exit 1
    fi
  done
  releases=$(release_ids)
  tags=$(gh api "repos/${repo}/git/matching-refs/tags/${version}" --jq ".[] | select(.ref == \"refs/tags/${version}\") | .ref")
  if [ -n "${releases}${tags}" ]; then
    echo "${version} already exists in ${repo} (release or tag); refusing to overwrite" >&2
    exit 1
  fi
fi

mkdir -p dist
(cd dist && rm -f ${assets})
for bin in ${bins}; do
  target=${bin#calico-}
  echo "building dist/${bin}"
  GOOS=${target%-*} GOARCH=${target#*-} CGO_ENABLED=0 \
    go build -buildvcs=false -trimpath -ldflags "-s -w -X main.version=${version}" -o "dist/${bin}" .
done
cd dist
sha256 ${bins} > checksums.txt
cat checksums.txt

[ -z "${dry}" ] || exit 0

notes='安装：`curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s -- hub`。也可以直接下载下面对应平台的二进制，并用 checksums.txt 校验。'
gh release create "${version}" ${assets} --repo "${repo}" --target "${rev}" --draft --title "Calico ${version}" --notes "${notes}"

id=$(release_ids)
case "${id}" in
  ''|*[!0-9]*) echo "expected exactly one release for ${version} in ${repo}, found: ${id:-none}" >&2; exit 1 ;;
esac
kept="draft ${id} kept unpublished; inspect it, or delete it with: gh api -X DELETE repos/${repo}/releases/${id}"

want=$({ echo "draft true ${version}"; sha256 ${assets} | sed 's/^/uploaded sha256:/'; } | sort)
got=$(gh api "repos/${repo}/releases/${id}" --jq '"draft \(.draft) \(.tag_name)", (.assets[] | "\(.state) \(.digest)  \(.name)")' | sort)
if [ "${got}" != "${want}" ]; then
  printf 'remote release does not match the draft %s with dist/\n--- want\n%s\n--- got\n%s\n%s\n' "${version}" "${want}" "${got}" "${kept}" >&2
  exit 1
fi
echo "verified draft ${version} and 5/5 assets by name, state and SHA-256"

url=$(gh api -X PATCH "repos/${repo}/releases/${id}" -F draft=false --jq 'select(.draft == false) | .html_url')
[ -n "${url}" ] || { echo "${kept}" >&2; exit 1; }
tagged=$(gh api "repos/${repo}/commits/${version}" --jq .sha)
[ "${tagged}" = "${rev}" ] || { echo "published ${url}, but tag ${version} points at ${tagged:-nothing}, not ${rev}" >&2; exit 1; }
echo "published ${url} from ${rev}"
