package syncd

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

type probeConn struct {
	ssh.Conn
	probes int
	closed chan struct{}
}

func (c *probeConn) SendRequest(_ string, _ bool, _ []byte) (bool, []byte, error) {
	c.probes++
	if c.probes > 1 {
		<-c.closed
	}
	return false, nil, nil
}

func (c *probeConn) Close() error {
	close(c.closed)
	return nil
}

func TestKeepaliveTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &probeConn{closed: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go keepalive(ctx, &ssh.Client{Conn: conn})
		time.Sleep(2 * keepaliveInterval)
		synctest.Wait()
		select {
		case <-conn.closed:
			t.Fatal("refusal closed connection")
		default:
		}
		if conn.probes != 2 {
			t.Fatal("refusal should leave the connection open for a second probe")
		}
		time.Sleep(keepaliveInterval)
		synctest.Wait()
		select {
		case <-conn.closed:
		default:
			close(conn.closed)
			t.Fatal("unanswered probe left connection open")
		}
	})
}
