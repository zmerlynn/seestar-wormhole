package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/copier"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/plan"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/state"
)

// readTimeout is the error go-smb2 gives every call once a packet read
// on its connection times out, as on the slow link of 12-09.
var readTimeout = &protocol.TransportError{Err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ETIMEDOUT)}}

// refused is a server's refusal of the guest sign-in.
var refused = &net.OpError{Op: "dial", Net: "tcp", Err: &protocol.ResponseError{Code: 0xC000006D}} // STATUS_LOGON_FAILURE

// fiveFiles are a pass's files, each four bytes.
func fiveFiles() fstest.MapFS {
	files := fstest.MapFS{}
	for _, n := range "abcde" {
		files[fmt.Sprintf("MyWorks/%c.fit", n)] = file(strings.Repeat(string(n), 4))
	}
	return files
}

// dials returns a Dial over files whose session number n, from 1, has
// faults(n), and fails with dialErr(n) if that is set. It counts the
// dials and whether each was a reconnect.
type dials struct {
	files   fstest.MapFS
	faults  func(n int) map[string]remote.Fault
	dialErr func(n int) error

	mu    sync.Mutex
	again []bool
}

func (d *dials) dial(ctx context.Context, _ string) (remote.Session, error) {
	d.mu.Lock()
	d.again = append(d.again, Reconnecting(ctx))
	n := len(d.again)
	d.mu.Unlock()
	if d.dialErr != nil {
		if err := d.dialErr(n); err != nil {
			return nil, err
		}
	}
	f := remote.NewFake(d.files)
	if d.faults != nil {
		f.Faults = d.faults(n)
	}
	return f, nil
}

func (d *dials) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.again)
}

// first is faults on the first session only.
func first(faults map[string]remote.Fault) func(int) map[string]remote.Fault {
	return func(n int) map[string]remote.Fault {
		if n == 1 {
			return faults
		}
		return nil
	}
}

