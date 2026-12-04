#!/bin/sh
set -u
systemctl stop trial-broker
userdel trialomp
userdel trialomp2
groupdel trialomp
groupdel trialomp2
