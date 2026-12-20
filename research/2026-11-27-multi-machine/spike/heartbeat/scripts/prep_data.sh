#!/bin/sh
# Usage: sh prep_data.sh  (run on host1; $1 = primary private address, ssh key ~/b2/key)
# Makes 4 GiB (p4/h4) and 1 GiB (p1/h1) incompressible files: p* on the primary, h* here.
D=/var/lib/aether/spike-b2
mkdir -p $D
head -c 4294967296 /dev/urandom > $D/h4
head -c 1073741824 /dev/urandom > $D/h1
ssh -i ~/b2/key -o UserKnownHostsFile=~/b2/known_hosts cf@$1 "head -c 4294967296 /dev/urandom > $D/p4; head -c 1073741824 /dev/urandom > $D/p1; ls -l $D"
ls -l $D
