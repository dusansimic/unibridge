// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestText(t *testing.T) {
	const key = "00112233445566778899aabbccddeeff"
	for in, want := range map[string]string{
		// Texts without a secret stay.
		"collect ports: context deadline exceeded":                        "",
		"remote health: unauthenticated: missing or wrong bearer token":   "",
		"environment variable OFFICE_SW_PASS is not set":                  "",
		"a TCP listener needs --token-env with a non-empty token":         "",
		"tplink-ess: username and password are required":                  "",
		"open /etc/unibridge/tls.key: no such file or directory":          "",
		"open /run/secrets/db_password: permission denied":                "",
		"config: read secrets.yaml: open secrets.yaml: permission denied": "",
		"open driver-token.crt: no such file or directory":                "",
		"open ./my_token: permission denied":                              "",
		"config: read my_secret: open my_secret: permission denied":       "",
		"serve: listen token.sock: bind: address already in use":          "",
		"--option needs the form NAME=VALUE":                              "",
		"cannot read the password from the input: is a directory":         "",
		"system_cfg key not handled: unifi.key":                           "",
		"duplicate key: lab":                                              "",
		`Post "http://10.0.0.1:8080/inform": dial tcp 10.0.0.1:8080`:      "",
		"config push received, cfgversion c06ea87b62d84bc2":               "",
		"switch.port.1.pvid=10\nntpclient.1.server=pool.ntp.org":          "",
		"password=":        "",
		`{"password":""}`:  "",
		"tests bypass: 12": "",

		"authkey=" + key + "\ncfgversion=ab12":                             "authkey=[redacted]\ncfgversion=ab12",
		"switch.wevent.key=S3\nunifi.key = S3 S3\nmtu=1":                   "switch.wevent.key=[redacted]\nunifi.key = [redacted]\nmtu=1",
		"sshd.auth.key.1.value=ssh-rsa S3":                                 "sshd.auth.key.1.value=[redacted]",
		"the key " + key + " is wrong":                                     "the key [redacted] is wrong",
		"password: S3 with, spaces; next=1\nkept":                          "password: [redacted]\nkept",
		"login failed /password: S3":                                       "login failed /password: [redacted]",
		"password: permission denied S3":                                   "password: [redacted]",
		`open "server.key": no such file or directory`:                     "",
		"token: open S3 or permission denied":                              "token: [redacted]",
		"wrong username/password: S3":                                      "wrong username/password: [redacted]",
		"failed to open password: S3":                                      "failed to open password: [redacted]",
		"https://10.0.0.1:8443/token: S3":                                  "https://10.0.0.1:8443/token: [redacted]",
		"http://10.0.0.1/token: S3":                                        "http://10.0.0.1/token: [redacted]",
		"http://10.0.0.1/token:S3":                                         "http://10.0.0.1/token:[redacted]",
		"token.value: S3":                                                  "token.value: [redacted]",
		"read password: S3":                                                "read password: [redacted]",
		"x-api-key: S3":                                                    "x-api-key: [redacted]",
		"pwd=S3":                                                           "pwd=[redacted]",
		"OFFICE_SW_PASS=S3":                                                "OFFICE_SW_PASS=[redacted]",
		`token = "S3 \" S3", next=1`:                                       `token = "[redacted]", next=1`,
		`token='S3 S3' next=1`:                                             `token='[redacted]' next=1`,
		`{"password":"S3\\","n":1}`:                                        `{"password":"[redacted]","n":1}`,
		`{"x_authkey" : "S3","n":1}`:                                       `{"x_authkey" : "[redacted]","n":1}`,
		"{\"key\"\n:\n\"S3\",\"n\":1}":                                     "{\"key\"\n:\n\"[redacted]\",\"n\":1}",
		`{"password":"S3 cut`:                                              `{"password":"[redacted]`,
		`{"tokens":["S3","S3"],"n":1}`:                                     `{"tokens":[redacted]`,
		`{"cookies":{"a":"S3"}}`:                                           `{"cookies":[redacted]`,
		`{"token":12345678,"n":1}`:                                         `{"token":[redacted]`,
		"Set-Cookie: TOKEN=S3; Path=/":                                     "Set-Cookie: [redacted]",
		"Authorization: Basic S3==":                                        "Authorization: [redacted]",
		`refused "Bearer S3": 401`:                                         `refused "Bearer [redacted]": 401`,
		"jwt eyJhbGciOiJub25lIn0.eyJTMyI6MX0.S3 end":                       "jwt [redacted] end",
		"POST http://admin:S3@10.0.0.1:8080/inform: EOF":                   "POST http://[redacted]@10.0.0.1:8080/inform: EOF",
		"POST http://admin:p@S3/x@10.0.0.1/inform: EOF":                    "POST http://[redacted]@10.0.0.1/inform: EOF",
		"hash $argon2id$v=19$m=65536$S3 end":                               "hash [redacted] end",
		"users.1.hash $6$S3$S3 end":                                        "users.1.hash [redacted] end",
		"a -----BEGIN RSA PRIVATE KEY-----\nS3\nS3 no end":                 "a [redacted]",
		"-----BEGIN PRIVATE KEY-----\nS3\n-----END PRIVATE KEY-----\nkept": "[redacted]\nkept",
		"password=[redacted] S3":                                           "password=[redacted]",
	} {
		if want == "" {
			want = in
		}
		if got := Text(in); got != want {
			t.Errorf("Text(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// A secret in JSON must be masked at every depth of quoting, and the text around it must stay.
func TestTextQuoted(t *testing.T) {
	for _, secret := range []string{"S3", `S3"S3`, `S3\`, `\"S3\\"`, `S3',"S3`, "S3\nS3", `S3\n"`} {
		b, err := json.Marshal(map[string]any{"a": "kept-1", "password": secret, "z": "kept-2"})
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for depth := range 4 {
			got := Text("controller answered 400: " + s)
			if strings.Contains(got, "S3") || !strings.Contains(got, "kept-1") || !strings.Contains(got, "kept-2") {
				t.Errorf("depth %d, secret %q: %s", depth, secret, got)
			}
			if inner := strings.TrimPrefix(got, "controller answered 400: "); depth > 0 {
				if _, err := strconv.Unquote(inner); err != nil {
					t.Errorf("depth %d, secret %q: broken quoting: %s", depth, secret, got)
				}
			}
			s = strconv.Quote(s)
		}
	}
}

func FuzzText(f *testing.F) {
	f.Add(`{"password":"x"}`)
	f.Add("token=\\\\\"x")
	f.Fuzz(func(_ *testing.T, s string) { Text(s) })
}
