#!/bin/sh
# Copies the license and notice files of Go and of every module compiled into the given
# packages, as their licenses ask of whoever distributes the binaries.
# Usage: copy_go_licenses.sh OUTPUT PACKAGE...
set -eu
output=$1
shift
mkdir -p "$output/go"
cp "$(go env GOROOT)/LICENSE" "$output/go/LICENSE"
modules=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' "$@" | sort -u)
printf '%s\n' "$modules" | while read -r module directory; do
  test -n "$module" || continue
  mkdir -p "$output/$module"
  find "$directory" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) -exec cp {} "$output/$module/" \;
  if test -z "$(ls "$output/$module")"; then
    echo "$module has no license file" >&2
    exit 1
  fi
done
