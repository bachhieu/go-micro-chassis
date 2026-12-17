#!/bin/sh
# Compares the exported API of every module with a git revision:
#
#   scripts/api-diff.sh v0.1.0
#
# It prints the incompatible and the compatible changes, and never fails
# because of them: before v1 they are allowed, when the changelog says so.
# The revision is unpacked in a new temporary directory, which stays there.
set -eu

base=${1:?usage: scripts/api-diff.sh REVISION}
apidiff="go run golang.org/x/exp/cmd/apidiff@${APIDIFF_VERSION:?set by make api-diff}"
root=$(pwd)
tmp=$(mktemp -d)
mkdir "$tmp/base"
git archive "$base" | tar -x -C "$tmp/base"

for mod in $(git ls-files 'go.mod' '*/go.mod'); do
	dir=$(dirname "$mod")
	case $dir in examples/*) continue ;; esac
	path=$(awk '$1 == "module" { print $2 }' "$mod")
	echo "## $path"
	if [ ! -f "$tmp/base/$mod" ]; then
		echo "new module"
		continue
	fi
	(cd "$tmp/base/$dir" && $apidiff -m -w "$tmp/old.export" "$path")
	(cd "$root/$dir" && $apidiff -m "$tmp/old.export" "$path")
done
