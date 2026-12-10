// Package devpki builds the DEVELOPMENT-ONLY edge PKI: a CA, an ingest server certificate and one
// client certificate per simulated receiver.
//
// Keys are Ed25519 derived from fixed seeds, so certificates and their SHA-256 fingerprints are
// identical on every machine. That lets db/seed/dev.sql carry the real fingerprints. Because the
// private keys are effectively public, production ingest must only trust the production edge CA
// (see docs/DECISIONS.md); nothing here may be deployed.
package devpki

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Receivers are the simulated receiver sites in db/seed/dev.sql (site_name -> receiver id).
var Receivers = map[string]string{
	"ksfo-sim-01": "20000000-0000-7000-8000-000000000001",
	"kjfk-sim-01": "20000000-0000-7000-8000-000000000002",
	"kord-sim-01": "20000000-0000-7000-8000-000000000003",
	"kdfw-sim-01": "20000000-0000-7000-8000-000000000004",
	"katl-sim-01": "20000000-0000-7000-8000-000000000005",
	"cyyz-sim-01": "20000000-0000-7000-8000-000000000006",
}

// ServerNames are the DNS SANs on the dev ingest certificate.
var ServerNames = []string{"localhost", "ingest", "sink", "simulator-sink"}

var (
	notBefore = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	notAfter  = time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
)

func key(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("squelch-dev-pki-v1/" + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func serial(name string) *big.Int {
	h := sha256.Sum256([]byte("serial/" + name))
	return new(big.Int).SetBytes(h[:16])
}

// Cert is a certificate with its key.
type Cert struct {
	DER  []byte
	Key  ed25519.PrivateKey
	X509 *x509.Certificate
}

// Fingerprint is the lower-case hex SHA-256 of the certificate DER (the receiver.cert_fingerprint value).
func (c Cert) Fingerprint() string { return Fingerprint(c.DER) }

// Fingerprint returns the lower-case hex SHA-256 of a DER certificate.
func Fingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

// TLS returns the certificate as a tls.Certificate.
func (c Cert) TLS() tls.Certificate {
	return tls.Certificate{Certificate: [][]byte{c.DER}, PrivateKey: c.Key, Leaf: c.X509}
}

func create(tmpl, parent *x509.Certificate, pub ed25519.PublicKey, signer ed25519.PrivateKey, k ed25519.PrivateKey) Cert {
	der, err := x509.CreateCertificate(nil, tmpl, parent, pub, signer)
	if err != nil {
		panic(fmt.Sprintf("devpki: %v", err))
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		panic(fmt.Sprintf("devpki: %v", err))
	}
	return Cert{DER: der, Key: k, X509: c}
}

// CA is the dev edge CA.
func CA() Cert {
	k := key("ca")
	tmpl := &x509.Certificate{
		SerialNumber:          serial("ca"),
		Subject:               pkix.Name{CommonName: "Squelch DEV edge CA (do not trust)", Organization: []string{"Squelch dev"}},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	return create(tmpl, tmpl, k.Public().(ed25519.PublicKey), k, k)
}

// Server is the dev ingest server certificate (also used by the simulator sink).
func Server() Cert {
	ca := CA()
	k := key("server")
	tmpl := &x509.Certificate{
		SerialNumber: serial("server"),
		Subject:      pkix.Name{CommonName: "ingest (dev)"},
		DNSNames:     ServerNames,
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	return create(tmpl, ca.X509, k.Public().(ed25519.PublicKey), ca.Key, k)
}

// Receiver is the client certificate for a receiver site (CN = site name).
func Receiver(site string) Cert {
	ca := CA()
	k := key("receiver/" + site)
	tmpl := &x509.Certificate{
		SerialNumber: serial("receiver/" + site),
		Subject:      pkix.Name{CommonName: site, Organization: []string{"Squelch dev receivers"}},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	return create(tmpl, ca.X509, k.Public().(ed25519.PublicKey), ca.Key, k)
}

// Pool returns a cert pool containing the dev CA.
func Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(CA().X509)
	return p
}

// ServerTLS is a TLS 1.3 server config that verifies client certificates when presented.
// Endpoints that need a receiver identity must check r.TLS.PeerCertificates themselves.
func ServerTLS() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{Server().TLS()},
		ClientCAs:    Pool(),
		ClientAuth:   tls.VerifyClientCertIfGiven,
	}
}

// ClientTLS is a TLS 1.3 client config presenting the receiver certificate for site.
func ClientTLS(site string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{Receiver(site).TLS()},
		RootCAs:      Pool(),
	}
}

func writePEM(path, typ string, b []byte, mode os.FileMode) error {
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: b}), mode)
}

func writePair(dir, name string, c Cert) error {
	if err := writePEM(filepath.Join(dir, name+".crt"), "CERTIFICATE", c.DER, 0o644); err != nil {
		return err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(c.Key)
	if err != nil {
		return err
	}
	return writePEM(filepath.Join(dir, name+".key"), "PRIVATE KEY", pk, 0o600)
}

// WriteAll writes ca.crt, server.{crt,key} and <site>.{crt,key} for every receiver into dir.
// It returns site -> fingerprint.
func WriteAll(dir string) (map[string]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := writePEM(filepath.Join(dir, "ca.crt"), "CERTIFICATE", CA().DER, 0o644); err != nil {
		return nil, err
	}
	if err := writePair(dir, "server", Server()); err != nil {
		return nil, err
	}
	fps := map[string]string{}
	for site := range Receivers {
		c := Receiver(site)
		if err := writePair(dir, site, c); err != nil {
			return nil, err
		}
		fps[site] = c.Fingerprint()
	}
	return fps, nil
}