// logBuffer is a text log, safe for the workers' concurrent records.
func logBuffer() (*slog.Logger, func() string) {
	var mu sync.Mutex
	var b bytes.Buffer
	log := slog.New(slog.NewTextHandler(lockedWriter{&mu, &b}, nil))
	return log, func() string {
		mu.Lock()
		defer mu.Unlock()
		return b.String()
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// checkCopied checks that every one of files is in the destination with
// its content and recorded, and that no temporary file is left.
func checkCopied(t *testing.T, o SyncOptions, files fstest.MapFS, paths ...string) {
	t.Helper()
	records, err := state.Load(o.StateDir, o.Dest, discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		got, err := os.ReadFile(filepath.Join(o.Dest, filepath.FromSlash(p)))
		if err != nil || string(got) != string(files[p].Data) {
			t.Errorf("%s: got %q, %v; want %q", p, got, err, files[p].Data)
		}
		if _, ok := records[p]; !ok {
			t.Errorf("%s is not recorded", p)
		}
	}
	checkNoTemp(t, o.Dest)
}

func checkNoTemp(t *testing.T, dest string) {
	t.Helper()
	filepath.WalkDir(dest, func(p string, de fs.DirEntry, err error) error {
		if err == nil && plan.IsTempName(de.Name()) {
			t.Errorf("temporary file left: %s", p)
		}
		return nil
	})
}

// A read that times out on file 3 of 5 ends that session: the pass logs
// one reconnect, dials again the way it dialed first, and copies files 3
// to 5 over the new session, file 3 from its start, with no failures.
func TestReconnectMidPass(t *testing.T) {
	files := fiveFiles()
	d := &dials{files: files, faults: first(map[string]remote.Fault{"MyWorks/c.fit": {After: 2, ReadErr: readTimeout}})}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 1
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	if err := RunSync(t.Context(), o, log); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if got := fmt.Sprint(d.again); got != "[false true]" {
		t.Errorf("dials, reconnecting or not: got %s, want [false true]", got)
	}
	if sum.Copied != 5 || len(sum.Failed) != 0 || sum.Err != nil {
		t.Errorf("summary: got %+v, want 5 copied and nothing failed", sum)
	}
	checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
	out := logs()
	want := `level=WARN msg="connection lost; reconnecting" path=MyWorks/c.fit bytes=2 size=4 reconnect=1 error=` + strconv.Quote("download: stopped after 2 of 4 bytes: "+readTimeout.Error())
	if !strings.Contains(out, want) || strings.Count(out, "connection lost") != 1 {
		t.Errorf("log: want one line\n%s\ngot\n%s", want, out)
	}
	if strings.Contains(out, "file failed") || !strings.Contains(out, `msg="pass done" copied=5 `) {
		t.Errorf("log: want no failed file and a pass done line, got\n%s", out)
	}
}

// Workers in flight when the session is lost all go on over one new
// session: one reconnect, not one per worker.
func TestReconnectOnceForAllWorkers(t *testing.T) {
	files := fiveFiles()
	// a and b stall until the session closes; c times out.
	d := &dials{files: files, faults: first(map[string]remote.Fault{
		"MyWorks/a.fit": {After: 1, Stall: func() {}},
		"MyWorks/b.fit": {After: 1, Stall: func() {}},
		"MyWorks/c.fit": {After: 1, ReadErr: readTimeout},
	})}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 3
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	if err := RunSync(t.Context(), o, log); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if n := d.count(); n != 2 {
		t.Errorf("got %d dials, want 2", n)
	}
	if sum.Copied != 5 || len(sum.Failed) != 0 || sum.Err != nil {
		t.Errorf("summary: got %+v, want 5 copied and nothing failed", sum)
	}
	if n := strings.Count(logs(), "connection lost"); n != 1 {
		t.Errorf("got %d reconnect lines, want 1:\n%s", n, logs())
	}
	checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
}

// A session lost when the server refuses another ends the pass at once with
// that error; the files copied before stay copied, and the file cut off is
// neither in place nor left as a temporary file.
func TestReconnectRefused(t *testing.T) {
	files := fiveFiles()
	d := &dials{
		files:  files,
		faults: first(map[string]remote.Fault{"MyWorks/c.fit": {After: 3, ReadErr: readTimeout}}),
		dialErr: func(n int) error {
			if n > 1 {
				return refused
			}
			return nil
		},
	}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 1
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	err := RunSync(t.Context(), o, log)
	if want := "reconnect to device:445: " + refused.Error(); err == nil || err.Error() != want {
		t.Fatalf("RunSync: got %v, want %q", err, want)
	}
	if n := d.count(); n != 2 {
		t.Errorf("got %d dials, want 2", n)
	}
	if sum.Copied != 2 || len(sum.Failed) != 0 || sum.Err == nil {
		t.Errorf("summary: got %+v, want 2 copied, none failed and the error", sum)
	}
	checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit")
	for _, p := range []string{"MyWorks/c.fit", "MyWorks/d.fit"} {
		if _, err := os.Lstat(filepath.Join(o.Dest, filepath.FromSlash(p))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: got %v, want it absent", p, err)
		}
	}
	if out := logs(); !strings.Contains(out, `level=ERROR msg="pass failed" source=copy op=pass phase=connect reason=operation_failed copied=2 replaced=0 adopted=0 waiting=0 failed=0 unfinished=3 skipped=0 `) {
		t.Errorf("log: want a pass failed line in phase connect with 2 copied and 3 unfinished, got\n%s", out)
	}
}

// bubbleFiles are fiveFiles for a synctest bubble, whose clock starts in
// 2000, before oldMTime.
func bubbleFiles() fstest.MapFS {
	files := fiveFiles()
	for _, f := range files {
		f.ModTime = time.Now().Add(-time.Hour)
	}
	return files
}

// outageDial is a Dial whose session loses c.fit once, after which dials
// fail with EOF, as the proxy's do while its own session is down, until
// back says otherwise. It keeps each redial's time since the first dial,
// and counts the sessions not closed.
type outageDial struct {
	dials
	back  func(redial int, since time.Duration) bool
	start time.Time
	at    []time.Duration
	open  int
}

func newOutage(files fstest.MapFS, back func(int, time.Duration) bool) *outageDial {
	return &outageDial{back: back, start: time.Now(), dials: dials{files: files,
		faults: first(map[string]remote.Fault{"MyWorks/c.fit": {After: 2, ReadErr: readTimeout}})}}
}

func (o *outageDial) dial(ctx context.Context, endpoint string) (remote.Session, error) {
	if o.count() > 0 {
		o.at = append(o.at, time.Since(o.start))
		if !o.back(len(o.at), time.Since(o.start)) {
			o.mu.Lock()
			o.again = append(o.again, Reconnecting(ctx))
			o.mu.Unlock()
			return nil, &protocol.TransportError{Err: io.EOF}
		}
	}
	s, err := o.dials.dial(ctx, endpoint)
	if err == nil {
		o.open++
		s = remote.OnClose(s, func() { o.open-- })
	}
	return s, err
}

// A redial that fails is tried again, after waits that double, until one
// works; the pass then copies everything. The outage is logged at its first
// failed try and at its end, and is in elapsed but not in transfer.
func TestReconnectRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := bubbleFiles()
		d := newOutage(files, func(n int, _ time.Duration) bool { return n == 8 })
		o := syncOptions(t, files, nil)
		o.Workers = 1
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			s, err := d.dial(ctx, endpoint)
			if err != nil {
				return nil, err
			}
			return slowOpen{s}, nil
		}
		var sum Summary
		o.Hooks.PassDone = func(s Summary) { sum = s }
		log, logs := logBuffer()
		if err := RunSync(t.Context(), o, log); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		// Three opens of a second each come before the loss.
		if got, want := fmt.Sprint(d.at), "[3s 4s 6s 10s 18s 34s 1m4s 1m34s]"; got != want {
			t.Errorf("redials at %s, want %s", got, want)
		}
		if sum.Copied != 5 || len(sum.Failed) != 0 || sum.Err != nil || sum.Stalls != 1 || sum.Reconnects != 1 {
			t.Errorf("summary: got %+v, want 5 copied over 1 stall and 1 reconnect", sum)
		}
		if sum.Transfer != 6*time.Second || sum.Elapsed != 97*time.Second {
			t.Errorf("transfer %v and elapsed %v, want 6s and 1m37s", sum.Transfer, sum.Elapsed)
		}
		checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
		out := logs()
		for _, want := range []string{
			`level=WARN msg="reconnect failed; trying again" reconnect=1 tries=1 elapsed=0s wait=1s error="reconnect to device:445: connection error: EOF"` + "\n",
			`level=INFO msg=reconnected reconnect=1 tries=8 elapsed=1m31s` + "\n",
			`msg="connection lost; reconnecting"`,
		} {
			if strings.Count(out, want) != 1 {
				t.Errorf("log: want one line\n%s\ngot\n%s", want, out)
			}
		}
		if n := strings.Count(out, "reconnect failed"); n != 1 {
			t.Errorf("got %d failed reconnect lines, want 1", n)
		}
		if d.open != 0 {
			t.Errorf("%d sessions left open", d.open)
		}
	})
}

