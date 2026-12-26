// SPDX-License-Identifier: BSD-2-Clause

// Package record writes the inform round trips of a unit as redacted files, for the replay tests.
// It never blocks the caller and never returns an error to it: a round trip that cannot be written is lost,
// and its number is missing in the directory. A loss at the end of a run is not visible: the next run continues after
// the last file.
package record

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/dusansimic/unibridge/internal/redact"
)

const (
	// MaxFiles is the number of the last file of a unit. An inform every 10 s gives about one day. All numbers have
	// 4 digits, so the order of the names is the order of the round trips.
	MaxFiles = 9999

	queueLen     = 64
	closeTimeout = 2 * time.Second
	saltFile     = ".salt"
	saltLen      = 32
)

// RoundTrip is one inform and its answer, not redacted.
type RoundTrip struct {
	Sent       []byte // the inform payload, JSON
	Status     int    // HTTP status of the answer; 0 when there was no complete answer
	Redirected bool   // the answer came after an HTTP redirect
	CfgWaiting bool   // a config push was not applied yet when the answer came
	BodyBytes  int    // length of the answer as it was received
	Reply      []byte // the decrypted reply, JSON; nil when there is none
}

// File is the content of one recorded file.
type File struct {
	// Status is 0 when there was no complete answer. That matters: it ends a row of HTTP 400 answers, and only a row
	// of them is a forget. An HTTP 400 after a redirect is never a part of the row.
	Status     int  `json:"status"`
	Redirected bool `json:"redirected,omitempty"`
	// Restart is true for the first inform after a restart of unibridge. It ends a row of HTTP 400 answers too.
	Restart bool `json:"restart,omitempty"`
	// CfgWaiting is true when a config push was not applied yet at the time of the answer, for example because its plan was
	// held. The cfgversion in Sent does not always show that: a reply with only mgmt_cfg can set the same version.
	CfgWaiting bool `json:"cfg_waiting,omitempty"`
	// BodyBytes is the length of an answer that has no Reply. The answer itself is not saved.
	BodyBytes int            `json:"body_bytes,omitempty"`
	Sent      map[string]any `json:"sent"`
	Reply     map[string]any `json:"reply,omitempty"`
}

// FileName matches the name of a recorded file. The first group is its number.
var FileName = regexp.MustCompile(`^(\d{4})-[a-z][a-z0-9-]*\.json$`)

var typeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// Dir is a record directory. Each unit has a subdirectory in it.
type Dir struct {
	path string
	log  *slog.Logger

	mu  sync.Mutex
	red *redact.Fixture // nil until the salt is read
}

// Open returns the record directory at path. It does no I/O.
func Open(path string, log *slog.Logger) *Dir { return &Dir{path: path, log: log} }

// redactor reads the salt, or makes it. With the same salt, a restart of unibridge does not change the pseudonyms.
func (d *Dir) redactor() (*redact.Fixture, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.red != nil {
		return d.red, nil
	}
	path := filepath.Join(d.path, saltFile)
	salt, err := os.ReadFile(path) //nolint:gosec // the path comes from the config
	if errors.Is(err, fs.ErrNotExist) {
		salt = make([]byte, saltLen)
		_, _ = rand.Read(salt) // never fails
		err = writeFile(path, salt)
	}
	if err != nil {
		return nil, err
	}
	if len(salt) != saltLen {
		return nil, fmt.Errorf("%s does not have %d bytes", path, saltLen)
	}
	d.red = redact.NewFixture(salt)
	return d.red, nil
}

// Unit returns the recorder of one unit. name is the name of its subdirectory. The log lines get the attributes attrs.
func (d *Dir) Unit(name string, attrs ...any) *Recorder {
	return &Recorder{
		d: d, dir: filepath.Join(d.path, name), log: d.log.With(attrs...).With("record", name),
		queue: make(chan job, queueLen), quit: make(chan struct{}), done: make(chan struct{}),
	}
}

type job struct {
	n int // 1 for the first round trip of this process
	t RoundTrip
}

// Recorder writes the round trips of one unit in its own goroutine.
type Recorder struct {
	d     *Dir
	dir   string
	log   *slog.Logger
	queue chan job
	quit  chan struct{}
	done  chan struct{}

	mu     sync.Mutex
	n      int
	lost   int // round trips that the queue had no place for, not logged yet
	closed bool

	// Only the writer goroutine uses these.
	red    *redact.Fixture // nil until the directory is ready
	base   int             // number of the last file of an earlier process
	failed bool            // the last round trip was not written
	full   bool
}

