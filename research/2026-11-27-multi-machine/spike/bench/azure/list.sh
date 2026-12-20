#!/bin/sh
# Lists what the group holds, by resource type, because the generic
# `az resource list` answered empty for this service principal while
# `az vm list` showed a machine. Usage: MM_RG=<group> list.sh
set -eu
. "$(dirname "$0")/env.sh"
q="[].[name,type,location,tags.run]"
{
  az vm list -g "$MM_RG" --query "$q" -o tsv
  az disk list -g "$MM_RG" --query "$q" -o tsv
  az network nic list -g "$MM_RG" --query "$q" -o tsv
  az network public-ip list -g "$MM_RG" --query "$q" -o tsv
  az network vnet list -g "$MM_RG" --query "$q" -o tsv
  az network nsg list -g "$MM_RG" --query "$q" -o tsv
  az snapshot list -g "$MM_RG" --query "$q" -o tsv
  az storage account list -g "$MM_RG" --query "$q" -o tsv
} | sort
