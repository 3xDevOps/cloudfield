#!/bin/sh
# usage: teardown-vm.sh <short name>; deletes one test machine's resources by name, one type at a time
set -u
g=<group>
n=<run>-$1
az vm delete -g "$g" -n "$n" --yes -o none; echo "vm $n: $?"
if az disk show -g "$g" -n "$n-osdisk" -o none 2>/dev/null; then az disk delete -g "$g" -n "$n-osdisk" --yes -o none; echo "os disk: $?"; fi
az disk delete -g "$g" -n "$n-data" --yes -o none; echo "data disk: $?"
az network nic delete -g "$g" -n "$n-nic" -o none; echo "nic: $?"
az network public-ip delete -g "$g" -n "$n-pip" -o none; echo "public ip: $?"
az resource list --query "[?resourceGroup=='$g' && starts_with(name, '$n')].name" -o tsv
