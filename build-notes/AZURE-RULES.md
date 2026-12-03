# Rules for the storm measurement on Azure

The owner's liaison allowed up to two Azure machines for the edge restart
storm measurement, under exactly these conditions. Break none.

That permission was given to session run-qb65w1en5q only. It does not
pass to the next lead: ask the liaison, with a question, before running
any `az` command, and use your own run id where this file says `<run id>`.

- Check `az account show` first. If it is not signed in, stop and return
  that to the lead; do not sign in.
- Resource group `cloudfield-tests` ONLY. Never create, change or delete a
  resource group. Never run `az group delete`. Never touch a resource you
  did not create.
- At most two virtual machines. Every resource you create (VMs, disks,
  NICs, public IPs, network security group, virtual network) has a name
  that starts with `<run id>-` and carries the tags
  `run=<run id>` and `purpose=edge-storm`.
- Your own virtual network and network security group. Inbound: SSH (TCP
  22) from this sandbox's public address only (find it once, for example
  `curl -s https://ifconfig.me`; do not write the address into any file
  that is committed). Nothing else inbound from the internet. Traffic
  between the two machines stays on the private network.
- Test data only: fake servers, fake accounts, generated keys. No real
  account, token, login or server. The edge under test never contacts
  GitHub or any hosted edge: it runs with the harness's fake sign-in.
- SSH key: generate a new key pair for this purpose under
  `/tmp/edge-build/azure/` (mode 0600). Never print the private key, never
  commit it, never copy any other credential to the machines. Do not copy
  `~/.azure`, git credentials or the `gh` token to the machines: build the
  binaries in the sandbox and copy binaries and scripts only.
- List the resource group before you create anything and after every
  create or delete step (`az resource list -g cloudfield-tests -o table`),
  and save each listing under `/tmp/edge-build/azure/listings/`.
- Between measurement sessions, deallocate the machines
  (`az vm deallocate`) so they do not bill for compute. Do NOT delete them
  unless the lead's prompt says this is the final session. When told to
  delete: delete each resource by its name, then confirm with
  `az resource list -g cloudfield-tests --tag run=<run id> -o table`
  that nothing with the tag remains, and that the resources that were in
  the group before you started are all still there.
- No heredocs in shell, no `pkill -f`, no chained `rm`. Put multi-step
  work in script files under `/tmp/edge-build/azure/` and run the file.
  Bound every run with a time limit. Do not run `aether-internal`.
- Never touch the live server this sandbox runs on, the hosted edge, its
  hosts, DNS or Cloudflare.
