// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxReply      = 16 << 20
	maxCAFile     = 4 << 20
	maxDeviceText = 300
)

// endpoint is the parsed address of the device.
type endpoint struct {
	scheme, host, port string
}

var reHostName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// parseAddress reads host, host:port or a URL with the scheme https or http. http is only for a loopback host,
// because it shows the password on the network. An error never shows the address: it can have a password.
func parseAddress(address string) (endpoint, error) {
	bad := func(why string) (endpoint, error) { return endpoint{}, errors.New("address: " + why) }
	scheme, rest, hasScheme := strings.Cut(address, "://")
	if !hasScheme {
		scheme, rest = "https", address
	}
	scheme = strings.ToLower(scheme)
	if strings.Contains(rest, "@") {
		return bad("user information is not allowed, set the user name and the password in the credentials")
	}
	if scheme != "https" && scheme != "http" {
		return bad("the scheme must be https (or http for a loopback host)")
	}
	rest = strings.TrimSuffix(rest, "/")
	if strings.ContainsAny(rest, "/?#") {
		return bad("use host or host:port, without a path, a query or a fragment")
	}
	e := endpoint{scheme: scheme, host: rest}
	hasPort, v6 := false, false
	switch {
	case strings.HasPrefix(rest, "["):
		host, tail, ok := strings.Cut(rest[1:], "]")
		if !ok {
			return bad("\"[\" without \"]\"")
		}
		e.host, v6 = host, true
		if tail != "" {
			if e.port, hasPort = strings.CutPrefix(tail, ":"); !hasPort {
				return bad("only \":port\" can follow \"]\"")
			}
		}
	case strings.Count(rest, ":") == 1:
		e.host, e.port, hasPort = strings.Cut(rest, ":")
	case strings.Contains(rest, ":"):
		v6 = true
	}
	if hasPort {
		if n, err := strconv.Atoi(e.port); err != nil || n < 1 || n > 65535 {
			return bad("the port must be a number from 1 to 65535")
		}
	}
	if v6 {
		if hasScheme {
			e.host = strings.Replace(e.host, "%25", "%", 1)
		}
		if a, err := netip.ParseAddr(e.host); err != nil || !a.Is6() {
			return bad("not an IPv6 address")
		}
	} else if !reHostName.MatchString(e.host) {
		return bad("the host is missing or has characters that a host name cannot have")
	}
	if scheme == "http" && !e.loopback() {
		return bad("http shows the password on the network: use https. http is only for a loopback host")
	}
	return e, nil
}

func (e endpoint) loopback() bool {
	if strings.EqualFold(e.host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(e.host)
	return err == nil && a.Unmap().IsLoopback()
}

func (e endpoint) base() string {
	host := strings.Replace(e.host, "%", "%25", 1)
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if e.port != "" {
		host += ":" + e.port
	}
	return e.scheme + "://" + host + "/rest/"
}

// tlsConfig builds the TLS settings from the options ca_file and cert_sha256. No option turns the check off.
func tlsConfig(scheme, caFile, pin string) (*tls.Config, error) {
	switch {
	case caFile != "" && pin != "":
		return nil, errors.New("options ca_file and cert_sha256: use only one of them")
	case scheme == "http" && (caFile != "" || pin != ""):
		return nil, errors.New("options ca_file and cert_sha256 need https")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		// A read of a named pipe or a device can never end.
		if fi, err := os.Stat(caFile); err != nil {
			return nil, fmt.Errorf("option ca_file: %w", err)
		} else if !fi.Mode().IsRegular() || fi.Size() > maxCAFile {
			return nil, errors.New("option ca_file: not a regular file, or too large")
		}
		pem, err := os.ReadFile(caFile) //nolint:gosec // the owner sets the path in the config
		if err != nil {
			return nil, fmt.Errorf("option ca_file: %w", err)
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("option ca_file: the file has no PEM certificate")
		}
	}
	if pin != "" {
		want, err := hex.DecodeString(strings.ReplaceAll(pin, ":", ""))
		if err != nil || len(want) != sha256.Size {
			return nil, errors.New("option cert_sha256: want the SHA-256 fingerprint of the certificate, 64 hex digits")
		}
		// The fingerprint replaces the check of chain, name and expiry. VerifyConnection also runs for resumed sessions.
		cfg.InsecureSkipVerify = true //nolint:gosec // VerifyConnection checks the certificate
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("cert_sha256: the device sent no certificate")
			}
			if got := sha256.Sum256(cs.PeerCertificates[0].Raw); !bytes.Equal(got[:], want) {
				return fmt.Errorf("the certificate of the device does not match cert_sha256, the device sent %x", got)
			}
			return nil
		}
	}
	return cfg, nil
}

