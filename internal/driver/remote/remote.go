// SPDX-License-Identifier: BSD-2-Clause

// Package remote is the driver "remote": a Target that forwards every call to a driver
// server (package serve) over ConnectRPC.
//
// TargetConfig.Address is one of:
//
//	unix:///path/to/driver.sock
//	https://host:port
//	http://host:port        (only for localhost)
//
// Options: "token" (bearer token; TargetConfig.Password is used when it is empty),
// "ca_file" (PEM file with extra CA certificates), "insecure_skip_verify" ("true" turns
// certificate checks off; the default is "false").
package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/driver"
	driverv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/driver/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/driver/v1/driverv1connect"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Name is the registered driver name.
const Name = "remote"

func init() {
	driver.Register(Name, "Forwards to a driver server over ConnectRPC (unix socket or HTTPS)", Open)
}

// Target forwards to a remote driver server. It implements driver.Target,
// driver.SwitchFacet, driver.SystemFacet and driver.WirelessFacet. The server may lack a facet:
// Describe lists the facets that work, and a call to a missing facet fails
// with an error that matches connect.CodeUnimplemented.
type Target struct {
	name   string
	target driverv1connect.TargetServiceClient
	sw     driverv1connect.SwitchServiceClient
	sys    driverv1connect.SystemServiceClient
	wifi   driverv1connect.WirelessServiceClient
	hc     *http.Client
}

var (
	_ driver.Target        = (*Target)(nil)
	_ driver.SwitchFacet   = (*Target)(nil)
	_ driver.SystemFacet   = (*Target)(nil)
	_ driver.WirelessFacet = (*Target)(nil)
)

// Open creates the Target. It sends nothing: the first call connects.
func Open(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	return New(cfg)
}

// New is Open with the concrete type.
func New(cfg driver.TargetConfig) (*Target, error) {
	base, transport, err := buildTransport(cfg)
	if err != nil {
		return nil, err
	}
	token := cfg.Options["token"]
	if token == "" {
		token = cfg.Password
	}
	var opts []connect.ClientOption
	if token != "" {
		opts = append(opts, connect.WithInterceptors(bearer(token)))
	}
	hc := &http.Client{Transport: transport}
	return &Target{
		name:   cfg.Name,
		hc:     hc,
		target: driverv1connect.NewTargetServiceClient(hc, base, opts...),
		sw:     driverv1connect.NewSwitchServiceClient(hc, base, opts...),
		sys:    driverv1connect.NewSystemServiceClient(hc, base, opts...),
		wifi:   driverv1connect.NewWirelessServiceClient(hc, base, opts...),
	}, nil
}

func buildTransport(cfg driver.TargetConfig) (string, *http.Transport, error) {
	insecureSkip := false
	if v := cfg.Options["insecure_skip_verify"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", nil, fmt.Errorf("remote: option insecure_skip_verify: %w", err)
		}
		insecureSkip = b
	}
	tr := &http.Transport{
		MaxIdleConns:        4,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	addr := cfg.Address
	switch {
	case strings.HasPrefix(addr, "unix://"):
		path := strings.TrimPrefix(addr, "unix://")
		if path == "" {
			return "", nil, errors.New("remote: empty unix socket path")
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}
		return "http://unix", tr, nil
	case strings.HasPrefix(addr, "http://"), strings.HasPrefix(addr, "https://"):
		u, err := url.Parse(addr)
		if err != nil || u.Host == "" || !validHost(u.Hostname()) {
			return "", nil, errors.New("remote: the address is not a valid URL") // a wrong address can have a password
		}
		if u.Scheme == "http" && !isLocalhost(u.Hostname()) {
			return "", nil, errors.New("remote: plain http is only allowed for localhost, use https")
		}
		if u.Scheme == "https" {
			tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureSkip} //nolint:gosec // opt-in, default false
			if ca := cfg.Options["ca_file"]; ca != "" {
				pem, err := readCA(ca)
				if err != nil {
					return "", nil, fmt.Errorf("remote: read ca_file: %w", err)
				}
				pool, err := x509.SystemCertPool()
				if err != nil || pool == nil {
					pool = x509.NewCertPool()
				}
				if !pool.AppendCertsFromPEM(pem) {
					return "", nil, fmt.Errorf("remote: ca_file %s has no certificates", ca)
				}
				tlsCfg.RootCAs = pool
			}
			tr.TLSClientConfig = tlsCfg
			tr.ForceAttemptHTTP2 = true
		}
		base := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath} // String encodes them again
		return strings.TrimRight(base.String(), "/"), tr, nil
	default:
		return "", nil, errors.New("remote: the address must start with unix://, https:// or http://")
	}
}

