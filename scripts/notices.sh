#!/bin/sh
set -eu
{
  echo "Go standard library"
  cat "$(go env GOROOT)/LICENSE"
  go list -deps -f '{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}@{{.Module.Version}} {{.Module.Dir}}{{end}}{{end}}' . | LC_ALL=C sort -u |
  while read -r name directory; do
    for file in "$directory"/LICENSE*; do
      printf '\n%s — %s\n\n' "$name" "$(basename "$file")"
      cat "$file"
    done
  done
} > licenses/Go-dependencies.txt
