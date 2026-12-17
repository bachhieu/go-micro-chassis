#!/bin/sh
# Checks that a module is ready for a release tag, before it is pushed (and
# again in .github/workflows/release.yml):
#
#   scripts/release-check.sh v0.2.0                 # core
#   scripts/release-check.sh database/sqldb/v0.2.0  # adapter
#
# See docs/guide/releasing.md.
set -eu

tag=${1:?usage: scripts/release-check.sh [module/]vX.Y.Z}
version=${tag##*/}
dir=${tag%"$version"}
dir=${dir%/}
dir=${dir:-.}
failed=0

fail() {
	echo "release-check: $1" >&2
	failed=1
}

echo "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || fail "$version is not vX.Y.Z"
case $dir in examples/*) fail "examples are not released" ;; esac
if [ ! -f "$dir/go.mod" ]; then
	fail "$dir has no go.mod"
	exit 1
fi

if grep -q ' => ' "$dir/go.mod"; then
	fail "$dir/go.mod has replace directives: the users of the module do not get them"
fi
if grep -Eq 'bachhieu/go-micro-chassis[^ ]* v0\.0\.0([[:space:]]|$)' "$dir/go.mod"; then
	fail "$dir/go.mod requires a chassis module at v0.0.0: require a released version"
fi
[ -f LICENSE ] || fail "there is no LICENSE file: nobody may use the module, and pkg.go.dev hides its docs"
grep -qF "## [${tag#v}]" CHANGELOG.md || fail "CHANGELOG.md has no section [${tag#v}]"

if [ "$failed" -eq 0 ]; then
	echo "release-check: $tag is ready"
fi
exit "$failed"
