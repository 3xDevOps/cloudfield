package sshd

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// whatwgHost is the domain to ASCII of the URL Standard: UTS 46 without
// transitional processing, STD3 rules, hyphen checks or a DNS length limit.
var whatwgHost = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.Transitional(false), idna.StrictDomainName(false), idna.CheckHyphens(false))

// browserURL is raw as the browser serializes the address it visits: the
// scheme and host lower case, a domain in ASCII, an IPv4 or IPv6 address in
// its one form, no default port, dot segments resolved and the characters
// the browser escapes escaped. The card shows, pins and runs this form, so
// it shows what is visited. An address the browser would read otherwise,
// with sign-in details or that is no http or https address, is an error.
func browserURL(raw string) (string, error) {
	if strings.ContainsAny(raw, "\t\n\r\\") || strings.TrimSpace(raw) != raw {
		return "", errors.New("not an address as written")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Opaque != "" || u.Host == "" {
		return "", errors.New("not an http or https address")
	}
	if u.User != nil {
		return "", errUserInfo
	}
	host, err := whatwgHostOf(u.Hostname(), strings.HasPrefix(u.Host, "["))
	if err != nil {
		return "", err
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", fmt.Errorf("port %q", port)
		}
		if defaultPort := map[string]uint64{"http": 80, "https": 443}[scheme]; n != defaultPort {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	rest := raw[strings.Index(raw, "//")+2:]
	rest = rest[min(len(rest), strings.IndexAny(rest+"/", "/?#")):]
	fragment, hasFragment := "", false
	if at := strings.IndexByte(rest, '#'); at >= 0 {
		rest, fragment, hasFragment = rest[:at], rest[at+1:], true
	}
	query, hasQuery := "", false
	if at := strings.IndexByte(rest, '?'); at >= 0 {
		rest, query, hasQuery = rest[:at], rest[at+1:], true
	}
	out := scheme + "://" + host + escapeURLPart(resolveDots(rest), "\"#<>?`{}^")
	if hasQuery {
		out += "?" + escapeURLPart(query, "\"#<>'")
	}
	if hasFragment {
		out += "#" + escapeURLPart(fragment, "\"<>`")
	}
	return out, nil
}

var errUserInfo = errors.New("an address with a user name or password")

// whatwgHostOf is host as the browser serializes it; bracketed when it is
// an IPv6 address.
func whatwgHostOf(host string, bracketed bool) (string, error) {
	if bracketed {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", fmt.Errorf("IPv6 address %q", host)
		}
		return "[" + ipv6Text(addr.As16()) + "]", nil
	}
	if strings.Contains(host, "%") {
		return "", fmt.Errorf("host %q", host)
	}
	ascii, err := whatwgHost.ToASCII(host)
	if err != nil || ascii == "" || strings.ContainsAny(ascii, " #%/:<>?@[\\]^|*") {
		return "", fmt.Errorf("host %q", host)
	}
	ascii = strings.ToLower(ascii)
	labels := strings.Split(strings.TrimSuffix(ascii, "."), ".")
	if !ipv4Number(labels[len(labels)-1]) {
		return ascii, nil
	}
	return ipv4Text(labels)
}

// ipv4Number reports whether label is a number to the URL Standard: decimal
// digits, or 0x and hex digits.
func ipv4Number(label string) bool {
	if l := strings.ToLower(label); strings.HasPrefix(l, "0x") {
		return strings.Trim(l[2:], "0123456789abcdef") == ""
	}
	return label != "" && strings.Trim(label, "0123456789") == ""
}

// ipv4Text parses a host that ends in a number as the URL Standard's IPv4
// parser does, shorthand, octal and hex parts included.
func ipv4Text(labels []string) (string, error) {
	if len(labels) > 4 {
		return "", fmt.Errorf("IPv4 address %q", strings.Join(labels, "."))
	}
	parts := make([]uint64, len(labels))
	for i, label := range labels {
		base, digits := 10, label
		switch l := strings.ToLower(label); {
		case strings.HasPrefix(l, "0x"):
			base, digits = 16, l[2:]
		case len(label) > 1 && label[0] == '0':
			base, digits = 8, label[1:]
		}
		n := uint64(0)
		if digits != "" {
			var err error
			if n, err = strconv.ParseUint(digits, base, 64); err != nil {
				return "", fmt.Errorf("IPv4 address %q", strings.Join(labels, "."))
			}
		}
		parts[i] = n
	}
	last := len(parts) - 1
	for _, n := range parts[:last] {
		if n > 255 {
			return "", fmt.Errorf("IPv4 address %q", strings.Join(labels, "."))
		}
	}
	if parts[last] >= 1<<(8*(5-len(parts))) {
		return "", fmt.Errorf("IPv4 address %q", strings.Join(labels, "."))
	}
	ip := parts[last]
	for i, n := range parts[:last] {
		ip += n << (8 * (3 - i))
	}
	return fmt.Sprintf("%d.%d.%d.%d", ip>>24, ip>>16&255, ip>>8&255, ip&255), nil
}

// ipv6Text is the URL Standard's serialization of an IPv6 address: hex
// pieces in lower case, the first longest run of two or more zero pieces
// compressed.
func ipv6Text(b [16]byte) string {
	var pieces [8]uint16
	for i := range pieces {
		pieces[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	start, length := -1, 1
	for i := 0; i < 8; {
		j := i
		for j < 8 && pieces[j] == 0 {
			j++
		}
		if j-i > length {
			start, length = i, j-i
		}
		i = j + 1
	}
	var out strings.Builder
	for i := 0; i < 8; i++ {
		if i == start {
			out.WriteString("::")
			i += length - 1
			continue
		}
		if out.Len() > 0 && !strings.HasSuffix(out.String(), ":") {
			out.WriteByte(':')
		}
		out.WriteString(strconv.FormatUint(uint64(pieces[i]), 16))
	}
	return out.String()
}

// resolveDots removes the . and .. segments of path, as written or
// percent-encoded, as the browser does; an empty path is /.
func resolveDots(path string) string {
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	var out []string
	for i, seg := range segments {
		last := i == len(segments)-1
		switch strings.ToLower(seg) {
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, seg)
		}
	}
	return "/" + strings.Join(out, "/")
}

// escapeURLPart percent-encodes in part each byte that is a control, a
// space, not ASCII or in set, as the browser does; an escape already
// written stays.
func escapeURLPart(part, set string) string {
	var out strings.Builder
	for i := 0; i < len(part); i++ {
		c := part[i]
		if c <= ' ' || c >= 0x7f || strings.IndexByte(set, c) >= 0 {
			fmt.Fprintf(&out, "%%%02X", c)
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}