// maxCASize is the largest ca_file. The CA bundle of a system has less than 1 MiB.
const maxCASize = 4 << 20

// readCA reads a ca_file. It refuses a file that is not a regular one: a read of a named pipe or a device can never end.
func readCA(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, errors.New("not a regular file")
	case fi.Size() > maxCASize:
		return nil, errors.New("the file is too large")
	}
	return os.ReadFile(path) //nolint:gosec // path comes from the operator config
}

// validHost refuses a host with an encoded character, which can be the "@" after a password. Only an IPv6 zone has a "%".
func validHost(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil || !strings.Contains(host, "%")
}

func isLocalhost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func bearer(token string) connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	})
}

// mapErr keeps the connect error in the chain (use connect.CodeOf to read the code)
// and makes deadline and cancel errors match the context errors. An RPC that the server
// does not have matches errors.ErrUnsupported.
func (t *Target) mapErr(op string, err error) error {
	if err == nil {
		return nil
	}
	// The URL has the address of the config, and a wrong address can have a password in its path.
	var ue *url.Error
	for e := err; errors.As(e, &ue); e = ue.Err {
		ue.URL = "driver server"
	}
	switch connect.CodeOf(err) {
	case connect.CodeDeadlineExceeded:
		return fmt.Errorf("remote %s: %w: %w", op, context.DeadlineExceeded, err)
	case connect.CodeCanceled:
		return fmt.Errorf("remote %s: %w: %w", op, context.Canceled, err)
	case connect.CodeUnimplemented:
		return fmt.Errorf("remote %s: %w: %w", op, errors.ErrUnsupported, err)
	default:
		return fmt.Errorf("remote %s: %w", op, err)
	}
}

// mapPlanErr is mapErr for the Plan calls. Core does not try again after a refusal, so only a SettingRefused detail
// counts as one. CodeUnimplemented alone does not match errors.ErrUnsupported here: connect also makes this code from an
// HTTP 404, for example of a proxy while the server is away, and the two cannot be told apart.
func (t *Target) mapPlanErr(op string, err error) error {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return t.mapErr(op, err)
	}
	for _, d := range ce.Details() {
		if v, derr := d.Value(); derr == nil {
			if r, ok := v.(*driverv1.SettingRefused); ok {
				return fmt.Errorf("remote %s: %w: %w", op, &driver.RefusedError{Setting: r.GetSetting(), Reason: r.GetReason()}, err)
			}
		}
	}
	if ce.Code() == connect.CodeUnimplemented {
		return fmt.Errorf("remote %s: %w", op, err)
	}
	return t.mapErr(op, err)
}

// Describe returns the server's description. The facets are those of the server.
func (t *Target) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	r, err := t.target.Describe(ctx, connect.NewRequest(&driverv1.DescribeRequest{}))
	if err != nil {
		return nil, t.mapErr("describe", err)
	}
	info := r.Msg.GetInfo()
	if info == nil {
		return nil, errors.New("remote describe: empty response")
	}
	return info, nil
}

// Health calls the server's Health.
func (t *Target) Health(ctx context.Context) error {
	_, err := t.target.Health(ctx, connect.NewRequest(&driverv1.HealthRequest{}))
	return t.mapErr("health", err)
}

// Close releases idle connections.
func (t *Target) Close() error {
	t.hc.CloseIdleConnections()
	return nil
}

// SwitchInfo implements driver.SwitchFacet.
func (t *Target) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	r, err := t.sw.GetSwitchInfo(ctx, connect.NewRequest(&driverv1.GetSwitchInfoRequest{Unit: unit}))
	if err != nil {
		return nil, t.mapErr("switch info", err)
	}
	return r.Msg.GetInfo(), nil
}

