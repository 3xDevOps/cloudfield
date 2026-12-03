#!/bin/sh
# Creates the private network and a security group that admits SSH from one
# address only. Usage: MM_RG=<group> net.sh <my-public-address>
set -eu
. "$(dirname "$0")/env.sh"
src=${1:?my public address}

az network nsg create -g "$MM_RG" -l "$MM_LOC" -n "$MM_PREFIX-nsg" --tags $MM_TAGS -o none
az network nsg rule create -g "$MM_RG" --nsg-name "$MM_PREFIX-nsg" -n ssh-from-lead \
  --priority 100 --direction Inbound --access Allow --protocol Tcp \
  --source-address-prefixes "$src/32" --destination-port-ranges 22 -o none
az network vnet create -g "$MM_RG" -l "$MM_LOC" -n "$MM_PREFIX-vnet" --tags $MM_TAGS \
  --address-prefixes "$MM_SUBNET" --subnet-name hosts --subnet-prefixes "$MM_SUBNET" \
  --network-security-group "$MM_PREFIX-nsg" -o none
az network vnet show -g "$MM_RG" -n "$MM_PREFIX-vnet" --query "{name:name,subnet:subnets[0].name}" -o json
