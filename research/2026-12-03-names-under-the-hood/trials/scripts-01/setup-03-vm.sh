#!/bin/sh
# usage: 03-vm.sh <short name> <image urn> <size>
set -eu
g=<group>
p=<run>
t="run=<run> purpose=names-trial"
n=$p-$1
az network public-ip create -g "$g" -n "$n-pip" --sku Standard --allocation-method Static --tags $t -o none
az network nic create -g "$g" -n "$n-nic" --vnet-name "$p-vnet" --subnet "$p-subnet" --public-ip-address "$n-pip" --tags $t -o none
az disk create -g "$g" -n "$n-data" --size-gb 32 --sku StandardSSD_LRS --tags $t -o none
az vm create -g "$g" -n "$n" --image "$2" --size "$3" --nics "$n-nic" \
  --os-disk-name "$n-osdisk" --os-disk-size-gb 64 --os-disk-delete-option Delete \
  --attach-data-disks "$n-data" --security-type Standard \
  --admin-username trialadmin --ssh-key-values /tmp/nuh/trial1/run/key.pub \
  --tags $t -o none
az network public-ip show -g "$g" -n "$n-pip" --query ipAddress -o tsv > "/tmp/nuh/trial1/run/$1.ip"
echo "vm $1 created"
