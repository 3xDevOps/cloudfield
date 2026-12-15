package egress

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	recordHandshake      = 0x16
	handshakeClientHello = 0x01
	extServerName        = 0x0000
	extEncryptedHello    = 0xfe0d
	// maxHelloBytes bounds the ClientHello a tunnel reads before it dials.
	maxHelloBytes = 64 << 10
)

// checkSNI reads the TLS ClientHello a client sends into a tunnel to host
// and returns the bytes it read, which the caller sends on upstream. The
// hello must name host and carry no Encrypted ClientHello.
func checkSNI(r io.Reader, host string) ([]byte, error) {
	raw, hello, err := readClientHello(r)
	if err != nil {
		return raw, fmt.Errorf("cloudfield: egress to %s denied: %w", host, err)
	}
	sni, ech, err := helloName(hello)
	switch {
	case err != nil:
		return raw, fmt.Errorf("cloudfield: egress to %s denied: %w", host, err)
	case ech:
		return raw, fmt.Errorf("cloudfield: egress to %s denied: the TLS connection hid its name (Encrypted ClientHello)", host)
	case sni == "":
		return raw, fmt.Errorf("cloudfield: egress to %s denied: the TLS connection named no host", host)
	case strings.TrimSuffix(strings.ToLower(sni), ".") != host:
		return raw, fmt.Errorf("cloudfield: egress to %s denied: the TLS connection named %s", host, sni)
	}
	return raw, nil
}

// readClientHello reads TLS records until one whole ClientHello handshake
// message is in; it returns every byte read and the message body.
func readClientHello(r io.Reader) (raw, hello []byte, err error) {
	var body []byte
	want := -1
	for want < 0 || len(body) < want {
		var header [5]byte
		if _, err = io.ReadFull(r, header[:]); err != nil {
			return raw, nil, fmt.Errorf("read the TLS ClientHello: %w", err)
		}
		raw = append(raw, header[:]...)
		if header[0] != recordHandshake {
			return raw, nil, errors.New("the connection did not start with a TLS ClientHello")
		}
		n := int(binary.BigEndian.Uint16(header[3:]))
		if len(raw)+n > maxHelloBytes {
			return raw, nil, errors.New("the TLS ClientHello is too large")
		}
		record := make([]byte, n)
		if _, err = io.ReadFull(r, record); err != nil {
			return raw, nil, fmt.Errorf("read the TLS ClientHello: %w", err)
		}
		raw = append(raw, record...)
		body = append(body, record...)
		if want < 0 && len(body) >= 4 {
			if body[0] != handshakeClientHello {
				return raw, nil, errors.New("the connection did not start with a TLS ClientHello")
			}
			want = 4 + (int(body[1])<<16 | int(body[2])<<8 | int(body[3]))
			if want > maxHelloBytes {
				return raw, nil, errors.New("the TLS ClientHello is too large")
			}
		}
	}
	return raw, body[4:want], nil
}

// helloName returns the host_name of a ClientHello body's server_name
// extension, and whether it carries an Encrypted ClientHello.
func helloName(b []byte) (sni string, ech bool, err error) {
	malformed := errors.New("the TLS ClientHello is malformed")
	s := helloReader(b)
	if !s.skip(2+32) || !s.skipVector(1) || !s.skipVector(2) || !s.skipVector(1) {
		return "", false, malformed
	}
	if len(s) == 0 {
		return "", false, nil
	}
	exts, ok := s.vector(2)
	if !ok {
		return "", false, malformed
	}
	for len(exts) > 0 {
		var typ uint16
		var data helloReader
		if typ, ok = exts.uint16(); !ok {
			return "", false, malformed
		}
		if data, ok = exts.vector(2); !ok {
			return "", false, malformed
		}
		switch typ {
		case extEncryptedHello:
			ech = true
		case extServerName:
			names, ok := data.vector(2)
			if !ok {
				return "", false, malformed
			}
			for len(names) > 0 {
				kind, ok := names.uint8()
				if !ok {
					return "", false, malformed
				}
				name, ok := names.vector(2)
				if !ok {
					return "", false, malformed
				}
				if kind == 0 {
					if sni != "" {
						return "", false, malformed
					}
					sni = string(name)
				}
			}
		}
	}
	return sni, ech, nil
}

type helloReader []byte

func (h *helloReader) skip(n int) bool {
	if len(*h) < n {
		return false
	}
	*h = (*h)[n:]
	return true
}

func (h *helloReader) uint8() (uint8, bool) {
	if len(*h) < 1 {
		return 0, false
	}
	v := (*h)[0]
	*h = (*h)[1:]
	return v, true
}

func (h *helloReader) uint16() (uint16, bool) {
	if len(*h) < 2 {
		return 0, false
	}
	v := binary.BigEndian.Uint16(*h)
	*h = (*h)[2:]
	return v, true
}

// vector reads a field prefixed by its length in size bytes.
func (h *helloReader) vector(size int) (helloReader, bool) {
	if len(*h) < size {
		return nil, false
	}
	n := 0
	for _, c := range (*h)[:size] {
		n = n<<8 | int(c)
	}
	*h = (*h)[size:]
	if len(*h) < n {
		return nil, false
	}
	v := (*h)[:n]
	*h = (*h)[n:]
	return v, true
}

func (h *helloReader) skipVector(size int) bool {
	_, ok := h.vector(size)
	return ok
}
