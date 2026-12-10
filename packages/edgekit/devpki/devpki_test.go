package devpki

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
)

func TestDeterministic(t *testing.T) {
	if Receiver("ksfo-sim-01").Fingerprint() != Receiver("ksfo-sim-01").Fingerprint() {
		t.Fatal("fingerprint not stable")
	}
	if CA().Fingerprint() != CA().Fingerprint() || Server().Fingerprint() != Server().Fingerprint() {
		t.Fatal("CA/server not stable")
	}
	if Receiver("ksfo-sim-01").Fingerprint() == Receiver("kjfk-sim-01").Fingerprint() {
		t.Fatal("distinct receivers share a fingerprint")
	}
}

func TestMutualTLS13Handshake(t *testing.T) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", ServerTLS())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- "accept: " + err.Error()
			return
		}
		defer c.Close()
		tc := c.(*tls.Conn)
		if err := tc.Handshake(); err != nil {
			got <- "handshake: " + err.Error()
			return
		}
		st := tc.ConnectionState()
		if st.Version != tls.VersionTLS13 || len(st.PeerCertificates) == 0 {
			got <- "no client cert / not TLS 1.3"
			return
		}
		got <- Fingerprint(st.PeerCertificates[0].Raw)
		_, _ = io.Copy(io.Discard, c)
	}()
	conn, err := tls.Dial("tcp", ln.Addr().String(), withServerName(ClientTLS("ksfo-sim-01"), "localhost"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if fp := <-got; fp != Receiver("ksfo-sim-01").Fingerprint() {
		t.Fatalf("server saw %q", fp)
	}
}

func withServerName(c *tls.Config, name string) *tls.Config {
	c.ServerName = name
	return c
}

func TestServerCertCoversLoopback(t *testing.T) {
	s := Server().X509
	if err := s.VerifyHostname("127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyHostname("ingest"); err != nil {
		t.Fatal(err)
	}
	_ = net.IPv4zero
}
