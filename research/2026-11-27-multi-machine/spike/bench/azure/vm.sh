#!/bin/sh
# Creates one machine. Usage: MM_RG=<group> vm.sh <name> [size]
# The size must support nested virtualization (Dsv4 and Ddsv4 do).
set -eu
. "$(dirname "$0")/env.sh"
name=${1:?name}
size=${2:-Standard_D8ds_v4}

az vm create -g "$MM_RG" -l "$MM_LOC" -n "$MM_PREFIX-$name" --tags $MM_TAGS \
  --image "$MM_IMAGE" --size "$size" \
  --admin-username "$MM_ADMIN" --ssh-key-values "$MM_KEY.pub" \
  --vnet-name "$MM_PREFIX-vnet" --subnet hosts --nsg "" \
  --public-ip-address "$MM_PREFIX-$name-ip" --public-ip-sku Standard \
  --os-disk-size-gb 64 --os-disk-delete-option Delete --nic-delete-option Delete \
  --query "{name:name,public:publicIpAddress,private:privateIpAddress}" -o json
az network public-ip update -g "$MM_RG" -n "$MM_PREFIX-$name-ip" --tags $MM_TAGS -o none
