#!/bin/sh
# Builds the improved OCR from tools/ocr/source.
#
#   sh tools/ocr/build.sh [output file]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-ocr}
case $out in /*) ;; *) out=$PWD/$out ;; esac
(cd "$here/source" && go build -o "$out" ./cmd/opencodereview)
echo "built $out"
