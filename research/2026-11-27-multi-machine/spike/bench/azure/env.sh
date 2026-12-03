# Sourced by the other scripts. Set MM_RG to the resource group to use.
: "${MM_RG:?set MM_RG to the resource group}"
MM_RUN=run-xxxxxxxxxx
MM_PREFIX=mm-xxxxxxxxxx
MM_LOC=your-azure-region
MM_TAGS="purpose=multi-machine-test run=$MM_RUN"
MM_KEY=${MM_KEY:-/path/to/test/key}
MM_ADMIN=cf
MM_SUBNET=${MM_SUBNET:-192.0.2.0/24}
MM_IMAGE=Canonical:ubuntu-24_04-lts:server:latest
