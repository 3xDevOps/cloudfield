package sharedhost

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"text/template"
)

// FirewallTable is a table of its own: the VM engine replaces its table
// whole and would drop rules added there. A drop in this one holds
// whatever another table accepts.
const FirewallTable = "aether_vm_shared"

// The events a machine raises about one VM's network use.
const (
	EventScan   = "net.scan"
	EventFanout = "net.fanout"
	EventSMTP   = "net.smtp"
	EventFlood  = "net.flood"
	EventRate   = "net.rate"
)

// logPrefix starts the kernel log line of a packet a per-VM limit
// dropped; the event's name follows it.
const logPrefix = "aether-vm "

// logsPerMinute is how many of a VM's drops of one kind are logged, so a
// VM over a limit is seen within DeliverWithin and cannot fill the log.
const logsPerMinute = 6

// Network is what the firewall of a shared machine is drawn from.
type Network struct {
	// Taps is the prefix every VM's tap name starts with.
	Taps string
	// Subnet holds every VM's address.
	Subnet netip.Prefix
	// Proxy is the address the machine serves VMs on: the DNS relay at
	// DNSUDP and DNSTCP, the egress proxy at ProxyPort. Nothing else on
	// the machine answers a VM.
	Proxy     netip.Addr
	DNSUDP    uint16
	DNSTCP    uint16
	ProxyPort uint16
	// Own are the machine's own addresses, and Fleet the signed set of
	// the operator's machines. No VM reaches either.
	Own    []netip.Addr
	Fleet  []netip.Prefix
	Limits Limits
}

// Limits hold for each VM by itself. A VM over one loses the excess and
// keeps running.
type Limits struct {
	// NewConnPerSecond is the rate of new connections.
	NewConnPerSecond int
	// Connections is how many connections may be open at once.
	Connections int
	// BytesPerSecond is the rate of what a VM sends.
	BytesPerSecond int64
	// SMTPPerMinute is the rate of new connections to port 587.
	SMTPPerMinute int
}

// blocked is where no VM goes, whatever else is allowed: private,
// shared, link-local, loopback, multicast and reserved ranges, and one
// cloud's metadata address outside them.
var blocked = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
	"169.254.0.0/16", "127.0.0.0/8", "224.0.0.0/4", "240.0.0.0/4",
	"168.63.129.16/32",
}

// The forward chain runs before the engine's, and after its rewrite of a
// VM's DNS to the relay, so a resolver at a private address still
// resolves. The input chain leaves a VM the relay and the proxy and
// nothing else of the machine.
var firewall = template.Must(template.New("firewall").Parse(`table inet {{.Table}}
delete table inet {{.Table}}
table inet {{.Table}} {
	set blocked {
		type ipv4_addr
		flags interval
		auto-merge
		elements = { {{.Blocked}} }
	}
	set newconn {
		type ifname
		flags dynamic
		timeout 1m
	}
	set conns {
		type ifname
		flags dynamic
	}
	set rate {
		type ifname
		flags dynamic
		timeout 1m
	}
	set smtp {
		type ifname
		flags dynamic
		timeout 10m
	}
{{- range .Logged}}
	set {{.}} {
		type ifname
		flags dynamic
		timeout 10m
	}
{{- end}}
	chain input {
		type filter hook input priority filter - 2; policy accept;
		iifname "{{.Taps}}*" ct state established,related accept
		iifname "{{.Taps}}*" ip daddr {{.Proxy}} udp dport {{.DNSUDP}} accept
		iifname "{{.Taps}}*" ip daddr {{.Proxy}} tcp dport { {{.DNSTCP}}, {{.ProxyPort}} } accept
		iifname "{{.Taps}}*" drop
	}
	chain forward {
		type filter hook forward priority filter - 2; policy accept;
		iifname "{{.Taps}}*" meta nfproto ipv6 drop
		iifname "{{.Taps}}*" ip daddr @blocked drop
		iifname "{{.Taps}}*" tcp dport { 25, 465 } drop
		iifname "{{.Taps}}*" tcp dport 587 ct state new add @smtp { iifname limit rate over {{.SMTP}}/minute } jump over_smtp
		iifname "{{.Taps}}*" ct state new add @newconn { iifname limit rate over {{.NewConn}}/second } jump over_flood
		iifname "{{.Taps}}*" ct state new add @conns { iifname ct count over {{.Conns}} } jump over_flood
		iifname "{{.Taps}}*" add @rate { iifname limit rate over {{.Bytes}} bytes/second } jump over_rate
	}
	chain over_smtp {
		add @logged_smtp { iifname limit rate {{.Logs}}/minute } log prefix "{{.Log}}{{.EventSMTP}} "
		drop
	}
	chain over_flood {
		add @logged_flood { iifname limit rate {{.Logs}}/minute } log prefix "{{.Log}}{{.EventFlood}} "
		drop
	}
	chain over_rate {
		add @logged_rate { iifname limit rate {{.Logs}}/minute } log prefix "{{.Log}}{{.EventRate}} "
		drop
	}
}
`))

