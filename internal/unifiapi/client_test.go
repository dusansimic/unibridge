// SPDX-License-Identifier: BSD-2-Clause

package unifiapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const testKey = "Test0Key1abcdefgh"

type answer struct {
	status int
	body   string
}

var (
	sitesOK   = answer{200, `{"meta":{"rc":"ok"},"data":[{"name":"default","desc":"Default"},{"name":"lab-1","desc":"Lab"}]}`}
	sysinfoOK = answer{200, `{"meta":{"rc":"ok"},"data":[{"version":"11.1.61"}]}`}
)

// console is a fake UniFi OS console. It records its requests.
type console struct {
	*httptest.Server
	sites, sysinfo answer

	mu       sync.Mutex
	requests []string // path and key
}

func newConsole(t *testing.T, mod func(*httptest.Server)) *console {
	t.Helper()
	c := &console{sites: sitesOK, sysinfo: sysinfoOK}
	c.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.requests = append(c.requests, r.URL.Path+" "+r.Header.Get("X-API-KEY"))
		c.mu.Unlock()
		a := c.sites
		if strings.HasSuffix(r.URL.Path, "/stat/sysinfo") {
			a = c.sysinfo
		}
		if a.status >= 300 && a.status < 400 {
			w.Header().Set("Location", a.body)
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	c.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshakes
	if mod != nil {
		mod(c.Server)
	}
	c.StartTLS()
	t.Cleanup(c.Close)
	return c
}

func (c *console) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.requests...)
}

func (c *console) fingerprint() string {
	sum := sha256.Sum256(c.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

func (c *console) roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c.Certificate())
	return p
}

func (c *console) config() Config {
	return Config{URL: c.URL, Fingerprint: c.fingerprint(), APIKey: testKey}
}

func newClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func tlsOf(c *Client) *tls.Config { return c.http.Transport.(*http.Transport).TLSClientConfig }

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://192.0.2.1":         "https://192.0.2.1",
		" https://192.0.2.1/ ":      "https://192.0.2.1",
		"HTTPS://console.test:8443": "https://console.test:8443",
		"https://[2001:db8::1]:443": "https://[2001:db8::1]:443",
		"https://console.test:":     "https://console.test",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{
		"", "192.0.2.1", "http://192.0.2.1", "https://", "https://:443", "https://admin:hunter22@192.0.2.1",
		"https://hunter22@192.0.2.1", "https://192.0.2.1/proxy", "https://192.0.2.1//", "https://192.0.2.1?k=hunter22",
		"https://192.0.2.1?", "https://192.0.2.1#x", "https://192.0.2.1#", "https://admin:hunter22@bad host",
		"https://192.0.2.1:hunter22", "https:opaque",
	} {
		got, err := NormalizeURL(in)
		if err == nil {
			t.Errorf("%q: accepted as %q", in, got)
		} else if strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%q: the error repeats the input: %v", in, err)
		}
	}
}

