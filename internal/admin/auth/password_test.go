// SPDX-License-Identifier: BSD-2-Clause

package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected format: %s", h)
	}
	if ok, err := Verify("correct horse", h); err != nil || !ok {
		t.Fatalf("verify good password: %v %v", ok, err)
	}
	if ok, err := Verify("wrong", h); err != nil || ok {
		t.Fatalf("verify bad password: %v %v", ok, err)
	}
	h2, _ := Hash("correct horse")
	if h == h2 {
		t.Fatal("salt must make hashes differ")
	}
}

func TestVerifyInvalid(t *testing.T) {
	for _, enc := range []string{"", "plain", "$argon2i$v=19$m=1,t=1,p=1$AAAA$AAAA", "$argon2id$v=19$m=x$AAAA$AAAA", "$argon2id$v=19$m=65536,t=3,p=2$!!$AAAA"} {
		if _, err := Verify("x", enc); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("Verify(%q): want ErrInvalidHash, got %v", enc, err)
		}
	}
}