// Firewall is the nft text that replaces FirewallTable in one
// transaction. It refuses a Network with a value unset: a limit of 0
// would be no limit.
func Firewall(n Network) (string, error) {
	var missing []string
	for name, unset := range map[string]bool{
		"the tap prefix":            n.Taps == "" || strings.ContainsAny(n.Taps, "\"*\\ \t\n"),
		"the VMs' subnet":           !n.Subnet.IsValid() || !n.Subnet.Addr().Is4(),
		"the proxy address":         !n.Proxy.Is4(),
		"a relay or proxy port":     n.DNSUDP == 0 || n.DNSTCP == 0 || n.ProxyPort == 0,
		"the machine's own address": len(n.Own) == 0,
		"the new connection rate":   n.Limits.NewConnPerSecond <= 0,
		"the connection count":      n.Limits.Connections <= 0,
		"the byte rate":             n.Limits.BytesPerSecond <= 0,
		"the SMTP rate":             n.Limits.SMTPPerMinute <= 0,
	} {
		if unset {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return "", errors.New("shared host: the firewall has no value for " + strings.Join(missing, ", "))
	}
	elements := append([]string{n.Subnet.Masked().String()}, blocked...)
	for _, a := range n.Own {
		if !a.Is4() {
			return "", fmt.Errorf("shared host: the machine's address %s is not IPv4, and VMs have no IPv6", a)
		}
		elements = append(elements, a.String())
	}
	for _, p := range n.Fleet {
		if !p.IsValid() || !p.Addr().Is4() {
			return "", fmt.Errorf("shared host: the fleet address %s is not IPv4", p)
		}
		elements = append(elements, p.Masked().String())
	}
	var out strings.Builder
	err := firewall.Execute(&out, map[string]any{
		"Table": FirewallTable, "Taps": n.Taps, "Blocked": strings.Join(elements, ", "),
		"Proxy": n.Proxy, "DNSUDP": n.DNSUDP, "DNSTCP": n.DNSTCP, "ProxyPort": n.ProxyPort,
		"Log": logPrefix, "Logs": logsPerMinute, "Logged": []string{"logged_smtp", "logged_flood", "logged_rate"},
		"EventSMTP": EventSMTP, "EventFlood": EventFlood, "EventRate": EventRate,
		"SMTP": n.Limits.SMTPPerMinute, "NewConn": n.Limits.NewConnPerSecond,
		"Conns": n.Limits.Connections, "Bytes": n.Limits.BytesPerSecond,
	})
	if err != nil {
		return "", fmt.Errorf("shared host: %w", err)
	}
	return out.String(), nil
}

// EventOf reads the event a dropped packet's log prefix names.
func EventOf(prefix string) (string, bool) {
	event, ok := strings.CutPrefix(strings.TrimSpace(prefix), logPrefix)
	switch event {
	case EventSMTP, EventFlood, EventRate:
		return event, ok
	}
	return "", false
}

// DroppedLine reads one line of the kernel's log. For the line of a
// packet a per-VM limit dropped it gives the prefix, as EventOf takes it,
// and the tap the packet came in on.
func DroppedLine(line string) (prefix, tap string, ok bool) {
	i := strings.Index(line, logPrefix)
	if i < 0 {
		return "", "", false
	}
	event, rest, _ := strings.Cut(line[i+len(logPrefix):], " ")
	for field := range strings.FieldsSeq(rest) {
		if tap, ok := strings.CutPrefix(field, "IN="); ok && tap != "" {
			return logPrefix + event, tap, true
		}
	}
	return "", "", false
}
