#!/bin/sh
# Shoots the Waiting until panel at desktop and phone width and prints run.get's waits.
# usage: view.sh <run> <helper> <session> <name>
R=$1 H=$2 S=$3 NAME=$4
export PATH=$HOME/.bun/bin:$PATH
echo "$S $NAME" > /tmp/proof/drive-target
date -u +'# %Y-%m-%dT%H:%M:%SZ'
"$H" cli "$R" -- cloudfield sessions "$S" 2>&1
"$H" drive "$R" /tmp/proof/drives/wait-view.ts --label "$NAME" 2>&1
"$H" drive "$R" /tmp/proof/drives/wait-view.ts --viewport phone --label "$NAME" 2>&1
