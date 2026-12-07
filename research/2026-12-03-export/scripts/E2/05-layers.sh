#!/bin/sh
# Download the amd64 layers of one tag of the public standard image and list
# their contents (names and sizes only; nothing is unpacked except the dpkg
# status and apt extended_states files, into their own directory).
# usage: 05-layers.sh <outdir> <tag>
set -u
out=$1
tag=$2
repo=3xdevops/aether-standard
m="$out/manifest-$tag-amd64.json"
mkdir -p "$out/layers-$tag" "$out/dpkg-$tag"
token=$(curl -sS "https://ghcr.io/token?scope=repository:$repo:pull&service=ghcr.io" | jq -r .token)
i=0
: > "$out/listing-$tag.txt"
for d in $(jq -r '.layers[].digest' "$m"); do
  i=$((i+1))
  f="$out/layers-$tag/$i.tar.gz"
  start=$(date +%s)
  curl -sS -L -o "$f" -H "Authorization: Bearer $token" "https://ghcr.io/v2/$repo/blobs/$d"
  end=$(date +%s)
  echo "layer $i $(stat -c %s "$f") bytes compressed, $(gzip -dc "$f" | wc -c) uncompressed, download $((end-start))s"
  tar -tvzf "$f" --numeric-owner | awk -v L="$i" '{print L "\t" $0}' >> "$out/listing-$tag.txt"
  tar -xzf "$f" -C "$out/dpkg-$tag" --no-same-owner var/lib/dpkg/status var/lib/apt/extended_states 2>/dev/null && echo "  layer $i carries dpkg status"
done
wc -l "$out/listing-$tag.txt"
ls -la "$out/dpkg-$tag/var/lib/dpkg/" "$out/dpkg-$tag/var/lib/apt/" 2>&1