// An outage of hours ends in success, with a try at least every 30
// seconds and a line about every 5 minutes.
func TestReconnectAfterHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := bubbleFiles()
		d := newOutage(files, func(_ int, since time.Duration) bool { return since >= 10*time.Hour })
		o := syncOptions(t, files, nil)
		o.Dial, o.Workers = d.dial, 1
		log, logs := logBuffer()
		if err := RunSync(t.Context(), o, log); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		for i := 1; i < len(d.at); i++ {
			if gap := d.at[i] - d.at[i-1]; gap < time.Second || gap > 30*time.Second {
				t.Fatalf("waited %v after try %d, want 1s to 30s", gap, i)
			}
		}
		// One at the start, and at most one in each of 120 spans of 5 minutes.
		if n := strings.Count(logs(), "reconnect failed; trying again"); n < 100 || n > 121 {
			t.Errorf("got %d failed reconnect lines in 10 hours, want about 120", n)
		}
		if n := strings.Count(logs(), "msg=reconnected "); n != 1 {
			t.Errorf("got %d reconnected lines, want 1", n)
		}
		checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
	})
}

// A redial that hangs is given up after redialLimit and tried again.
func TestReconnectHangingDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := bubbleFiles()
		d := newOutage(files, func(int, time.Duration) bool { return true })
		o := syncOptions(t, files, nil)
		o.Workers = 1
		var hung atomic.Int32
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			if Reconnecting(ctx) && hung.Add(1) == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return d.dial(ctx, endpoint)
		}
		log, logs := logBuffer()
		if err := RunSync(t.Context(), o, log); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		if got, want := fmt.Sprint(d.at), "[3m1s]"; got != want {
			t.Errorf("redialed at %s, want %s", got, want)
		}
		if out := logs(); !strings.Contains(out, ` tries=1 elapsed=3m0s wait=1s error="reconnect to device:445: no connection after 3m0s: context deadline exceeded"`) {
			t.Errorf("log: want the try given up after 3m, got\n%s", out)
		}
		checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
	})
}

