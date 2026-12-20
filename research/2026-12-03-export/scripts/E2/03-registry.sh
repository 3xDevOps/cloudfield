#!/bin/sh
# Anonymous read of the public standard image's manifest from ghcr.io.
# usage: 03-registry.sh <outdir> [tag]
set -u
out=$1
tag=${2:-latest}
repo=3xdevops/aether-standard
mkdir -p "$out"
code=$(curl -sS -o "$out/token.json" -w '%{http_code}' "https://ghcr.io/token?scope=repository:$repo:pull&service=ghcr.io")
echo "token endpoint HTTP $code"
token=$(jq -r '.token // empty' "$out/token.json")
if [ -z "$token" ]; then echo "no anonymous token"; exit 1; fi
code=$(curl -sS -o "$out/tags.json" -w '%{http_code}' -H "Authorization: Bearer $token" "https://ghcr.io/v2/$repo/tags/list?n=1000")
echo "tags list HTTP $code"
jq -r '.tags | length' "$out/tags.json" 2>/dev/null
jq -r '.tags[]' "$out/tags.json" 2>/dev/null | tail -40 | tr '\n' ' '
echo
accept='Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
code=$(curl -sS -o "$out/index-$tag.json" -D "$out/index-$tag.headers" -w '%{http_code}' -H "Authorization: Bearer $token" -H "$accept" "https://ghcr.io/v2/$repo/manifests/$tag")
echo "manifest $tag HTTP $code"
grep -i "docker-content-digest\|content-type" "$out/index-$tag.headers"
jq -r '.mediaType, (.manifests // [] | .[] | "\(.platform.os)/\(.platform.architecture) \(.digest) \(.size)")' "$out/index-$tag.json"
amd=$(jq -r '(.manifests // [])[] | select(.platform.os=="linux" and .platform.architecture=="amd64") | .digest' "$out/index-$tag.json" | head -1)
if [ -n "$amd" ]; then
  code=$(curl -sS -o "$out/manifest-$tag-amd64.json" -w '%{http_code}' -H "Authorization: Bearer $token" -H "$accept" "https://ghcr.io/v2/$repo/manifests/$amd")
  echo "amd64 manifest HTTP $code"
  m="$out/manifest-$tag-amd64.json"
else
  m="$out/index-$tag.json"
fi
echo "config: $(jq -r '.config.digest' "$m") $(jq -r '.config.size' "$m") bytes"
echo "layers (compressed bytes):"
jq -r '.layers[] | "\(.size)\t\(.digest)\t\(.mediaType)"' "$m"
echo "total compressed: $(jq '[.layers[].size] | add' "$m")"
cfg=$(jq -r '.config.digest' "$m")
curl -sS -L -o "$out/config-$tag.json" -H "Authorization: Bearer $token" "https://ghcr.io/v2/$repo/blobs/$cfg"
echo "config created: $(jq -r '.created' "$out/config-$tag.json")"
echo "history:"
jq -r '.history[] | "\(.created)\t\(.empty_layer // false)\t\(.created_by[0:110])"' "$out/config-$tag.json"
echo "env:"
jq -r '.config.Env[]' "$out/config-$tag.json"
echo "labels:"
jq -r '.config.Labels // {} | to_entries[] | "\(.key)=\(.value)"' "$out/config-$tag.json"