// client is a RouterOS REST client. It never retries a write.
type client struct {
	base           string
	user, password string
	timeout        time.Duration
	http           *http.Client
	secrets        *strings.Replacer

	mu            sync.Mutex
	local, remote netip.Addr // of the last connection
}

func newClient(e endpoint, user, password string, timeout time.Duration, tc *tls.Config) *client {
	var secrets []string
	// The longest forms come first.
	for _, s := range []string{user + ":" + password, password} {
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(s)), "***",
			base64.RawStdEncoding.EncodeToString([]byte(s)), "***")
	}
	secrets = append(secrets, password, "***")
	return &client{
		base: e.base(), user: user, password: password, timeout: timeout,
		secrets: strings.NewReplacer(secrets...),
		http: &http.Client{
			// No proxy: the password goes to the device only.
			Transport:     &http.Transport{TLSClientConfig: tc, MaxConnsPerHost: 2, IdleConnTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// clean removes the password and the basic-auth value from a text.
func (c *client) clean(s string) string { return c.secrets.Replace(s) }

// deviceText makes a text from the device (or from the network stack) safe for an error message.
func (c *client) deviceText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, c.clean(s))
	if len(s) > maxDeviceText {
		s = strings.ToValidUTF8(s[:maxDeviceText], "") + "..."
	}
	return s
}

func (c *client) addrs() (local, remote netip.Addr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.local, c.remote
}

func (c *client) gotConn(i httptrace.GotConnInfo) {
	addr := func(a net.Addr) netip.Addr {
		ap, err := netip.ParseAddrPort(a.String())
		if err != nil {
			return netip.Addr{}
		}
		return ap.Addr().Unmap().WithZone("")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.local, c.remote = addr(i.Conn.LocalAddr()), addr(i.Conn.RemoteAddr())
}

// get lists a menu with the given properties (and .id) into out.
func (c *client) get(ctx context.Context, menu, properties string, out any) error {
	if properties != "" {
		menu += "?.proplist=" + properties
	}
	return c.do(ctx, http.MethodGet, menu, nil, out)
}

// do sends one request. The path goes into the URL as it is: RouterOS needs the "*" of an ID unescaped.
func (c *client) do(ctx context.Context, method, path string, body map[string]string, out any) error {
	menu, _, _ := strings.Cut(path, "?")
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s %s: "+format, append([]any{method, menu}, args...)...)
	}
	rctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	rctx = httptrace.WithClientTrace(rctx, &httptrace.ClientTrace{GotConn: c.gotConn})

	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fail("%w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(rctx, method, c.base+path, rd)
	if err != nil {
		return fail("the request cannot be built")
	}
	req.SetBasicAuth(c.user, c.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	// transport keeps only the identity of a context error: the text of the other errors can have device data.
	transport := func(err error) error {
		for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
			if errors.Is(err, ctxErr) {
				return fail("no answer: %w", ctxErr)
			}
		}
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return fail("%s (for a self-signed certificate set the option ca_file or cert_sha256)", c.deviceText(err.Error()))
		}
		return fail("%s", c.deviceText(err.Error()))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return transport(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil {
		return transport(err)
	}
	if len(data) > maxReply {
		return fail("the reply is larger than %d bytes", maxReply)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fail("%s", c.statusText(resp.StatusCode, data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fail("the reply is not the expected JSON: %s", c.deviceText(err.Error()))
		}
	}
	return nil
}

// statusText explains an error answer. Of the body it uses only "detail" and "message" of a JSON error.
func (c *client) statusText(status int, data []byte) string {
	switch {
	case status == http.StatusUnauthorized:
		return "login refused: wrong user name or password, or the user group has no rest-api and api policy"
	case status >= 300 && status < 400:
		return fmt.Sprintf("the device answered %d with a redirect, unibridge does not follow redirects", status)
	}
	text := fmt.Sprintf("the device answered %d %s", status, http.StatusText(status))
	var e struct{ Detail, Message string }
	if json.Unmarshal(data, &e) == nil && (e.Detail != "" || e.Message != "") {
		if e.Detail == "" {
			e.Detail = e.Message
		}
		return text + ": " + c.deviceText(e.Detail)
	}
	if status == http.StatusForbidden {
		text += " (REST can be off for this protocol, see /ip/service/webserver)"
	}
	return text
}
