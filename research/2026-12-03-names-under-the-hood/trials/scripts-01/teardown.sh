#!/bin/sh
# deletes every resource of <run> by name, one type at a time, then the trial key; never the group
set -u
g=<group>
p=<run>
d=/tmp/nuh/trial1/run
sh "$d/teardown-vm.sh" kvm
az network vnet delete -g "$g" -n "$p-vnet" -o none; echo "vnet: $?"
az network nsg delete -g "$g" -n "$p-nsg" -o none; echo "nsg: $?"
echo "left with the tag:"
# `--tag` is refused here: the CLI has a default group configured, and --tag cannot be combined with a group
az resource list --query "[?tags.run=='$p'].{name:name,type:type,group:resourceGroup}" -o tsv
echo "left by name in the group:"
az resource list -g "$g" --query "[?starts_with(name, '$p')].name" -o tsv
az resource list -g "$g" -o table > "$d/group-after.txt" 2>&1
az resource list -g "$g" --query '[].{name:name,type:type}' -o tsv > "$d/group-after-nametype.tsv" 2>&1
echo "group after: $(wc -l < "$d/group-after-nametype.tsv") resources"
rm -f "$d/key" "$d/key.pub" "$d/known_hosts"
ls "$d" | grep -c -E '^key|known_hosts'
