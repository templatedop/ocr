#!/bin/sh
# Builds the improved OCR from the public source plus ocr-improvements.patch.
#
#   sh tools/ocr/build.sh [output file]
set -eu
commit=f1cdcb963e3a9d5c01b08a099059b748234b316c
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-ocr}
case $out in /*) ;; *) out=$PWD/$out ;; esac
src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT
git clone --quiet --filter=blob:none https://github.com/alibaba/open-code-review.git "$src"
git -C "$src" checkout --quiet "$commit"
git -C "$src" apply "$here/ocr-improvements.patch"
(cd "$src" && go build -o "$out" ./cmd/opencodereview)
echo "built $out"
