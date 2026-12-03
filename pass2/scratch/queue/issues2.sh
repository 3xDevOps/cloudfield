#!/bin/bash
for n in 1594 1589 1587 1584 1563 1560 1552 1547 1566 1508 1485 1525 1527 1568 1481 1480 1445 1456 1478 1455 1598 1534 1509 1497 1466 1562; do
 gh issue view $n -R 3xDevOps/cloudfield --json number,state,title --jq '"#\(.number) [\(.state)] \(.title)"'
done
for q in "sleep.spec" "Woke from sleep" "TestIntegrationServerUpdate" "TestRelayFailureFallsBack" "companion inspect" "edge-image-smoke relay SIGTERM" "SIGTERM relay edge image" "install-smoke AppsFolder" "Integrity check failed tarball" "bun install integrity" "proxy.golang.org" "goversioninfo" "EIDLETIMEOUT" "aether/agents:test missing from the daemon"; do
 echo "### $q"; gh issue list -R 3xDevOps/cloudfield --state all --search "$q" --limit 4 --json number,title,state --jq '.[]|"  #\(.number) [\(.state)] \(.title)"'
done
