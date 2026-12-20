#!/bin/sh
set -eu
g=<group>
p=<run>
t="run=<run> purpose=names-trial"
ip=$(curl -s https://api.ipify.org)
az network vnet create -g "$g" -n "$p-vnet" --address-prefixes <vnet prefix> --subnet-name "$p-subnet" --subnet-prefixes <subnet prefix> --tags $t -o none
az network nsg create -g "$g" -n "$p-nsg" --tags $t -o none
az network nsg rule create -g "$g" --nsg-name "$p-nsg" -n "$p-ssh" --priority 100 --direction Inbound --access Allow --protocol Tcp --source-address-prefixes "$ip/32" --destination-port-ranges 22 -o none
az network vnet subnet update -g "$g" --vnet-name "$p-vnet" -n "$p-subnet" --network-security-group "$p-nsg" -o none
az network nsg rule list -g "$g" --nsg-name "$p-nsg" --query '[].{n:name,dir:direction,port:destinationPortRange,acc:access}' -o tsv
echo network-done
