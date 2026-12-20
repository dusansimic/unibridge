// SPDX-License-Identifier: BSD-2-Clause

package serve_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dusansimic/unibridge/internal/driver/serve"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

type nopTarget struct{}

func (nopTarget) Describe(context.Context) (*modelv1.TargetInfo, error) {
	return &modelv1.TargetInfo{Name: "n"}, nil
}
func (nopTarget) Health(context.Context) error { return nil }
func (nopTarget) Close() error                 { return nil }

func TestAuthHeaderForms(t *testing.T) {
	srv := httptest.NewServer(serve.NewHandler(nopTarget{}, "tok"))
	defer srv.Close()
	for header, want := range map[string]int{
		"":               http.StatusUnauthorized,
		"tok":            http.StatusUnauthorized, // no scheme
		"Bearer":         http.StatusUnauthorized,
		"Bearer wrong":   http.StatusUnauthorized,
		"Basic tok":      http.StatusUnauthorized,
		"Bearer tok":     http.StatusOK,
		"bearer tok":     http.StatusUnauthorized,
		"Bearer tok tok": http.StatusUnauthorized,
	} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost,
			srv.URL+"/unibridge.driver.v1.TargetService/Health", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("Authorization %q: status %d, want %d", header, resp.StatusCode, want)
		}
	}
}

func TestNoTokenMeansNoAuth(t *testing.T) {
	srv := httptest.NewServer(serve.NewHandler(nopTarget{}, ""))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost,
		srv.URL+"/unibridge.driver.v1.TargetService/Health", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
