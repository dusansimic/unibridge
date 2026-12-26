// SPDX-License-Identifier: BSD-2-Clause

package mikrotiktest

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type record = map[string]string

type errorReply struct {
	Detail  string `json:"detail,omitempty"`
	Error   int    `json:"error"`
	Message string `json:"message"`
}

func fail(status int, detail string) (int, any) {
	return status, errorReply{Detail: detail, Error: status, Message: http.StatusText(status)}
}

// ServeHTTP implements http.Handler.
func (d *Device) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body any) {
		if body == nil {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	user, pass, _ := r.BasicAuth()
	if user != d.Username || pass != d.Password {
		reply(http.StatusUnauthorized, errorReply{Error: 401, Message: "Unauthorized"})
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/rest/")
	// RouterOS does not decode "%2A" in an ID.
	if !ok || strings.Contains(strings.ToUpper(r.URL.EscapedPath()), "%2A") {
		reply(fail(400, "no such command prefix"))
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		reply(fail(400, err.Error()))
		return
	}
	var body map[string]string
	req := Request{Method: r.Method, Path: path}
	if len(raw) > 0 {
		if r.Header.Get("Content-Type") != "application/json" {
			reply(fail(415, ""))
			return
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			reply(fail(400, "invalid JSON: "+err.Error()))
			return
		}
		b, _ := json.Marshal(body) // sorted keys, so that tests can compare
		req.Body = string(b)
	}

	d.mu.Lock()
	if r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		d.writes = append(d.writes, strings.TrimSpace(req.Method+" "+req.Path+" "+req.Body))
	}
	hook := d.hook
	d.mu.Unlock()

	if hook != nil {
		if f := hook(req); f != nil {
			switch {
			case f.Drop:
				panic(http.ErrAbortHandler)
			case f.Ignore:
				reply(http.StatusOK, record{})
				return
			case f.Status != 0:
				reply(fail(f.Status, f.Detail))
				return
			}
		}
	}

	d.mu.Lock()
	status, out := d.serve(r.Method, path, r.URL.Query(), body)
	if rec, ok := out.(record); ok {
		out = maps.Clone(rec)
	}
	d.mu.Unlock()
	reply(status, out)
}

// serve does one request. The caller holds d.mu.
func (d *Device) serve(method, path string, query url.Values, body map[string]string) (int, any) {
	switch {
	case method == http.MethodGet && path == "system/resource":
		return 200, record{"version": d.version, "board-name": "CHR", "platform": "MikroTik"}
	case method == http.MethodPost && path == "interface/ethernet/monitor":
		return d.monitor(body)
	}

	menu, id := path, ""
	if i := strings.LastIndex(path, "/*"); i >= 0 {
		menu, id = path[:i], path[i+1:]
	}
	if !knownMenu(menu) {
		return fail(400, "no such command prefix")
	}
	switch method {
	case http.MethodGet:
		return d.get(menu, id, query)
	case http.MethodPut:
		if id != "" {
			return fail(400, "no such command")
		}
		return d.add(menu, body)
	case http.MethodPatch, http.MethodDelete:
		i, rec := d.find(menu, id)
		if rec == nil {
			for _, r := range d.list(menu) {
				if r[".id"] == id {
					return fail(400, "failure: cannot change a dynamic entry")
				}
			}
			return 404, errorReply{Error: 404, Message: "Not Found"}
		}
		if method == http.MethodPatch {
			return d.update(menu, rec, body)
		}
		return d.remove(menu, i)
	}
	return fail(400, "no such command")
}

func (d *Device) get(menu, id string, query url.Values) (int, any) {
	var props []string
	if p := query.Get(".proplist"); p != "" {
		props = strings.Split(p, ",")
	}
	out := []record{}
next:
	for _, r := range d.list(menu) {
		if id != "" && r[".id"] != id {
			continue
		}
		for k, v := range query {
			if k != ".proplist" && r[k] != v[0] {
				continue next
			}
		}
		if props != nil {
			sel := record{".id": r[".id"]}
			for _, p := range props {
				if v, ok := r[p]; ok {
					sel[p] = v
				}
			}
			r = sel
		}
		out = append(out, r)
	}
	if id == "" {
		return 200, out
	}
	if len(out) == 0 {
		return 404, errorReply{Error: 404, Message: "Not Found"}
	}
	return 200, out[0]
}

func (d *Device) monitor(body map[string]string) (int, any) {
	out := []record{}
	var props []string
	if p := body[".proplist"]; p != "" {
		props = strings.Split(p, ",")
	}
	for _, n := range split(body["numbers"]) {
		i := slices.IndexFunc(d.tables[menuEthernet], func(r record) bool { return r["name"] == n || r[".id"] == n })
		if i < 0 {
			return fail(400, "input does not match any value of numbers")
		}
		e := d.tables[menuEthernet][i]
		all := record{"name": e["name"], "status": "no-link", "supported": e["_supported"]}
		if d.running(e) {
			all["status"] = "link-ok"
			if e["_rate"] != "" {
				all["rate"], all["full-duplex"] = e["_rate"], e["_full-duplex"]
			}
		}
		if props != nil {
			maps.DeleteFunc(all, func(k, _ string) bool { return !slices.Contains(props, k) })
		}
		out = append(out, all)
	}
	return 200, out
}

func (d *Device) running(r record) bool { return r["disabled"] != "true" && r["_down"] != "true" }

func parseIDs(list string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(list, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		if !isRange {
			hi = lo
		}
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, err
		}
		b, err := strconv.Atoi(hi)
		if err != nil {
			return nil, err
		}
		if a < 1 || b > 4094 || a > b {
			return nil, strconv.ErrRange
		}
		for v := a; v <= b; v++ {
			out = append(out, v)
		}
	}
	return out, nil
}