func TestNormalizeFingerprintSiteKey(t *testing.T) {
	hex64 := strings.Repeat("ab", 32)
	colons := strings.TrimSuffix(strings.Repeat("AB:", 32), ":")
	for in, want := range map[string]string{"": "", "  ": "", hex64: hex64, strings.ToUpper(hex64): hex64, colons: hex64} {
		if got, err := NormalizeFingerprint(in); err != nil || got != want {
			t.Errorf("fingerprint %q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{":", "ab", hex64 + "ab", strings.Repeat("zz", 32), "SHA256:" + hex64} {
		if got, err := NormalizeFingerprint(in); err == nil {
			t.Errorf("fingerprint %q: accepted as %q", in, got)
		}
	}
	for in, want := range map[string]string{"": "default", "a_B-9": "a_B-9"} {
		if got, err := NormalizeSite(in); err != nil || got != want {
			t.Errorf("site %q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"a/b", "..", "a b", "a?x", "a%2F"} {
		if _, err := NormalizeSite(in); err == nil {
			t.Errorf("site %q: accepted", in)
		}
	}
	for _, in := range []string{"", "short77", "with space 123", "new\nline123", "tab\t12345678", "caf\u00e9123456"} {
		if err := CheckAPIKey(in); err == nil {
			t.Errorf("key %q: accepted", in)
		}
		if _, err := New(Config{URL: "https://192.0.2.1", APIKey: in}); err == nil {
			t.Errorf("New with key %q: accepted", in)
		}
	}
}

func TestInfo(t *testing.T) {
	c := newConsole(t, nil)
	cfg := c.config()
	cfg.Fingerprint = strings.ToUpper(cfg.Fingerprint)
	info, err := newClient(t, cfg).Info(context.Background())
	if err != nil || info != (Info{Version: "11.1.61", SiteName: "Default"}) {
		t.Fatalf("%+v %v", info, err)
	}
	want := []string{"/proxy/network/api/self/sites " + testKey, "/proxy/network/api/s/default/stat/sysinfo " + testKey}
	if got := c.seen(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("requests %q", got)
	}
}

func TestInfoErrors(t *testing.T) {
	var redirected sync.Once
	followed := false
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected.Do(func() { followed = true })
	}))
	defer target.Close()

	apiError := func(status int, msg string) answer {
		return answer{status, `{"meta":{"rc":"error","msg":"` + msg + `"},"data":[]}`}
	}
	for name, x := range map[string]struct {
		site           string
		sites, sysinfo answer
		kind           error
		contains       string
	}{
		"key refused":      {sites: answer{401, `{"error":{"code":401,"message":"Unauthorized"}}`}, kind: ErrKeyRefused},
		"no rights":        {sites: answer{403, `{"error":{"code":403,"message":"Forbidden"}}`}, kind: ErrKeyRefused},
		"site not listed":  {site: "other", kind: ErrSiteNotFound, contains: `"other"`},
		"no site context":  {sysinfo: apiError(401, "api.err.NoSiteContext"), kind: ErrSiteNotFound},
		"api error":        {sites: apiError(200, "api.err.NoPermission"), kind: ErrAPI, contains: "api.err.NoPermission"},
		"api error 400":    {sysinfo: apiError(400, "api.err.Invalid"), kind: ErrAPI, contains: "api.err.Invalid"},
		"api error 404":    {sites: apiError(404, "api.err.NotFound"), kind: ErrAPI, contains: "api.err.NotFound"},
		"strange code":     {sites: apiError(400, "server text SECRETBODY"), kind: ErrAPI},
		"not found":        {sites: answer{404, "SECRETBODY"}, kind: ErrNotConsole, contains: "404"},
		"html":             {sites: answer{200, "<html>SECRETBODY</html>"}, kind: ErrNotConsole},
		"json without rc":  {sites: answer{200, `{"data":[]}`}, kind: ErrNotConsole},
		"unknown data":     {sites: answer{200, `{"meta":{"rc":"ok"},"data":"SECRETBODY"}`}, kind: ErrNotConsole},
		"401 without json": {sites: answer{401, "SECRETBODY"}, kind: ErrKeyRefused},
		"403 without json": {sites: answer{403, "<html>SECRETBODY</html>"}, kind: ErrKeyRefused},
		"too many":         {sites: answer{429, "SECRETBODY"}, kind: ErrBusy, contains: "429"},
		"starting":         {sites: answer{502, "<html>SECRETBODY</html>"}, kind: ErrBusy, contains: "502"},
		"server error":     {sysinfo: apiError(500, "api.err.ServerError"), kind: ErrBusy, contains: "500"},
		"redirect":         {sites: answer{302, target.URL + "/SECRETBODY"}, kind: ErrNotConsole, contains: "302"},
		"no system info":   {sysinfo: answer{200, `{"meta":{"rc":"ok"},"data":[]}`}, kind: ErrNotConsole},
		"too large":        {sites: answer{200, strings.Repeat(" ", maxBody+1)}, kind: ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			c := newConsole(t, nil)
			if x.sites.status != 0 {
				c.sites = x.sites
			}
			if x.sysinfo.status != 0 {
				c.sysinfo = x.sysinfo
			}
			cfg := c.config()
			cfg.Site = x.site
			_, err := newClient(t, cfg).Info(context.Background())
			var own *Error
			if !errors.As(err, &own) || !errors.Is(err, x.kind) || !strings.Contains(err.Error(), x.contains) {
				t.Fatalf("%v", err)
			}
			for _, s := range []string{"SECRETBODY", testKey} {
				if strings.Contains(err.Error(), s) {
					t.Fatalf("the error has %q: %v", s, err)
				}
			}
		})
	}
	if followed {
		t.Fatal("a redirect was followed")
	}
}

