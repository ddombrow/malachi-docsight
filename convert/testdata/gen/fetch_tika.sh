#!/bin/sh
# Download the Apache Tika app that recorded testdata/tika to JAR, checked
# against Apache's SHA-512 for it. Tika needs Java 11 or later.
#
#   convert/testdata/gen/fetch_tika.sh tika-app.jar
set -eu
jar=${1:?usage: fetch_tika.sh JAR}
version=3.2.3
sha512=5908760c8506d6d1f2c37b59b21b513c2451960b471dde0b353d0ac825a3ea6a809714e0651de9883f8257444b2a8c56c6982a55fed74b5e5840261aa893b650
url=https://archive.apache.org/dist/tika/$version/tika-app-$version.jar
mkdir -p "$(dirname "$jar")"
curl -fsSL -o "$jar.part" "$url"
echo "$sha512  $jar.part" | sha512sum -c --quiet -
mv "$jar.part" "$jar"
echo "Tika $version in $jar"