// Record queues a round trip. It never waits: when the queue is full, the round trip is lost. The writer logs that,
// because the log can hang together with the disk.
func (r *Recorder) Record(t RoundTrip) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if r.n == 0 {
		go r.run()
	}
	r.n++
	select {
	case r.queue <- job{r.n, t}:
	default:
		r.lost++
	}
}

// Close writes the queued round trips and stops the recorder. It gives up after a short time, so a disk that
// hangs cannot stop the shutdown.
func (r *Recorder) Close() {
	r.mu.Lock()
	started, closed := r.n > 0, r.closed
	r.closed = true
	r.mu.Unlock()
	if !started || closed {
		return
	}
	close(r.quit)
	select {
	case <-r.done:
	case <-time.After(closeTimeout):
		// The log can hang together with the disk, so do not wait long for it.
		logged := make(chan struct{})
		go func() {
			defer close(logged)
			r.log.Warn("the last round trips are not recorded: the disk is too slow")
		}()
		select {
		case <-logged:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *Recorder) run() {
	defer close(r.done)
	for {
		select {
		case j := <-r.queue:
			r.handle(j)
			continue
		default:
		}
		select {
		case j := <-r.queue:
			r.handle(j)
		case <-r.quit:
			if len(r.queue) == 0 {
				return
			}
		}
	}
}

// handle writes one round trip. Only the first failure in a row is logged.
func (r *Recorder) handle(j job) {
	r.mu.Lock()
	lost := r.lost
	r.lost = 0
	r.mu.Unlock()
	if lost > 0 {
		r.log.Warn("round trips not recorded: the disk is too slow", "count", lost)
	}
	if r.full {
		return
	}
	err := r.write(j)
	if err != nil && !r.failed {
		r.log.Warn("round trip not recorded, will try the next one", "error", err)
	} else if err == nil && r.failed {
		r.log.Info("recording again")
	}
	r.failed = err != nil
}

func (r *Recorder) write(j job) (err error) {
	defer func() {
		// The value of the panic is not logged: it can hold a part of the payload.
		if p := recover(); p != nil {
			err = fmt.Errorf("panic (%T) in the redaction", p)
		}
	}()
	if err := r.prepare(); err != nil {
		return err
	}
	seq := r.base + j.n
	if seq > MaxFiles {
		r.full = true
		r.log.Warn("recording stopped: the directory has the maximum number of files", "files", MaxFiles)
		return nil
	}
	kind, data, err := encode(r.red, j.t, j.n == 1 && r.base > 0)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(r.dir, fmt.Sprintf("%04d-%s.json", seq, kind)), data)
}

// prepare makes the directory and finds the last file of an earlier process.
func (r *Recorder) prepare() error {
	if r.red != nil {
		return nil
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	red, err := r.d.redactor()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if m := FileName.FindStringSubmatch(e.Name()); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				r.base = max(r.base, n)
			}
		}
	}
	r.red = red
	return nil
}

// encode redacts a round trip and returns the kind for the file name and the content.
func encode(red *redact.Fixture, t RoundTrip, restart bool) (kind string, data []byte, err error) {
	f := File{Status: t.Status, Redirected: t.Redirected, Restart: restart, CfgWaiting: t.CfgWaiting}
	sent, err := object(t.Sent)
	if err != nil {
		return "", nil, errors.New("the sent payload is not a JSON object")
	}
	f.Sent = red.Map(sent)
	reply, err := object(t.Reply)
	switch {
	case t.Status == 0:
		kind = "no-answer"
	case t.Status != 200:
		kind, f.BodyBytes = "http-"+strconv.Itoa(t.Status), t.BodyBytes
	case t.BodyBytes == 0:
		kind = "empty"
	case err != nil:
		kind, f.BodyBytes = "undecodable", t.BodyBytes
	default:
		f.Reply = red.Map(reply)
		if kind, _ = f.Reply["_type"].(string); !typeName.MatchString(kind) {
			kind = "other"
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(f); err != nil {
		return "", nil, errors.New("the redacted round trip is not encodable")
	}
	return kind, b.Bytes(), nil
}

// object decodes a JSON object and keeps its numbers as they are.
func object(b []byte) (map[string]any, error) {
	if !json.Valid(b) { // the decoder does not look at the data after the object
		return nil, errors.New("not valid JSON")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("not an object")
	}
	return m, nil
}

// writeFile writes a file that only the owner can read. The file is complete or it does not exist.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