// A session dialed again outlives redialLimit, which bounds only the dial.
func TestReconnectedSessionOutlivesTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := bubbleFiles()
		d := newOutage(files, func(int, time.Duration) bool { return true })
		o := syncOptions(t, files, nil)
		o.Workers = 1
		var dialed context.Context
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			dialed = ctx
			return d.dial(ctx, endpoint)
		}
		o.Hooks.Done = func(r copier.Result) {
			if r.Decision.Path != "MyWorks/c.fit" {
				return
			}
			time.Sleep(2 * redialLimit)
			if err := dialed.Err(); err != nil {
				t.Errorf("the new session's context ended while it is in use: %v", err)
			}
		}
		if err := RunSync(t.Context(), o, discard); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		if dialed.Err() == nil {
			t.Error("closing the new session left its context open")
		}
	})
}

// A stop while the pass waits to redial, or while a redial hangs, ends it
// at once as a stop does: no error, the files not done unfinished, no
// temporary file and no session left open.
func TestStopWhileReconnecting(t *testing.T) {
	for name, hang := range map[string]bool{"waiting": false, "dialing": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				files := bubbleFiles()
				d := newOutage(files, func(int, time.Duration) bool { return false })
				o := syncOptions(t, files, nil)
				o.Workers = 1
				o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
					if hang && Reconnecting(ctx) {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return d.dial(ctx, endpoint)
				}
				var sum Summary
				o.Hooks.PassDone = func(s Summary) { sum = s }
				log, logs := logBuffer()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				time.AfterFunc(100*time.Second, cancel)
				if err := RunSync(ctx, o, log); err != nil {
					t.Fatalf("RunSync: %v", err)
				}
				if took := time.Since(start); took != 100*time.Second {
					t.Errorf("the pass ended after %v, want at the stop, 1m40s", took)
				}
				if sum.Copied != 2 || len(sum.Failed) != 0 || sum.Unfinished != 3 || sum.Err != nil || sum.Stalls != 1 || sum.Reconnects != 0 || sum.Transfer != 0 {
					t.Errorf("summary: got %+v, want 2 copied, 3 unfinished and no time transferring", sum)
				}
				if out := logs(); !strings.Contains(out, `level=INFO msg="pass stopped" copied=2 replaced=0 adopted=0 waiting=0 failed=0 unfinished=3 `) || strings.Contains(out, "level=ERROR") {
					t.Errorf("log: want a pass stopped line and no error, got\n%s", out)
				}
				if d.open != 0 {
					t.Errorf("%d sessions left open", d.open)
				}
				checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit")
			})
		})
	}
}

