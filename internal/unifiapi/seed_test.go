// SPDX-License-Identifier: BSD-2-Clause

package unifiapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testMAC = "02:00:00:00:00:01"

// api is a console that answers each request with reply and records the requests.
type api struct {
	*httptest.Server
	reply func(w http.ResponseWriter, r *http.Request)

	mu       sync.Mutex
	requests []string // "METHOD path body"
}

func newAPI(t *testing.T, data string) (*api, *Client) {
	t.Helper()
	a := &api{}
	a.reply = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"meta":{"rc":"ok"},"data":`+data+`}`)
	}
	a.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.requests = append(a.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		a.mu.Unlock()
		a.reply(w, r)
	}))
	a.Config.ErrorLog = log.New(io.Discard, "", 0)
	a.StartTLS()
	t.Cleanup(a.Close)
	c := &console{Server: a.Server}
	return a, newClient(t, c.config())
}

func TestNetworks(t *testing.T) {
	long := strings.Repeat("é", 500)
	_, c := newAPI(t, `[{"_id":"a","name":"Default","purpose":"corporate"},
		{"_id":"b","name":"`+testKey+long+`","purpose":"vlan-only","enabled":false,"vlan_enabled":true,"vlan":20},
		{"_id":"c","name":"text","vlan_enabled":true,"vlan":"30"},{"_id":"d","vlan":""}]`)
	got, err := c.Networks(t.Context())
	if err != nil || len(got) != 4 {
		t.Fatal(got, err)
	}
	if got[1].VLAN != 20 || got[2].VLAN != 30 || got[3].VLAN != 0 {
		t.Fatalf("%+v", got)
	}
	if strings.Contains(got[1].Name, testKey) || len([]rune(got[1].Name)) != maxText {
		t.Fatalf("name %q", got[1].Name)
	}
}

func TestDevice(t *testing.T) {
	dev := `{"_id":"0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607","mac":"` + testMAC + `","name":"sw","adopted":true,
		"port_overrides":[{"port_idx":1,"big":123456789012345678901,"nested":{"f":1.50}}]}`
	a, c := newAPI(t, "["+dev+"]")
	got, err := c.Device(t.Context(), "02-00-00-00-00-01")
	if err != nil {
		t.Fatal(err)
	}
	if a.requests[0] != "GET /proxy/network/api/s/default/stat/device/"+testMAC || got.ID != "0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607" {
		t.Fatal(a.requests, got)
	}
	// Numbers do not go through float64.
	o := got.Overrides[0]
	if string(o["big"]) != "123456789012345678901" || string(o["nested"]) != `{"f":1.50}` {
		t.Fatalf("%s %s", o["big"], o["nested"])
	}

	for name, data := range map[string]string{
		"none":        `[]`,
		"two":         "[" + dev + "," + dev + "]",
		"not adopted": "[" + strings.Replace(dev, `"adopted":true`, `"adopted":false`, 1) + "]",
		"another MAC": "[" + strings.Replace(dev, testMAC, "02:00:00:00:00:02", 1) + "]",
	} {
		_, c := newAPI(t, data)
		if _, err := c.Device(t.Context(), testMAC); !errors.Is(err, ErrDevice) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, odd := newAPI(t, "["+strings.Replace(dev, "0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607", "../x", 1)+"]")
	if _, err := odd.Device(t.Context(), testMAC); !errors.Is(err, ErrNotConsole) {
		t.Errorf("odd id: %v", err)
	}
	if _, err := c.Device(t.Context(), "../../x"); err == nil {
		t.Error("no MAC address")
	}
}

func TestCreateNetworkAndOverrides(t *testing.T) {
	a, c := newAPI(t, `[{"_id":"5e1f0c3a-7d2b-4c69-8f10-a1b2c3d4e5f6","name":"VLAN 20","purpose":"vlan-only","enabled":true,"vlan_enabled":true,"vlan":20}]`)
	n, err := c.CreateNetwork(t.Context(), "VLAN 20", 20)
	if err != nil || n.ID != "5e1f0c3a-7d2b-4c69-8f10-a1b2c3d4e5f6" {
		t.Fatal(n, err)
	}
	var o Override
	if err := json.Unmarshal([]byte(`{"port_idx":2,"big":9007199254740993}`), &o); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPortOverrides(t.Context(), "0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607", []Override{o}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPortOverrides(t.Context(), "0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`POST /proxy/network/api/s/default/rest/networkconf {"name":"VLAN 20","purpose":"vlan-only","enabled":true,"vlan_enabled":true,"vlan":20}`,
		`PUT /proxy/network/api/s/default/rest/device/0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607 {"port_overrides":[{"big":9007199254740993,"port_idx":2}]}`,
		`PUT /proxy/network/api/s/default/rest/device/0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607 {"port_overrides":[]}`,
	}
	if !slices.Equal(a.requests, want) {
		t.Fatalf("%v", a.requests)
	}
	if err := c.SetPortOverrides(t.Context(), "a/../b", nil); err == nil || len(a.requests) != 3 {
		t.Fatal("a bad id is sent", err)
	}

	// The console made something else.
	if _, err := c.CreateNetwork(t.Context(), "VLAN 30", 30); !errors.Is(err, ErrNotStored) && !errors.Is(err, ErrNoAnswer) {
		t.Fatal(err)
	}
}

// A write that was sent without a verdict of the console is ErrNoAnswer: it can be done or not.
func TestNoAnswer(t *testing.T) {
	write := func(c *Client, ctx context.Context) error {
		_, err := c.CreateNetwork(ctx, "VLAN 20", 20)
		return err
	}
	cases := []struct {
		name     string
		status   int
		body     string
		noAnswer bool
	}{
		{"API error", 400, `{"meta":{"rc":"error","msg":"api.err.VlanUsed"},"data":[]}`, false},
		{"key refused", 401, `{}`, false},
		{"site", 401, `{"meta":{"rc":"error","msg":"api.err.NoSiteContext"}}`, false},
		{"proxy error", 502, "<html>", true},
		{"server error", 500, `{"meta":{"rc":"error","msg":"api.err.ServerError"},"data":[]}`, true},
		{"not JSON", 200, "OK", true},
		{"other form", 200, `{"meta":{"rc":"ok"},"data":{}}`, true},
		{"nothing made", 200, `{"meta":{"rc":"ok"},"data":[]}`, true},
	}
	for _, x := range cases {
		a, c := newAPI(t, "[]")
		a.reply = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(x.status)
			_, _ = io.WriteString(w, x.body)
		}
		err := write(c, t.Context())
		// "nothing made" is a clear answer, and the client says so.
		if x.name == "nothing made" {
			if !errors.Is(err, ErrNoAnswer) && !errors.Is(err, ErrNotStored) {
				t.Errorf("%s: %v", x.name, err)
			}
			continue
		}
		if errors.Is(err, ErrNoAnswer) != x.noAnswer || err == nil {
			t.Errorf("%s: %v", x.name, err)
		}
		// A read is never "no answer": it changes nothing.
		if _, err := c.Networks(t.Context()); errors.Is(err, ErrNoAnswer) {
			t.Errorf("%s, read: %v", x.name, err)
		}
	}

	// The time limit ends after the request was sent.
	a, c := newAPI(t, "[]")
	release := make(chan struct{})
	defer close(release)
	a.reply = func(http.ResponseWriter, *http.Request) { <-release }
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := write(c, ctx); !errors.Is(err, ErrNoAnswer) {
		t.Error("time limit:", err)
	}

	// Nothing was sent: the context ended before, or there is no console.
	ended, end := context.WithCancel(t.Context())
	end()
	if err := write(c, ended); err == nil || errors.Is(err, ErrNoAnswer) {
		t.Error("ended context:", err)
	}
	gone, c := newAPI(t, "[]")
	gone.Close()
	if err := write(c, t.Context()); !errors.Is(err, ErrConnect) || errors.Is(err, ErrNoAnswer) {
		t.Error("no console:", err)
	}
}
