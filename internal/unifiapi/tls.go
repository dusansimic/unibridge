// SPDX-License-Identifier: BSD-2-Clause

package unifiapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

// pin makes cfg accept only a server whose leaf certificate has the SHA-256 want. It is the only place that turns off
// the certificate check of Go, and it always sets its own check with it. VerifyConnection runs for each connection,
// also for a resumed session.
func pin(cfg *tls.Config, want []byte) {
	cfg.InsecureSkipVerify = true //nolint:gosec // G402: VerifyConnection below checks the certificate
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return &Error{Kind: ErrFingerprint, detail: "the console sent no certificate"}
		}
		got := sha256.Sum256(cs.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(got[:], want) != 1 {
			return &Error{Kind: ErrFingerprint, detail: "received " + hex.EncodeToString(got[:])}
		}
		return nil
	}
}

// tlsConfig returns the TLS config for a normalized fingerprint. An empty one means the normal check of Go.
func tlsConfig(fingerprint string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if fingerprint == "" {
		return cfg, nil
	}
	want, err := hex.DecodeString(fingerprint)
	if err != nil {
		return nil, err
	}
	pin(cfg, want)
	return cfg, nil
}

// Certificate is the leaf certificate of a console.
type Certificate struct {
	Fingerprint         string // SHA-256, lower case hex
	Subject, Issuer     string
	NotBefore, NotAfter time.Time
	// Trusted: the certificate is valid for the CAs of the system and for this address.
	Trusted bool
}

// FetchCertificate reads the certificate of the console at address. It makes only a TLS handshake: it never sends an
// HTTP request or a key.
func FetchCertificate(ctx context.Context, address string) (Certificate, error) {
	return fetchCertificate(ctx, address, nil)
}

// fetchCertificate does the work of FetchCertificate. roots nil means the CAs of the system.
func fetchCertificate(ctx context.Context, address string, roots *x509.CertPool) (Certificate, error) {
	address, err := NormalizeURL(address)
	if err != nil {
		return Certificate{}, err
	}
	u, err := url.Parse(address)
	if err != nil {
		return Certificate{}, errors.New("not a valid address")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return Certificate{}, connectError(ctx, err)
	}
	// The normal check of Go. When it fails, the error has the certificates that the server sent.
	name, _, _ := strings.Cut(u.Hostname(), "%") // without the zone of an IPv6 address
	conn := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: name, RootCAs: roots})
	defer func() { _ = conn.Close() }()
	hctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	trusted := true
	var certs []*x509.Certificate
	var verify *tls.CertificateVerificationError
	switch err := conn.HandshakeContext(hctx); {
	case err == nil:
		certs = conn.ConnectionState().PeerCertificates
	case errors.As(err, &verify):
		certs, trusted = verify.UnverifiedCertificates, false
	default:
		return Certificate{}, connectError(ctx, err)
	}
	if len(certs) == 0 {
		return Certificate{}, &Error{Kind: ErrConnect, detail: "the console sent no certificate"}
	}
	leaf := certs[0]
	sum := sha256.Sum256(leaf.Raw)
	text := func(s string) string { return strings.ToValidUTF8(s, "?") } // the server chooses the names
	return Certificate{
		Fingerprint: hex.EncodeToString(sum[:]),
		Subject:     text(leaf.Subject.String()), Issuer: text(leaf.Issuer.String()),
		NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter,
		Trusted: trusted,
	}, nil
}
