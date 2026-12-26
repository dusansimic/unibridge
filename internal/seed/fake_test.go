// SPDX-License-Identifier: BSD-2-Clause

package seed

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dusansimic/unibridge/internal/unifiapi"
)

const (
	testKey    = "Test0Key1abcdefgh"
	testDevice = "0f7a1c52-3b6d-4e8f-9a01-b2c3d4e5f607" // 11.1.61 has a UUID, 10.6.109 has 24 digits
)

// fake is a console with one site and one switch. It behaves as measured on Network 11.1.61: a PUT replaces the whole
// array of overrides, unknown network ids are replaced without an error, the native network cannot be excluded, half
// duplex is refused with the whole request, "tagged_networkconf_ids" is dropped, and an empty voice network is added. A
// little after a new network, runJobs excludes it from the ports that have a custom list.
type fake struct {
	url, fingerprint string

	mu        sync.Mutex
	requests  []string // "METHOD path" of the requests
	bodies    []string // of the writes
	networks  []map[string]any
	overrides []unifiapi.Override
	nextID    int
	posts     int
	puts      int
	jobs      []string // new networks that no port excludes yet

	// Hooks of a test. They run without the lock.
	post    func(n int, w http.ResponseWriter) bool // true: it answered
	put     func(w http.ResponseWriter) bool        // true: it answered
	stored  func()                                  // after a PUT changed the overrides, before the answer
	getDev  func(n int, w http.ResponseWriter) bool // n counts from 1
	devGets int
}

func answer(w http.ResponseWriter, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintf(w, `{"meta":{"rc":"ok"},"data":%s}`, b)
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"meta":{"rc":"error","msg":%q},"data":[]}`, code)
}

// newFake starts a console with the default network and VLAN 10.
func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{networks: []map[string]any{
		{"_id": "n1", "name": "Default", "purpose": "corporate"},
		{"_id": "n10", "name": "ten", "purpose": "vlan-only", "enabled": true, "vlan_enabled": true, "vlan": 10},
	}}
	s := httptest.NewUnstartedServer(f)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	sum := sha256.Sum256(s.Certificate().Raw)
	f.url, f.fingerprint = s.URL, hex.EncodeToString(sum[:])
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-API-KEY") != testKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/proxy/network/api/s/default/")
	req := r.Method + " " + path
	f.mu.Lock()
	f.requests = append(f.requests, req)
	if r.Method != http.MethodGet {
		f.bodies = append(f.bodies, string(body))
	}
	f.mu.Unlock()

	switch req {
	case "GET rest/networkconf":
		f.mu.Lock()
		defer f.mu.Unlock()
		answer(w, f.networks)
	case "GET stat/device/02:00:00:00:00:01":
		f.mu.Lock()
		f.devGets++
		n := f.devGets
		f.mu.Unlock()
		if f.getDev != nil && f.getDev(n, w) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		answer(w, []any{map[string]any{
			"_id": testDevice, "mac": "02:00:00:00:00:01", "name": "lab switch", "adopted": true, "port_overrides": f.overrides,
		}})
	case "POST rest/networkconf":
		f.postNetwork(w, body)
	case "PUT rest/device/" + testDevice:
		f.putDevice(w, body)
	default:
		refuse(w, http.StatusNotFound, "api.err.NotFound")
	}
}

func (f *fake) postNetwork(w http.ResponseWriter, body []byte) {
	f.mu.Lock()
	f.posts++
	n := f.posts
	f.mu.Unlock()
	if f.post != nil && f.post(n, w) {
		return
	}
	var in map[string]any
	if json.Unmarshal(body, &in) != nil || len(in) != 5 {
		refuse(w, http.StatusBadRequest, "api.err.Invalid")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.networks {
		if fmt.Sprint(x["vlan"]) == fmt.Sprint(in["vlan"]) {
			refuse(w, http.StatusBadRequest, "api.err.VlanUsed")
			return
		}
	}
	f.nextID++
	in["_id"] = "created-" + strconv.Itoa(f.nextID)
	f.networks = append(f.networks, in)
	f.jobs = append(f.jobs, in["_id"].(string))
	answer(w, []any{in})
}

func (f *fake) putDevice(w http.ResponseWriter, body []byte) {
	f.mu.Lock()
	f.puts++
	f.mu.Unlock()
	if f.put != nil && f.put(w) {
		return
	}
	var in map[string]json.RawMessage
	var overrides []unifiapi.Override
	if json.Unmarshal(body, &in) != nil || len(in) != 1 || json.Unmarshal(in["port_overrides"], &overrides) != nil {
		refuse(w, http.StatusBadRequest, "api.err.Invalid") // only port_overrides
		return
	}
	f.mu.Lock()
	var known []string
	for _, n := range f.networks {
		known = append(known, n["_id"].(string))
	}
	for _, o := range overrides {
		if string(o["autoneg"]) == "false" && string(o["full_duplex"]) == "false" {
			f.mu.Unlock()
			refuse(w, http.StatusBadRequest, "api.err.InvalidInterfaceSpeedDuplex")
			return
		}
		delete(o, "tagged_networkconf_ids")
		if _, has := o["voice_networkconf_id"]; !has {
			o["voice_networkconf_id"] = json.RawMessage(`""`) // the controller adds it
		}
		var native string
		_ = json.Unmarshal(o["native_networkconf_id"], &native)
		if native != "" && !slices.Contains(known, native) {
			o["native_networkconf_id"] = json.RawMessage(`"n1"`)
		}
		var excluded []string
		if json.Unmarshal(o["excluded_networkconf_ids"], &excluded) == nil && excluded != nil {
			if native != "" && slices.Contains(excluded, native) {
				f.mu.Unlock()
				refuse(w, http.StatusBadRequest, "api.err.NativeNetworkExcluded")
				return
			}
			excluded = slices.DeleteFunc(excluded, func(id string) bool { return !slices.Contains(known, id) })
			b, _ := json.Marshal(excluded)
			o["excluded_networkconf_ids"] = b
		}
	}
	f.overrides = overrides
	f.mu.Unlock()
	if f.stored != nil {
		f.stored()
	}
	answer(w, []any{})
}

// runJobs does what the console does a little after a new network.
func (f *fake) runJobs() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.overrides {
		if string(o[fTagged]) == `"custom"` {
			var list []string
			_ = json.Unmarshal(o[fExcluded], &list)
			o[fExcluded] = raw(append(list, f.jobs...))
		}
	}
	f.jobs = nil
}

// override returns the stored override of a port as text, "" when there is none.
func (f *fake) override(port int32) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	byPort, _ := overridesByPort(f.overrides)
	if byPort[port] == nil {
		return ""
	}
	var b bytes.Buffer
	_ = json.NewEncoder(&b).Encode(byPort[port])
	return strings.TrimSpace(b.String())
}

// writes returns the requests that change something.
func (f *fake) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.requests), func(r string) bool { return strings.HasPrefix(r, "GET ") })
}

func (f *fake) setOverride(t *testing.T, s string) {
	t.Helper()
	o := over(t, s)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrides = append(f.overrides, o)
}
