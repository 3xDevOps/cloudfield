package spike

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// proxy is the fault point of the link: the host dials it, it dials the
// primary's link port. It can delay each direction, stall (keep the
// connections and pass nothing) and cut (close every connection and refuse
// new ones). It touches only its own port.
type proxy struct {
	to string

	mu      sync.Mutex
	delay   time.Duration
	cut     bool
	stalled chan struct{} // closed when not stalled
	conns   map[net.Conn]bool
}

type chunk struct {
	at   time.Time
	data []byte
}

// ProxyMain is `spike-primary proxy`.
func ProxyMain(args []string) error {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", ":7422", "where the host dials")
	to := fs.String("to", "127.0.0.1:7423", "the primary's link port")
	ctl := fs.String("ctl", "127.0.0.1:7424", "control port: delay <ms>, stall, cut, heal, status")
	_ = fs.Parse(args)
	open := make(chan struct{})
	close(open)
	p := &proxy{to: *to, stalled: open, conns: map[net.Conn]bool{}}
	cl, err := net.Listen("tcp", *ctl)
	if err != nil {
		return err
	}
	go p.control(cl)
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go p.serve(c)
	}
}

func (p *proxy) control(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		line, _ := bufio.NewReader(c).ReadString('\n')
		_, _ = fmt.Fprintln(c, p.command(strings.Fields(line)))
		_ = c.Close()
	}
}

func (p *proxy) command(f []string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(f) == 0 {
		return "error: empty command"
	}
	switch f[0] {
	case "delay":
		if len(f) != 2 {
			return "error: delay <ms each way>"
		}
		ms, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return "error: " + err.Error()
		}
		p.delay = time.Duration(ms * float64(time.Millisecond))
	case "stall":
		select {
		case <-p.stalled:
			p.stalled = make(chan struct{})
		default:
		}
	case "cut":
		p.cut = true
		for c := range p.conns {
			_ = c.Close()
		}
	case "heal":
		p.cut = false
		select {
		case <-p.stalled:
		default:
			close(p.stalled)
		}
	case "status":
	default:
		return "error: unknown command " + f[0]
	}
	stalled := true
	select {
	case <-p.stalled:
		stalled = false
	default:
	}
	return fmt.Sprintf("ok delay_ms=%.1f cut=%t stalled=%t connections=%d", float64(p.delay.Microseconds())/1000, p.cut, stalled, len(p.conns)/2)
}

func (p *proxy) serve(c net.Conn) {
	p.mu.Lock()
	cut := p.cut
	p.mu.Unlock()
	if cut {
		_ = c.Close()
		return
	}
	up, err := net.DialTimeout("tcp", p.to, 5*time.Second)
	if err != nil {
		_ = c.Close()
		return
	}
	p.mu.Lock()
	p.conns[c], p.conns[up] = true, true
	p.mu.Unlock()
	done := make(chan struct{}, 2)
	go func() { p.forward(up, c); done <- struct{}{} }()
	go func() { p.forward(c, up); done <- struct{}{} }()
	<-done
	_ = c.Close()
	_ = up.Close()
	<-done
	p.mu.Lock()
	delete(p.conns, c)
	delete(p.conns, up)
	p.mu.Unlock()
}

// forward passes src to dst, each chunk no sooner than the delay after it
// was read. The queue holds at most 64 MiB.
func (p *proxy) forward(dst, src net.Conn) {
	queue := make(chan chunk, 1024)
	go func() {
		defer close(queue)
		for {
			buf := make([]byte, 64<<10)
			n, err := src.Read(buf)
			if n > 0 {
				queue <- chunk{time.Now(), buf[:n]}
			}
			if err != nil {
				return
			}
		}
	}()
	for ch := range queue {
		p.mu.Lock()
		delay, stalled := p.delay, p.stalled
		p.mu.Unlock()
		if wait := time.Until(ch.at.Add(delay)); wait > 0 {
			time.Sleep(wait)
		}
		<-stalled
		if _, err := dst.Write(ch.data); err != nil {
			_ = src.Close()
			for range queue {
			}
			return
		}
	}
}

// ProxyCtl sends one command to the proxy's control port.
func ProxyCtl(addr, command string) (string, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	if _, err = fmt.Fprintln(c, command); err != nil {
		return "", err
	}
	out, err := io.ReadAll(c)
	reply := strings.TrimSpace(string(out))
	if err == nil && !strings.HasPrefix(reply, "ok") {
		err = fmt.Errorf("proxy: %s", reply)
	}
	return reply, err
}
