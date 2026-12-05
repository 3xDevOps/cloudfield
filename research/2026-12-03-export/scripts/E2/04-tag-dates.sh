#!/bin/sh
# For each release tag of the public standard image: build date, layer count, compressed size (amd64).
# usage: 04-tag-dates.sh <outdir>   (needs <outdir>/tags.json from 03-registry.sh)
set -u
out=$1
repo=3xdevops/aether-standard
token=$(curl -sS "https://ghcr.io/token?scope=repository:$repo:pull&service=ghcr.io" | jq -r .token)
accept='Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
mkdir -p "$out/tags"
for tag in $(jq -r '.tags[]' "$out/tags.json" | grep '^v' | grep -v 'nightly\|-arm64$\|-amd64$'); do
  idx="$out/tags/$tag.index.json"
  curl -sS -o "$idx" -H "Authorization: Bearer $token" -H "$accept" "https://ghcr.io/v2/$repo/manifests/$tag"
  amd=$(jq -r '(.manifests // [])[] | select(.platform.os=="linux" and .platform.architecture=="amd64") | .digest' "$idx" 2>/dev/null | head -1)
  m="$idx"
  if [ -n "$amd" ]; then
    m="$out/tags/$tag.manifest.json"
    curl -sS -o "$m" -H "Authorization: Bearer $token" -H "$accept" "https://ghcr.io/v2/$repo/manifests/$amd"
  fi
  cfg=$(jq -r '.config.digest // empty' "$m" 2>/dev/null)
  if [ -z "$cfg" ]; then echo "$tag no-config"; continue; fi
  c="$out/tags/$tag.config.json"
  curl -sS -L -o "$c" -H "Authorization: Bearer $token" "https://ghcr.io/v2/$repo/blobs/$cfg"
  echo "$tag $(jq -r '.created' "$c") layers=$(jq '.layers|length' "$m") compressed=$(jq '[.layers[].size]|add' "$m") go=$(jq -r '[.history[].created_by | select(test("GO_VERSION="))][0] // "" | capture("GO_VERSION=(?<v>[0-9.]+)").v' "$c" 2>/dev/null)"
done
