#!/bin/sh
# Fetch Apache POI's test files for Word, PowerPoint and Excel into DIR, at
# the pinned commit (or POI_REF), for the corpus tests:
#
#   convert/testdata/gen/fetch_poi.sh DIR
#   DOCSIGHT_POI_CORPUS=DIR go test ./convert -run TestLegacyCorpus
#
# DIR gets document/, slideshow/ and spreadsheet/ as POI has them, and
# POI_COMMIT. Only those folders are fetched (about 300 MB), one commit
# deep. `go tool task corpus-office` runs this and the rest.
set -eu
dir=${1:?usage: fetch_poi.sh DIR}
ref=${POI_REF:-f63b77bb7497d950073969f9d418f2270dd87edd}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$tmp" init --quiet poi
git -C "$tmp/poi" remote add origin https://github.com/apache/poi.git
git -C "$tmp/poi" sparse-checkout set test-data/document test-data/slideshow test-data/spreadsheet
git -C "$tmp/poi" fetch --quiet --depth 1 --filter=blob:none origin "$ref"
git -C "$tmp/poi" checkout --quiet FETCH_HEAD
mkdir -p "$dir"
for d in document slideshow spreadsheet; do
	rm -rf "${dir:?}/$d"
	cp -R "$tmp/poi/test-data/$d" "$dir/$d"
done
git -C "$tmp/poi" rev-parse HEAD >"$dir/POI_COMMIT"
echo "POI $(cat "$dir/POI_COMMIT") in $dir: $(find "$dir" -type f | wc -l) files"