// Failed redials are not lost sessions: with two before each new session
// connects, a pass whose every session is lost still ends at the third.
func TestReconnectLimitCountsOnlySessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := bubbleFiles()
		all := map[string]remote.Fault{}
		for p := range files {
			all[p] = remote.Fault{After: 1, ReadErr: readTimeout}
		}
		d := &dials{
			files:  files,
			faults: func(int) map[string]remote.Fault { return all },
			dialErr: func(n int) error {
				if n%3 == 1 {
					return nil
				}
				return io.EOF
			},
		}
		o := syncOptions(t, files, nil)
		o.Dial, o.Workers = d.dial, 1
		var sum Summary
		o.Hooks.PassDone = func(s Summary) { sum = s }
		if err := RunSync(t.Context(), o, discard); !errors.Is(err, copier.ErrLost) || !strings.Contains(err.Error(), "3 times in a row") {
			t.Fatalf("RunSync: got %v, want copier.ErrLost after 3", err)
		}
		if n := d.count(); n != 7 {
			t.Errorf("got %d dials, want 7", n)
		}
		if sum.Stalls != 3 || sum.Reconnects != 2 {
			t.Errorf("got %d stalls and %d reconnects, want 3 and 2", sum.Stalls, sum.Reconnects)
		}
	})
}

// Several workers wait out one outage and share the session that ends it.
// It runs in real time, since the workers wait on a mutex, which a synctest
// bubble doesn't count as idle.
func TestReconnectRetriesForAllWorkers(t *testing.T) {
	files := fiveFiles()
	d := &dials{
		files: files,
		faults: first(map[string]remote.Fault{
			"MyWorks/a.fit": {After: 1, Stall: func() {}},
			"MyWorks/b.fit": {After: 1, Stall: func() {}},
			"MyWorks/c.fit": {After: 1, ReadErr: readTimeout},
		}),
		dialErr: func(n int) error {
			if n == 2 {
				return io.EOF
			}
			return nil
		},
	}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 3
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	if err := RunSync(t.Context(), o, log); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if got := fmt.Sprint(d.again); got != "[false true true]" {
		t.Errorf("dials, reconnecting or not: got %s, want [false true true]", got)
	}
	if sum.Copied != 5 || len(sum.Failed) != 0 || sum.Stalls != 1 || sum.Reconnects != 1 {
		t.Errorf("summary: got %+v, want 5 copied over one reconnect", sum)
	}
	if n := strings.Count(logs(), "connection lost"); n != 1 {
		t.Errorf("got %d lost lines, want 1:\n%s", n, logs())
	}
	checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/b.fit", "MyWorks/c.fit", "MyWorks/d.fit", "MyWorks/e.fit")
}

// A session lost again and again, with no file copied in between, ends
// the pass at the third loss. The file cut off twice fails; the one cut
// off at the end is left for the next pass.
func TestReconnectLimit(t *testing.T) {
	files := fiveFiles()
	all := map[string]remote.Fault{}
	for p := range files {
		all[p] = remote.Fault{After: 1, ReadErr: readTimeout}
	}
	d := &dials{files: files, faults: func(int) map[string]remote.Fault { return all }}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 1
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	err := RunSync(t.Context(), o, log)
	if !errors.Is(err, copier.ErrLost) || !strings.HasPrefix(err.Error(), "lost the connection to the device 3 times in a row with no file copied: ") {
		t.Fatalf("RunSync: got %v, want copier.ErrLost after 3", err)
	}
	if n := d.count(); n != 3 {
		t.Errorf("got %d dials, want 3", n)
	}
	if n := strings.Count(logs(), "connection lost; reconnecting"); n != 2 {
		t.Errorf("got %d reconnect lines, want 2", n)
	}
	if len(sum.Failed) != 1 || sum.Failed[0].Path != "MyWorks/a.fit" || sum.Copied != 0 {
		t.Errorf("summary: got %+v, want only MyWorks/a.fit failed", sum)
	}
	if out := logs(); !strings.Contains(out, ` copied=0 replaced=0 adopted=0 waiting=0 failed=1 unfinished=4 skipped=0 `) {
		t.Errorf("log: want a pass failed line with 1 failed and 4 unfinished, got\n%s", out)
	}
	checkNoTemp(t, o.Dest)
}