func TestInfoIsNotTooLong(t *testing.T) {
	c := newConsole(t, nil)
	long := strings.Repeat("x", 10*maxText)
	c.sites = answer{200, `{"meta":{"rc":"ok"},"data":[{"name":"default","desc":"` + long + `"}]}`}
	c.sysinfo = answer{200, `{"meta":{"rc":"ok"},"data":[{"version":"` + long + `"}]}`}
	info, err := newClient(t, c.config()).Info(context.Background())
	if err != nil || len(info.SiteName) != maxText || len(info.Version) != maxText {
		t.Fatalf("%d %d %v", len(info.SiteName), len(info.Version), err)
	}
}

// A console can send the key back. It must not come out again.
func TestKeyEchoIsScrubbed(t *testing.T) {
	const key = "api.err.Looks0like1a2code"
	c := newConsole(t, nil)
	cfg := c.config()
	cfg.APIKey = key
	c.sites = answer{200, `{"meta":{"rc":"error","msg":"` + key + `"}}`}
	if _, err := newClient(t, cfg).Info(context.Background()); err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("%v", err)
	}
	c.sites = answer{200, `{"meta":{"rc":"ok"},"data":[{"name":"default","desc":"name ` + key + `"}]}`}
	c.sysinfo = answer{200, `{"meta":{"rc":"ok"},"data":[{"version":"` + key + `"}]}`}
	info, err := newClient(t, cfg).Info(context.Background())
	if err != nil || strings.Contains(info.Version+info.SiteName, key) {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestPin(t *testing.T) {
	ctx := context.Background()
	c := newConsole(t, nil)
	wrong := c.config()
	wrong.Fingerprint = strings.Repeat("00", 32)
	_, err := newClient(t, wrong).Info(ctx)
	if !errors.Is(err, ErrFingerprint) || !strings.Contains(err.Error(), c.fingerprint()) {
		t.Fatalf("wrong pin: %v", err)
	}
	none := c.config()
	none.Fingerprint = ""
	if _, err := newClient(t, none).Info(ctx); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("no pin, self-signed: %v", err)
	}
	if got := c.seen(); len(got) != 0 {
		t.Fatalf("a request arrived: %q", got)
	}

	// Without a pin, a certificate of a known CA is good. The pin is then not there.
	client := newClient(t, none)
	if cfg := tlsOf(client); cfg.InsecureSkipVerify || cfg.VerifyConnection != nil {
		t.Fatal("no pin must give the normal check of Go")
	}
	tlsOf(client).RootCAs = c.roots()
	if _, err := client.Info(ctx); err != nil {
		t.Fatalf("known CA: %v", err)
	}
	// A pin is checked also when the CA is known: it is the only certificate that counts.
	client = newClient(t, wrong)
	tlsOf(client).RootCAs = c.roots()
	if _, err := client.Info(ctx); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("known CA, wrong pin: %v", err)
	}
}

