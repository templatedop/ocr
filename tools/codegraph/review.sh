#!/bin/sh
# Reviews FROM..TO with OCR and the dependency graph. Run it from the folder
# that holds go.mod:
#
#   review.sh FROM [TO] [more ocr flags]
set -eu
from=${1:?usage: review.sh FROM [TO] [ocr flags]}
shift
to=HEAD
if [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; then
	to=$1
	shift
fi

context=$(mktemp)
trap 'rm -f "$context"' EXIT
codegraph background --from "$from" --to "$to" --out "$context"
if [ -s "$context" ]; then
	set -- --background-file "$context" "$@"
fi
ocr review --from "$from" --to "$to" "$@"
