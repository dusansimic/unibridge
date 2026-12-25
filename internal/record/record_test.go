// SPDX-License-Identifier: BSD-2-Clause

package record

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	sent = `{"mac":"9a:bc:5d:e7:31:0c","x_authkey":"0123456789abcdef0123456789abcdef","cfgversion":"0"}`
	push = `{"_type":"setparam","cfgversion":"1111222233334444","mgmt_cfg":"authkey=fedcba9876543210fedcba9876543210",
		"system_cfg":"users.1.password=$1$abc$defghijkl\nswitch.port.3.pvid=20","blocked_sta":"a4:83:e7:00:11:22","new_field":"hunter2"}`
)

func trip(status int, reply string) RoundTrip {
	return RoundTrip{Sent: []byte(sent), Status: status, BodyBytes: len(reply), Reply: []byte(reply)}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestRecordedFilesHaveNoSecret(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0)) // the modes must not depend on the umask
	dir := filepath.Join(t.TempDir(), "new", "record")
	r := Open(dir, quiet()).Unit("lab-1")
	r.Record(trip(404, ""))
	r.Record(trip(200, push))
	r.Record(trip(200, ""))
	r.Record(RoundTrip{Sent: []byte(sent), Status: 200, BodyBytes: 7})
	r.Record(trip(400, "secret text"))
	r.Record(trip(200, `{"_type":"../../x"}`))
	r.Record(trip(0, ""))
	r.Record(trip(200, `{"_type":"setdefault"} hunter2`)) // the session does not accept it
	r.Close()
	r.Record(trip(404, "")) // after Close: ignored
	r.Close()

	unit := filepath.Join(dir, "lab-1")
	want := []string{"0001-http-404.json", "0002-setparam.json", "0003-empty.json", "0004-undecodable.json", "0005-http-400.json", "0006-other.json", "0007-no-answer.json", "0008-undecodable.json"}
	if got := names(t, unit); !slices.Equal(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	for _, d := range []string{dir, unit} {
		if st, err := os.Stat(d); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, st.Mode(), err)
		}
	}
	for _, name := range append(want, "../"+saltFile) {
		path := filepath.Join(unit, name)
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", name, st.Mode())
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"0123456789abcdef", "fedcba", "$1$", "hunter2", "a4:83", "9a:bc", "secret text"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s has %q:\n%s", name, secret, b)
			}
		}
	}
	b, _ := os.ReadFile(filepath.Join(unit, want[1]))
	for _, keep := range []string{`"status": 200`, `switch.port.3.pvid=20`, `"cfgversion": "1111222233334444"`} {
		if !strings.Contains(string(b), keep) {
			t.Errorf("no %q in\n%s", keep, b)
		}
	}
}

// A restart of unibridge continues the numbers and keeps the pseudonyms.
func TestRestartContinues(t *testing.T) {
	dir := t.TempDir()
	for range 2 {
		r := Open(dir, quiet()).Unit("lab-1")
		r.Record(trip(404, ""))
		r.Close()
	}
	unit := filepath.Join(dir, "lab-1")
	if got := names(t, unit); !slices.Equal(got, []string{"0001-http-404.json", "0002-http-404.json"}) {
		t.Fatalf("files %v", got)
	}
	a, _ := os.ReadFile(filepath.Join(unit, "0001-http-404.json"))
	b, _ := os.ReadFile(filepath.Join(unit, "0002-http-404.json"))
	const mark = " \"restart\": true,\n"
	if strings.Contains(string(a), mark) || !strings.Contains(string(b), mark) {
		t.Errorf("only the first file of the second process must have the restart mark:\n%s\n%s", a, b)
	}
	if string(a) != strings.Replace(string(b), mark, "", 1) {
		t.Fatalf("the pseudonyms changed:\n%s\n%s", a, b)
	}
}

// The directory cannot be made at first. The recorder tries again, and the missing number shows the loss.
func TestUnwritableDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(path, nil, 0o600); err != nil { // a file, so that root cannot write into it too
		t.Fatal(err)
	}
	var log bytes.Buffer
	r := Open(path, slog.New(slog.NewTextHandler(&log, nil))).Unit("lab-1")
	r.Record(trip(404, ""))
	r.Record(trip(404, ""))
	deadline := time.Now().Add(10 * time.Second)
	for len(r.queue) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // the last one can still be in work
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r.Record(trip(404, ""))
	r.Close()
	if got := names(t, filepath.Join(path, "lab-1")); !slices.Equal(got, []string{"0003-http-404.json"}) {
		t.Fatalf("files %v", got)
	}
	if n := strings.Count(log.String(), "round trip not recorded"); n != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", n, log.String())
	}
}

func TestFailedWriteLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(filepath.Join(dir, "missing", "x"), []byte("x")); err == nil {
		t.Fatal("want an error")
	}
	if err := os.Mkdir(filepath.Join(dir, "taken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(dir, "taken"), []byte("x")); err == nil {
		t.Fatal("want an error")
	}
	if got := names(t, dir); !slices.Equal(got, []string{"taken"}) {
		t.Fatalf("a failed write left a file: %v", got)
	}
}

type blockedLog struct{ release chan struct{} }

func (l blockedLog) Write(p []byte) (int, error) {
	<-l.release
	return len(p), nil
}

// The caller is the inform loop: it must not wait for a disk that hangs, also when the log hangs with it.
func TestRecordNeverWaits(t *testing.T) {
	log := blockedLog{make(chan struct{})}
	d := Open(t.TempDir(), slog.New(slog.NewTextHandler(log, nil)))
	d.mu.Lock() // the writer goroutine hangs in prepare
	r := d.Unit("lab-1")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 3 * queueLen {
			r.Record(trip(404, ""))
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Record waits for the disk or the log")
	}
	start := time.Now()
	r.Close()
	if d := time.Since(start); d > closeTimeout+5*time.Second {
		t.Fatalf("Close waits for the disk or the log: %v", d)
	}
	close(log.release)
	d.mu.Unlock()
	<-r.done
}

func TestMaxFiles(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "lab-1")
	if err := os.Mkdir(unit, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unit, fmt.Sprintf("%04d-noop.json", MaxFiles-1)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := Open(dir, quiet()).Unit("lab-1")
	for range 3 {
		r.Record(trip(404, ""))
	}
	r.Close()
	if got := names(t, unit); len(got) != 2 {
		t.Fatalf("files %v", got)
	}
}

func TestPanicIsNotFatal(t *testing.T) {
	r := Open(t.TempDir(), quiet()).Unit("lab-1")
	if err := r.write(job{1, RoundTrip{Sent: []byte("no json")}}); err == nil {
		t.Fatal("want an error for a payload that is not JSON")
	}
	r.red, r.base = nil, 0
	r.d = nil // prepare panics
	if err := r.write(job{2, trip(404, "")}); err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("got %v", err)
	}
}