func TestPinOnResumedSession(t *testing.T) {
	c := newConsole(t, nil)
	cache := tls.NewLRUClientSessionCache(4)
	connect := func(client *Client) (resumed []bool, err error) {
		cfg := tlsOf(client)
		cfg.ClientSessionCache = cache
		check := cfg.VerifyConnection
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			resumed = append(resumed, cs.DidResume)
			return check(cs)
		}
		_, err = client.Info(context.Background())
		return resumed, err
	}
	if _, err := connect(newClient(t, c.config())); err != nil {
		t.Fatal(err)
	}
	got, err := connect(newClient(t, c.config()))
	if err != nil || len(got) == 0 || !got[0] {
		t.Fatalf("resumed %v %v", got, err)
	}
	wrong := c.config()
	wrong.Fingerprint = strings.Repeat("00", 32)
	got, err = connect(newClient(t, wrong))
	if !errors.Is(err, ErrFingerprint) || len(got) != 1 || !got[0] {
		t.Fatalf("resumed with a wrong pin: %v %v", got, err)
	}
}

func TestTLSVersion(t *testing.T) {
	c := newConsole(t, func(s *httptest.Server) {
		s.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11} //nolint:gosec // the test
	})
	if _, err := newClient(t, c.config()).Info(context.Background()); !errors.Is(err, ErrConnect) {
		t.Fatalf("%v", err)
	}
	if got := c.seen(); len(got) != 0 {
		t.Fatalf("a request arrived: %q", got)
	}
}

func TestConnect(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "https://" + l.Addr().String()
	_ = l.Close()
	client := newClient(t, Config{URL: closed, APIKey: testKey})
	if client.http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the client must not use a proxy")
	}
	if _, err := client.Info(context.Background()); !errors.Is(err, ErrConnect) || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("%v", err)
	}
	if _, err := FetchCertificate(context.Background(), closed); !errors.Is(err, ErrConnect) {
		t.Fatalf("certificate: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Info(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	// A server without TLS.
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	address := strings.Replace(plain.URL, "http://", "https://", 1)
	if _, err := newClient(t, Config{URL: address, APIKey: testKey}).Info(context.Background()); !errors.Is(err, ErrConnect) {
		t.Fatalf("plain server: %v", err)
	}
	if _, err := FetchCertificate(context.Background(), address); !errors.Is(err, ErrConnect) {
		t.Fatalf("plain server certificate: %v", err)
	}
}

func TestFetchCertificate(t *testing.T) {
	ctx := context.Background()
	c := newConsole(t, nil)
	cert, err := FetchCertificate(ctx, c.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	leaf := c.Certificate()
	if cert.Fingerprint != c.fingerprint() || cert.Trusted || cert.Subject != leaf.Subject.String() ||
		cert.Issuer != leaf.Issuer.String() || !cert.NotBefore.Equal(leaf.NotBefore) || !cert.NotAfter.Equal(leaf.NotAfter) {
		t.Fatalf("%+v", cert)
	}
	cert, err = fetchCertificate(ctx, c.URL, c.roots())
	if err != nil || !cert.Trusted || cert.Fingerprint != c.fingerprint() {
		t.Fatalf("known CA: %+v %v", cert, err)
	}
	// The certificate of the test server is not valid for "localhost".
	cert, err = fetchCertificate(ctx, strings.Replace(c.URL, "127.0.0.1", "localhost", 1), c.roots())
	if err != nil || cert.Trusted || cert.Fingerprint != c.fingerprint() {
		t.Fatalf("wrong host name: %+v %v", cert, err)
	}
	if _, err := FetchCertificate(ctx, "http://192.0.2.1"); err == nil {
		t.Fatal("http accepted")
	}
	if got := c.seen(); len(got) != 0 {
		t.Fatalf("a request arrived: %q", got)
	}
}

func TestKeyIsNeverPrinted(t *testing.T) {
	cfg := Config{URL: "https://192.0.2.1", APIKey: testKey}
	client := newClient(t, cfg)
	var out bytes.Buffer
	for _, v := range []any{cfg, &cfg, client, *client, []any{client, cfg}} {
		for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			_, _ = fmt.Fprintf(&out, f+"\n", v)
		}
		slog.New(slog.NewTextHandler(&out, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "v", v)
	}
	for _, s := range []string{testKey, hex.EncodeToString([]byte(testKey))} {
		if strings.Contains(out.String(), s) {
			t.Fatalf("the key is in the output:\n%s", out.String())
		}
	}
}
