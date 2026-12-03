#!/bin/sh
# Deletes the resources that carry this run's tag AND its name prefix, and
# nothing else: prints the list, deletes exactly those, then prints what the
# group holds. Never deletes the group. Usage: MM_RG=<group> teardown.sh
set -eu
. "$(dirname "$0")/env.sh"
here=$(dirname "$0")

# name, type; from list.sh's name, type, location, run tag.
mine() {
  "$here/list.sh" | awk -F '\t' -v p="$MM_PREFIX-" -v r="$MM_RUN" \
    '$4 == r && index($1, p) == 1 { print $1 "\t" $2 }'
}
echo "to delete:"
mine
# In passes, machines first: an interface cannot go before its machine, nor
# a network before its interfaces.
for pass in 1 2 3; do
  for type in Microsoft.Compute/virtualMachines Microsoft.Network/networkInterfaces \
    Microsoft.Compute/disks Microsoft.Network/publicIPAddresses \
    Microsoft.Network/virtualNetworks Microsoft.Network/networkSecurityGroups; do
    mine | awk -F '\t' -v t="$type" '$2 == t { print $1 }' | while read -r name; do
      echo "deleting $type $name"
      az resource delete -g "$MM_RG" --resource-type "$type" -n "$name" -o none || true
    done
  done
  [ -z "$(mine)" ] && break
done
echo "left with this run's tag and prefix:"
left=$(mine)
echo "$left"
echo "the group now holds:"
"$here/list.sh"
if [ -n "$left" ]; then
  echo "teardown: resources of this run remain (listed above); run it again" >&2
  exit 1
fi
