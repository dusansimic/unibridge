// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
)

// Forms returns the forms that a secret value can have in an error text: as it is, quoted (one or two times), in JSON or
// as a part of a URL. An empty value has none.
func Forms(v string) []string {
	if v == "" {
		return nil
	}
	quote := func(s string) string { q := strconv.Quote(s); return q[1 : len(q)-1] }
	js := v
	if b, err := json.Marshal(v); err == nil {
		js = string(b[1 : len(b)-1])
	}
	out := []string{v, quote(v), quote(quote(v)), js, quote(js), url.QueryEscape(v), url.PathEscape(v)}
	slices.Sort(out)
	return slices.Compact(out)
}