// CollectPorts implements driver.SwitchFacet.
func (t *Target) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	r, err := t.sw.CollectPorts(ctx, connect.NewRequest(&driverv1.CollectPortsRequest{Unit: unit}))
	if err != nil {
		return nil, t.mapErr("collect ports", err)
	}
	return r.Msg.GetSnapshot(), nil
}

// PlanPorts implements driver.SwitchFacet.
func (t *Target) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	r, err := t.sw.PlanPorts(ctx, connect.NewRequest(&driverv1.PlanPortsRequest{Unit: unit, Desired: desired}))
	if err != nil {
		return nil, t.mapPlanErr("plan ports", err)
	}
	return r.Msg.GetPlan(), nil
}

// ApplyPorts implements driver.SwitchFacet.
func (t *Target) ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	r, err := t.sw.ApplyPorts(ctx, connect.NewRequest(&driverv1.ApplyPortsRequest{Unit: unit, Plan: plan}))
	if err != nil {
		return nil, t.mapErr("apply ports", err)
	}
	return r.Msg.GetResult(), nil
}

// CurrentSystem implements driver.SystemFacet. A server that is older than this RPC gives an
// error that matches errors.ErrUnsupported.
func (t *Target) CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error) {
	r, err := t.sys.CurrentSystem(ctx, connect.NewRequest(&driverv1.CurrentSystemRequest{Unit: unit}))
	if err != nil {
		return nil, t.mapErr("current system", err)
	}
	return r.Msg.GetConfig(), nil
}

// PlanSystem implements driver.SystemFacet.
func (t *Target) PlanSystem(ctx context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	r, err := t.sys.PlanSystem(ctx, connect.NewRequest(&driverv1.PlanSystemRequest{Unit: unit, Desired: desired}))
	if err != nil {
		return nil, t.mapPlanErr("plan system", err)
	}
	return r.Msg.GetPlan(), nil
}

// ApplySystem implements driver.SystemFacet.
func (t *Target) ApplySystem(ctx context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	r, err := t.sys.ApplySystem(ctx, connect.NewRequest(&driverv1.ApplySystemRequest{Unit: unit, Plan: plan}))
	if err != nil {
		return nil, t.mapErr("apply system", err)
	}
	return r.Msg.GetResult(), nil
}

// WirelessInfo implements driver.WirelessFacet.
func (t *Target) WirelessInfo(ctx context.Context, unit int32) (*modelv1.WirelessInfo, error) {
	r, err := t.wifi.GetWirelessInfo(ctx, connect.NewRequest(&driverv1.GetWirelessInfoRequest{Unit: unit}))
	if err != nil {
		return nil, t.mapErr("wireless info", err)
	}
	return r.Msg.GetInfo(), nil
}

// CollectWireless implements driver.WirelessFacet.
func (t *Target) CollectWireless(ctx context.Context, unit int32) (*modelv1.WirelessSnapshot, error) {
	r, err := t.wifi.CollectWireless(ctx, connect.NewRequest(&driverv1.CollectWirelessRequest{Unit: unit}))
	if err != nil {
		return nil, t.mapErr("collect wireless", err)
	}
	snap := r.Msg.GetSnapshot()
	for _, w := range snap.GetConfig().GetWlans() {
		w.Passphrase = "" // a server that breaks the rule must not leak a key
	}
	return snap, nil
}

// PlanWireless implements driver.WirelessFacet.
func (t *Target) PlanWireless(ctx context.Context, unit int32, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error) {
	r, err := t.wifi.PlanWireless(ctx, connect.NewRequest(&driverv1.PlanWirelessRequest{Unit: unit, Desired: desired}))
	if err != nil {
		return nil, t.mapPlanErr("plan wireless", err)
	}
	return r.Msg.GetPlan(), nil
}

// ApplyWireless implements driver.WirelessFacet.
func (t *Target) ApplyWireless(ctx context.Context, unit int32, plan *modelv1.WirelessPlan) (*modelv1.ApplyResult, error) {
	r, err := t.wifi.ApplyWireless(ctx, connect.NewRequest(&driverv1.ApplyWirelessRequest{Unit: unit, Plan: plan}))
	if err != nil {
		return nil, t.mapErr("apply wireless", err)
	}
	return r.Msg.GetResult(), nil
}