// A file copied resets the count: a session lost once every other file
// never ends the pass.
func TestReconnectProgressResets(t *testing.T) {
	files := fiveFiles()
	// Each session times out on the second file it reads.
	var mu sync.Mutex
	reads := map[int]int{}
	d := &dials{files: files}
	d.faults = func(n int) map[string]remote.Fault { return nil }
	o := syncOptions(t, files, nil)
	o.Workers = 1
	o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
		s, err := d.dial(ctx, endpoint)
		n := d.count()
		return secondFails{s, func() bool {
			mu.Lock()
			defer mu.Unlock()
			reads[n]++
			return reads[n] == 2
		}}, err
	}
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	if err := RunSync(t.Context(), o, discard); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if sum.Copied != 5 || len(sum.Failed) != 0 {
		t.Errorf("summary: got %+v, want 5 copied", sum)
	}
	if n := d.count(); n != 5 {
		t.Errorf("got %d dials, want 5", n)
	}
}

// secondFails is a session whose Open fails as a lost connection when
// fail says so.
type secondFails struct {
	remote.Session
	fail func() bool
}

func (s secondFails) Open(ctx context.Context, p string) (remote.File, error) {
	if s.fail() {
		return nil, fmt.Errorf("open %q: %w", p, readTimeout)
	}
	return s.Session.Open(ctx, p)
}

// A file's own failure, such as one not found or refused, fails that
// file only and never reconnects.
func TestNoReconnectForFileErrors(t *testing.T) {
	files := fiveFiles()
	d := &dials{files: files, faults: first(map[string]remote.Fault{
		"MyWorks/b.fit": {OpenErr: &fs.PathError{Op: "open", Path: "MyWorks/b.fit", Err: fs.ErrNotExist}},
		"MyWorks/c.fit": {OpenErr: &protocol.ResponseError{Code: 0xC0000022}}, // STATUS_ACCESS_DENIED
		"MyWorks/d.fit": {After: 2, ReadErr: errors.New("bad sector")},
	})}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 2
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	log, logs := logBuffer()
	if err := RunSync(t.Context(), o, log); err == nil || err.Error() != "failed files: 3" {
		t.Fatalf("RunSync: got %v, want failed files: 3", err)
	}
	if n := d.count(); n != 1 {
		t.Errorf("got %d dials, want 1", n)
	}
	if strings.Contains(logs(), "connection lost") {
		t.Errorf("log: want no reconnect, got\n%s", logs())
	}
	if sum.Copied != 2 || len(sum.Failed) != 3 || sum.Err != nil {
		t.Errorf("summary: got %+v, want 2 copied and 3 failed", sum)
	}
	checkCopied(t, o, files, "MyWorks/a.fit", "MyWorks/e.fit")
}

// slowOpen is a session that takes a second to open each file.
type slowOpen struct{ remote.Session }

func (s slowOpen) Open(ctx context.Context, p string) (remote.File, error) {
	time.Sleep(time.Second)
	return s.Session.Open(ctx, p)
}

