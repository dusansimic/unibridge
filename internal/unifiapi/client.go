// SPDX-License-Identifier: BSD-2-Clause

package unifiapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dusansimic/unibridge/internal/redact"
)

const (
	timeout     = 15 * time.Second // of one request
	dialTimeout = 5 * time.Second  // also of the TLS handshake
	maxBody     = 32 << 20

	apiPath       = "/proxy/network/api/"
	noSiteContext = "api.err.NoSiteContext"
)

// apiCodeRe finds an error code of the API. Another text of the console does not go into an error.
var apiCodeRe = regexp.MustCompile(`^api\.err\.[A-Za-z0-9]+$`)

// Client calls the API of one site.
type Client struct {
	cfg  Config // normalized
	http *http.Client
}

// New checks cfg and returns a Client. It does not connect.
func New(cfg Config) (*Client, error) {
	var err error
	if cfg.URL, err = NormalizeURL(cfg.URL); err != nil {
		return nil, err
	}
	if cfg.Site, err = NormalizeSite(cfg.Site); err != nil {
		return nil, err
	}
	if cfg.Fingerprint, err = NormalizeFingerprint(cfg.Fingerprint); err != nil {
		return nil, err
	}
	if err := CheckAPIKey(cfg.APIKey); err != nil {
		return nil, err
	}
	tlsCfg, err := tlsConfig(cfg.Fingerprint)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, http: &http.Client{
		Timeout: timeout,
		// No proxy, also not from the environment: the key goes only to the console.
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
			TLSClientConfig:     tlsCfg,
			TLSHandshakeTimeout: dialTimeout,
		},
		// A redirect can send the key to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// A Client has the key, so a format shows only the address and the site.

func (c Client) String() string             { return "unifiapi.Client(" + c.cfg.URL + ", site " + c.cfg.Site + ")" }
func (c Client) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }
func (c Client) LogValue() slog.Value       { return slog.StringValue(c.String()) }

// Info is what a console says about a site.
type Info struct {
	Version  string // of the Network application
	SiteName string // as UniFi shows it
}

// Info reads the version of the Network application and the name of the site. It only reads.
func (c *Client) Info(ctx context.Context) (Info, error) {
	defer c.http.CloseIdleConnections()
	var sites []struct{ Name, Desc string }
	if err := c.do(ctx, http.MethodGet, "self/sites", nil, &sites); err != nil {
		return Info{}, err
	}
	var out Info
	found := false
	for _, s := range sites {
		if s.Name == c.cfg.Site {
			out.SiteName, found = c.Text(s.Desc), true
		}
	}
	if !found {
		return Info{}, &Error{Kind: ErrSiteNotFound, detail: c.scrub(strconv.Quote(c.cfg.Site))}
	}
	var sys []struct{ Version string }
	if err := c.do(ctx, http.MethodGet, "s/"+url.PathEscape(c.cfg.Site)+"/stat/sysinfo", nil, &sys); err != nil {
		return Info{}, err
	}
	if len(sys) == 0 {
		return Info{}, &Error{Kind: ErrNotConsole, detail: "no system information"}
	}
	out.Version = c.Text(sys[0].Version)
	return out, nil
}

// do sends one request to the classic API and decodes the data of the answer into out. path is below /api/. in and out
// can be nil. All calls go through it.
//
// A request other than GET changes the console. When it was sent and the console did not say what happened, the error
// is ErrNoAnswer.
func (c *Client) do(ctx context.Context, method, path string, in, out any) (err error) {
	var sent atomic.Bool // a write got a connection, so the console can have it
	if method != http.MethodGet {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(httptrace.GotConnInfo) { sent.Store(true) },
		})
	}
	defer func() {
		if err != nil && sent.Load() && !errors.Is(err, ErrAPI) && !errors.Is(err, ErrKeyRefused) && !errors.Is(err, ErrSiteNotFound) {
			err = &Error{Kind: ErrNoAnswer, detail: err.Error()}
		}
		var e *Error
		if errors.As(err, &e) {
			e.detail = c.scrub(e.detail)
		}
	}()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("unifiapi: cannot encode the request")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+apiPath+path, body)
	if err != nil {
		return errors.New("unifiapi: cannot make the request")
	}
	req.Header.Set("X-API-KEY", c.cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return connectError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return connectError(ctx, err)
	}
	if len(data) > maxBody {
		return &Error{Kind: ErrTooLarge}
	}
	return decode(resp.StatusCode, data, out)
}

// decode reads an answer of the classic API.
func decode(status int, body []byte, out any) error {
	notConsole := &Error{Kind: ErrNotConsole, detail: fmt.Sprintf("HTTP status %d", status)}
	if status >= 300 && status < 400 {
		return notConsole
	}
	var answer struct {
		Meta *struct{ RC, Msg string }
		Data json.RawMessage
	}
	readable := json.Unmarshal(body, &answer) == nil
	var rc, msg string
	if readable && answer.Meta != nil {
		rc, msg = answer.Meta.RC, answer.Meta.Msg
	}
	switch {
	case status == http.StatusTooManyRequests || status >= 500:
		// The proxy of the console answers so, without JSON, while the Network application starts.
		return &Error{Kind: ErrBusy, detail: fmt.Sprintf("HTTP status %d", status)}
	case msg == noSiteContext:
		return &Error{Kind: ErrSiteNotFound}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &Error{Kind: ErrKeyRefused}
	case !readable:
		return notConsole
	case rc == "error":
		if !apiCodeRe.MatchString(msg) {
			msg = ""
		}
		return &Error{Kind: ErrAPI, detail: msg}
	case status != http.StatusOK || rc != "ok":
		return notConsole
	}
	if out != nil && json.Unmarshal(answer.Data, out) != nil {
		return &Error{Kind: ErrNotConsole, detail: "the answer has an unknown form"}
	}
	return nil
}

// connectError turns an error of the network or of TLS into an Error. The text of err does not go into it: it can have
// bytes from the server. Only the errors of a dial, which have just the address, are copied.
func connectError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("unifiapi: %w", ctx.Err())
	}
	var own *Error // of the fingerprint check
	var verify *tls.CertificateVerificationError
	var op *net.OpError
	var timed net.Error
	switch {
	case errors.As(err, &own):
		return own
	case errors.As(err, &verify):
		return &Error{Kind: ErrUntrusted}
	case errors.As(err, &op) && op.Op == "dial":
		return &Error{Kind: ErrConnect, detail: op.Error()}
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timed) && timed.Timeout():
		return &Error{Kind: ErrConnect, detail: "no answer in time"}
	}
	return &Error{Kind: ErrConnect, detail: "the TLS or HTTP exchange failed"}
}

// scrub removes the key from a text.
func (c *Client) scrub(s string) string {
	forms := redact.Forms(c.cfg.APIKey)
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) }) // the longest first
	for _, f := range forms {
		s = strings.ReplaceAll(s, f, redact.Mask)
	}
	return s
}