// The pass line counts the lost sessions and the reconnects, and gives
// the rate over the time files downloaded beside the one over the whole
// pass, which here spends as long listing.
func TestPassLineCountsStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{}
		for _, n := range "abcde" {
			// The bubble's clock starts in 2000, before oldMTime.
			files[fmt.Sprintf("MyWorks/%c.fit", n)] = &fstest.MapFile{Data: []byte(strings.Repeat(string(n), 4<<20)), ModTime: time.Now().Add(-time.Hour)}
		}
		d := &dials{files: files, faults: first(map[string]remote.Fault{"MyWorks/c.fit": {After: 2, ReadErr: readTimeout}})}
		o := syncOptions(t, files, nil)
		o.Workers = 1
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			s, err := d.dial(ctx, endpoint)
			return slowWalk{slowOpen{s}}, err
		}
		var sum Summary
		o.Hooks.PassDone = func(s Summary) { sum = s }
		log, logs := logBuffer()
		if err := RunSync(t.Context(), o, log); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		// Six opens, c's twice, take 6 s; the listing of six entries as long.
		want := `msg="pass done" copied=5 replaced=0 adopted=0 waiting=0 failed=0 skipped=0 unmatched=0 bytes=20971520 elapsed=12s rate=1.7MiB/s transfer=6s transfer_rate=3.3MiB/s stalls=1 reconnects=1` + "\n"
		if out := logs(); !strings.Contains(out, want) {
			t.Errorf("log: want\n%s\ngot\n%s", want, out)
		}
		if sum.Stalls != 1 || sum.Reconnects != 1 || sum.Transfer != 6*time.Second {
			t.Errorf("summary: got %d stalls, %d reconnects and %v transferring, want 1, 1 and 6s", sum.Stalls, sum.Reconnects, sum.Transfer)
		}
	})
}

// A lost session that the server refuses to replace is a stall with no reconnect.
func TestPassLineCountsFailedReconnect(t *testing.T) {
	files := fiveFiles()
	d := &dials{
		files:  files,
		faults: first(map[string]remote.Fault{"MyWorks/c.fit": {After: 3, ReadErr: readTimeout}}),
		dialErr: func(n int) error {
			if n > 1 {
				return refused
			}
			return nil
		},
	}
	o := syncOptions(t, files, nil)
	o.Dial, o.Workers = d.dial, 1
	log, logs := logBuffer()
	if err := RunSync(t.Context(), o, log); err == nil {
		t.Fatal("RunSync: got no error, want the failed reconnect")
	}
	if out := logs(); !strings.Contains(out, ` stalls=1 reconnects=0 error=`+strconv.Quote("reconnect to device:445: "+refused.Error())) {
		t.Errorf("log: want stalls=1 reconnects=0 on the pass line, got\n%s", out)
	}
}

// stallFirst is a session whose first Open waits until the session is
// closed, then fails as a closed connection; every later Open fails with
// a read timeout.
type stallFirst struct {
	remote.Session
	mu     sync.Mutex
	opened bool
	once   sync.Once
	done   chan struct{}
}

func newStallFirst(s remote.Session) *stallFirst {
	return &stallFirst{Session: s, done: make(chan struct{})}
}

func (s *stallFirst) Open(ctx context.Context, p string) (remote.File, error) {
	s.mu.Lock()
	first := !s.opened
	s.opened = true
	s.mu.Unlock()
	if !first {
		return nil, fmt.Errorf("open %q: %w", p, readTimeout)
	}
	<-s.done
	return nil, &protocol.TransportError{Err: net.ErrClosed}
}

func (s *stallFirst) Close() error {
	s.once.Do(func() { close(s.done) })
	return s.Session.Close()
}

// The loss that ends the pass closes the session, so a worker still
// waiting on it returns and the pass ends, rather than waiting for a
// session nothing will close.
func TestReconnectLimitClosesTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := fiveFiles()
		for _, f := range files {
			f.ModTime = time.Now().Add(-time.Hour) // the bubble's clock starts in 2000
		}
		d := &dials{files: files}
		o := syncOptions(t, files, nil)
		o.Workers = 2
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			s, err := d.dial(ctx, endpoint)
			return newStallFirst(s), err
		}
		err := RunSync(t.Context(), o, discard)
		if !errors.Is(err, copier.ErrLost) {
			t.Fatalf("RunSync: got %v, want copier.ErrLost", err)
		}
		if n := d.count(); n != 3 {
			t.Errorf("got %d dials, want 3", n)
		}
	})
}

// A file's own failure is its result even when another worker replaces
// the session before it is reported: only a lost or closed session is
// tried again.
func TestFileErrorAcrossAReconnect(t *testing.T) {
	files := fstest.MapFS{"MyWorks/b.fit": file("bbbb"), "MyWorks/c.fit": file("cccc")}
	bOpened, redialed := make(chan struct{}), make(chan struct{})
	d := &dials{files: files}
	o := syncOptions(t, files, nil)
	o.Workers = 2
	o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
		s, err := d.dial(ctx, endpoint)
		if d.count() > 1 {
			close(redialed)
			return s, err
		}
		return firstSession{s, bOpened, redialed}, err
	}
	var sum Summary
	o.Hooks.PassDone = func(s Summary) { sum = s }
	if err := RunSync(t.Context(), o, discard); err == nil || err.Error() != "failed files: 1" {
		t.Fatalf("RunSync: got %v, want failed files: 1", err)
	}
	if len(sum.Failed) != 1 || sum.Failed[0].Path != "MyWorks/b.fit" || !strings.Contains(sum.Failed[0].Reason, "permission denied") {
		t.Errorf("Failed: got %+v, want MyWorks/b.fit refused", sum.Failed)
	}
	if sum.Copied != 1 || sum.Stalls != 1 || sum.Reconnects != 1 {
		t.Errorf("summary: got %+v, want c copied over one reconnect", sum)
	}
}

// firstSession refuses b.fit once the session is replaced, and times out
// on c.fit once b.fit is being opened.
type firstSession struct {
	remote.Session
	bOpened, redialed chan struct{}
}

func (s firstSession) Open(ctx context.Context, p string) (remote.File, error) {
	switch p {
	case "MyWorks/b.fit":
		close(s.bOpened)
		<-s.redialed
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrPermission}
	case "MyWorks/c.fit":
		<-s.bOpened
		return nil, fmt.Errorf("open %q: %w", p, readTimeout)
	}
	return s.Session.Open(ctx, p)
}

// slowHashContext sleeps for delay each time an adoption's hash checks it
// between writes, as a slow local disk would slow the hash.
type slowHashContext struct {
	context.Context
	delay time.Duration
}

func (c slowHashContext) Err() error {
	if hashingAdoption() {
		time.Sleep(c.delay)
	}
	return c.Context.Err()
}

// hashingAdoption reports whether its caller is the copier hashing a local
// file to adopt it.
func hashingAdoption() bool {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	var adopt, hash bool
	for {
		f, more := frames.Next()
		adopt = adopt || strings.HasSuffix(f.Function, "copier.(*Copier).adopt")
		hash = hash || strings.HasSuffix(f.Function, "copier.(*limitWriter).Write")
		if !more {
			return adopt && hash
		}
	}
}

// transfer runs from the first download's start to the last one's end:
// an adoption after it, however slow its hash, is not counted.
func TestTransferIsDownloadsOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mtime := time.Now().Add(-time.Hour)
		files := fstest.MapFS{
			"MyWorks/a.fit": {Data: []byte("aaaa"), ModTime: mtime},
			"MyWorks/b.fit": {Data: []byte("bbbb"), ModTime: mtime},
		}
		o := syncOptions(t, files, nil)
		o.Workers = 1
		dial := o.Dial
		o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
			s, err := dial(ctx, endpoint)
			return slowOpen{s}, err
		}
		had := filepath.Join(o.Dest, "MyWorks", "b.fit")
		if err := os.MkdirAll(filepath.Dir(had), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(had, []byte("bbbb"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(had, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		var sum Summary
		o.Hooks.PassDone = func(s Summary) { sum = s }
		// The adoption's hash takes 5 s.
		ctx := slowHashContext{Context: t.Context(), delay: 5 * time.Second}
		if err := RunSync(ctx, o, discard); err != nil {
			t.Fatalf("RunSync: %v", err)
		}
		if sum.Copied != 1 || sum.Adopted != 1 || sum.Transfer != time.Second {
			t.Errorf("summary: got %d copied, %d adopted, transfer %v; want 1, 1 and 1s", sum.Copied, sum.Adopted, sum.Transfer)
		}
	})
}
