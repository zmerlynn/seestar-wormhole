package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	"github.com/zmerlynn/seestar-wormhole/internal/copy/engine"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/plan"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/state"
)

var oldMTime = time.Date(2026, 10, 29, 3, 31, 19, 0, time.UTC)

func image(data string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(data), ModTime: oldMTime}
}

// copyEnv is a controller copying from a fake share into a temp folder.
type copyEnv struct {
	t         *testing.T
	c         *controller
	files     fstest.MapFS
	set       Settings
	stateDir  string
	mu        sync.Mutex
	faults    map[string]remote.Fault
	dialErr   error
	failDials int // if set, only the first this many dials fail with dialErr
	dials     int
}

func newCopyEnv(t *testing.T, files fstest.MapFS) *copyEnv {
	t.Helper()
	e := &copyEnv{t: t, files: files, stateDir: t.TempDir()}
	e.set = DefaultSettings()
	e.set.Address, e.set.Folder = "192.0.2.10:445", filepath.Join(t.TempDir(), "Seestar")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.c = newController(t.Context(), e.stateDir, log, func(ctx context.Context, _ Target) (remote.Session, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.dials++
		if e.dialErr != nil && (e.failDials == 0 || e.dials <= e.failDials) {
			return nil, e.dialErr
		}
		f := remote.NewFake(e.files)
		f.Faults = e.faults
		return f, nil
	})
	t.Cleanup(e.c.quit)
	return e
}

// wait polls the view until its state is one of states.
func (e *copyEnv) wait(states ...string) copyView {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v := e.c.view(time.Now())
		if slices.Contains(states, v.State) {
			return v
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("state %q, want one of %q: %+v", v.State, states, v)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// dialCount is how many dials there have been.
func (e *copyEnv) dialCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dials
}

// waitOff waits for the loop to return.
func (e *copyEnv) waitOff() {
	e.t.Helper()
	e.c.mu.Lock()
	done := e.c.done
	e.c.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			e.t.Fatal("the loop did not return")
		}
	}
}

// next presses Check now, waits for the next pass to start, then waits
// for that pass to end.
func (e *copyEnv) next() copyView {
	e.t.Helper()
	before := e.dialCount()
	e.c.check()
	for deadline := time.Now().Add(10 * time.Second); e.dialCount() == before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatal("Check now started no pass")
		}
	}
	return e.wait(stUpToDate, stFailures, stUnreachable, stListFail)
}

// wrapSync lets change edit the options of each copy or preview until t
// ends.
func wrapSync(t *testing.T, change func(*engine.SyncOptions)) {
	old := runSync
	runSync = func(ctx context.Context, o engine.SyncOptions, log *slog.Logger) error {
		change(&o)
		return old(ctx, o, log)
	}
	t.Cleanup(func() { runSync = old })
}

// A press of Check now once a pass has ended, before the loop waits for
// the next, starts the next pass: here it is pressed as the first pass
// ends, once the page says up to date.
func TestCopyCheckAfterPassEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
		var once sync.Once
		wrapSync(t, func(o *engine.SyncOptions) {
			passDone := o.Hooks.PassDone
			o.Hooks.PassDone = func(sum engine.Summary) {
				passDone(sum)
				once.Do(func() {
					if v := e.c.view(time.Now()); v.State != stUpToDate {
						t.Errorf("state %q as the first pass ended, want %q", v.State, stUpToDate)
					}
					e.c.check()
				})
			}
		})
		if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := e.dialCount(); n != 2 {
			t.Errorf("%d passes, want 2", n)
		}
	})
}

// Presses of Check now during a pass are one press: one more pass follows
// that pass, and the loop then waits the interval for the next.
func TestCopyCheckDuringPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
		var once sync.Once
		wrapSync(t, func(o *engine.SyncOptions) {
			dial := o.Dial
			o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
				sess, err := dial(ctx, endpoint)
				once.Do(func() {
					for range 3 {
						e.c.check()
					}
				})
				return sess, err
			}
		})
		if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := e.dialCount(); n != 2 {
			t.Errorf("%d passes after presses during the first, want 2", n)
		}
		time.Sleep(time.Duration(e.set.IntervalMinutes) * time.Minute)
		synctest.Wait()
		if n := e.dialCount(); n != 3 {
			t.Errorf("%d passes after the interval, want 3", n)
		}
	})
}

// A press of Check now while copying stops, or while it is off, does
// nothing: the next start runs one pass, then waits.
func TestCopyCheckWhileOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
		e.c.check()
		for i := 1; i <= 2; i++ {
			if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if n := e.dialCount(); n != i {
				t.Errorf("start %d: %d passes in all, want %d", i, n, i)
			}
			e.c.stop()
			e.c.check()
			synctest.Wait()
			if e.c.on() {
				t.Fatal("copying did not stop")
			}
			e.c.check()
		}
	})
}

func (e *copyEnv) locked() bool {
	e.t.Helper()
	st, err := state.Open(e.stateDir, e.set.Folder, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if errors.Is(err, state.ErrLocked) {
		return true
	}
	if err != nil {
		e.t.Fatal(err)
	}
	st.Close()
	return false
}

// Start runs a pass, holds the lock while waiting, Check now runs the next
// pass, and Stop while waiting turns copying off and frees the lock.
func TestCopyStartCheckStop(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/M 42/a.jpg": image("abc")})
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); !errors.Is(err, errBusy) {
		t.Errorf("a second start: got %v, want errBusy", err)
	}
	v := e.wait(stUpToDate)
	if !strings.HasPrefix(v.Title, "Up to date. Next check at ") || v.Chip != "Up to date" || v.Contact != "ok" || !v.On {
		t.Errorf("after a pass: %+v", v)
	}
	if !strings.HasPrefix(v.Summary, "Copied 1 file (3 B) in ") {
		t.Errorf("summary %q", v.Summary)
	}
	if b, err := os.ReadFile(filepath.Join(e.set.Folder, "MyWorks", "M 42", "a.jpg")); err != nil || string(b) != "abc" {
		t.Errorf("copy: %q, %v", b, err)
	}
	if !e.locked() {
		t.Error("the lock is free while copying is on")
	}

	// A new file waits one pass to be seen unchanged.
	e.files["MyWorks/M 42/b.jpg"] = image("b")
	v = e.next()
	if v.Settling != "1 new file is still being written. They'll be copied on a later check." || v.Summary != "No files were copied. 1 is still being written." {
		t.Errorf("settling: %+v", v)
	}
	e.mu.Lock()
	dials := e.dials
	e.mu.Unlock()
	if dials != 2 {
		t.Errorf("got %d passes, want 2", dials)
	}

	e.c.stop()
	e.waitOff()
	v = e.wait(stOff)
	if v.On || v.Chip != "" || v.Title != "Copying is off." || !strings.HasPrefix(v.Summary, "No files were copied.") {
		t.Errorf("after Stop: %+v", v)
	}
	if e.locked() {
		t.Error("the lock is held after Stop")
	}
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Errorf("start after Stop: %v", err)
	}
	e.wait(stUpToDate)
}

// A copy once runs one check, then turns copying off by itself and frees
// the lock; the status says so, and how the check ended. A failed file, a
// failed listing or connection doesn't make it a failure to start.
func TestCopyOnce(t *testing.T) {
	const once = " Checked once; copying is off."
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/M 42/a.jpg": image("abc")})
	e.set.Once = true
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.waitOff()
	v := e.wait(stDone)
	if v.Title != "Up to date."+once || v.On || v.Chip != "" || !strings.HasPrefix(v.Summary, "Copied 1 file (3 B) in ") || v.Notice != "" {
		t.Errorf("after one check: %+v", v)
	}
	if e.dialCount() != 1 || e.locked() {
		t.Errorf("%d dials, locked %v; want 1 and free", e.dialCount(), e.locked())
	}

	// A file still being written waits for a later check: copy once says
	// to start again.
	e.files["MyWorks/M 42/b.jpg"] = &fstest.MapFile{Data: []byte("b"), ModTime: time.Now()}
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.waitOff()
	v = e.wait(stDone)
	if v.Settling != "1 new file is still being written. Start copying again in a few minutes to copy them." {
		t.Errorf("settling: %+v", v)
	}

	e.faults = map[string]remote.Fault{"MyWorks/M 42/c.jpg": {ReadErr: errors.New("synthetic read failure")}}
	e.files["MyWorks/M 42/c.jpg"] = image("c")
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.waitOff()
	v = e.wait(stDone)
	if v.Title != "Check finished with 1 file not copied."+once || v.Chip != "" || v.On ||
		v.Notice != "1 file couldn't be copied. Start copying to try it again." || len(v.Failed) != 1 || v.Failed[0].Path != "MyWorks/M 42/c.jpg" {
		t.Errorf("failures: %+v", v)
	}

	e.dialErr = errors.New("connection refused")
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.waitOff()
	v = e.wait(stDone)
	if v.Title != "Can't reach the telescope at 192.0.2.10:445."+once || v.Text != "Check that the telescope is on and on this computer's network." || v.Chip != "" || v.On || v.Contact != "err" {
		t.Errorf("unreachable: %+v", v)
	}
}

// A copy once that couldn't reach or read the telescope was about where
// it was: once a change of route moves it, copying shows as off, with no
// error and no contact. Any other copy is left as it is.
func TestChangeAfterCopyOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dial  func(ctx context.Context, t Target) (remote.Session, error)
		title string
	}{
		{"unreachable", func(context.Context, Target) (remote.Session, error) {
			return nil, errors.New("connection refused")
		}, "Can't reach the telescope at " + testEndpoint + "."},
		{"listing failed", func(context.Context, Target) (remote.Session, error) {
			return failDir{remote.NewFake(fstest.MapFS{"MyWorks/a.jpg": image("a")}), "MyWorks"}, nil
		}, "Couldn't read MyWorks."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAppEnv(t, savedAt(t.TempDir()))
			ce := &copyEnv{t: t, c: e.s.copy}
			ce.c.dial = tc.dial
			set := DefaultSettings()
			set.Folder, set.Once = t.TempDir(), true
			if err := ce.c.start(set, Target{Endpoint: testEndpoint}); err != nil {
				t.Fatal(err)
			}
			ce.waitOff()
			if v := ce.wait(stDone); !strings.HasPrefix(v.Title, tc.title) || v.Text == "" {
				t.Fatalf("before the change: %+v", v)
			}
			e.move("192.0.2.20:445")
			if v := ce.c.view(time.Now()); v.State != stOff || v.Title != "Copying is off." || v.Text != "" || v.Contact != "" {
				t.Errorf("after the change: %+v", v)
			}
		})
	}

	for _, tc := range []struct{ state, outcome string }{
		{stCopying, ""},
		{stStopping, ""},
		{stUnreachable, ""}, // copying is on and will try again
		{stListFail, ""},
		{stDone, stUpToDate},
		{stDone, stFailures},
	} {
		t.Run("keeps "+strings.TrimSpace(tc.state+" "+tc.outcome), func(t *testing.T) {
			e := newAppEnv(t, savedAt(t.TempDir()))
			c := e.s.copy
			c.mu.Lock()
			c.st = status{state: tc.state, outcome: tc.outcome, endpoint: testEndpoint, contact: "err"}
			c.mu.Unlock()
			e.move("192.0.2.20:445")
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.st.state != tc.state || c.st.outcome != tc.outcome || c.st.contact != "err" {
				t.Errorf("after the change: state %q, outcome %q, contact %q", c.st.state, c.st.outcome, c.st.contact)
			}
		})
	}
}

// During an outage mid-copy the page goes on showing the copy, with the
// contact connecting, however many tries fail; Stop ends it, and a try that
// works ends in a finished check.
func TestCopyDuringOutage(t *testing.T) {
	for _, stop := range []bool{true, false} {
		t.Run(fmt.Sprintf("stop=%v", stop), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old := time.Now().Add(-time.Hour) // the bubble's clock starts in 2000
				e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": {Data: []byte("abc"), ModTime: old}})
				e.faults = map[string]remote.Fault{"MyWorks/a.jpg": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
				connected := e.c.dial
				var back atomic.Bool
				e.c.dial = func(ctx context.Context, to Target) (remote.Session, error) {
					if engine.Reconnecting(ctx) {
						if !back.Load() {
							return nil, errors.New("connection refused")
						}
						e.mu.Lock()
						e.faults = nil
						e.mu.Unlock()
					}
					return connected(ctx, to)
				}
				if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
					t.Fatal(err)
				}
				for range 60 {
					time.Sleep(time.Minute)
					synctest.Wait()
					if v := e.c.view(time.Now()); v.State != stCopying || v.Contact != "connecting" || !v.On {
						t.Fatalf("during the outage: %+v", v)
					}
				}
				if stop {
					e.c.stop()
					synctest.Wait()
					if v := e.c.view(time.Now()); v.State != stStopped || v.On {
						t.Errorf("after Stop: %+v", v)
					}
					return
				}
				back.Store(true)
				time.Sleep(time.Minute)
				synctest.Wait()
				if v := e.c.view(time.Now()); v.State != stUpToDate || v.Contact != "ok" {
					t.Errorf("after the outage: %+v", v)
				}
			})
		})
	}
}

// A redial cut off for taking too long leaves the pass waiting like any
// other that failed: Connect is refused while it dials, and accepted
// while it waits to try again. A session it made too late changes nothing.
func TestConnectAfterRedialTimeout(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				files := fstest.MapFS{"MyWorks/a.jpg": {Data: []byte("abc"), ModTime: time.Now().Add(-time.Hour)}}
				redials := 0
				set := DefaultSettings()
				set.Address, set.Folder, set.FilesAtOnce = "192.0.2.10:445", filepath.Join(t.TempDir(), "Seestar"), 1
				m := NewMount(t.Context(), MountOptions{
					Addr: testAddr, StateDir: t.TempDir(), Log: slog.New(slog.DiscardHandler),
					Target: func() (Target, error) { return Target{Endpoint: set.Address}, nil },
					Dial: func(ctx context.Context, _ Target) (remote.Session, error) {
						f := remote.NewFake(files)
						if !engine.Reconnecting(ctx) {
							f.Faults = map[string]remote.Fault{"MyWorks/a.jpg": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
							return f, nil
						}
						if redials++; redials > 1 {
							return f, nil
						}
						<-ctx.Done()
						if late {
							return f, nil
						}
						return nil, ctx.Err()
					},
				})
				defer m.Quit()
				change := func() error {
					return m.Change(func() bool { return false }, func() error { return nil })
				}
				if err := m.s.copy.start(set, Target{Endpoint: set.Address}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if err := change(); !errors.Is(err, ErrBusy) {
					t.Errorf("Connect during the redial: %v, want busy", err)
				}
				// The redial began within a second or so; it ends after 3m,
				// and the wait after it is at least half a second.
				for m.s.copy.passing() {
					time.Sleep(100 * time.Millisecond)
					synctest.Wait()
					if redials > 1 {
						t.Fatal("the pass dialed again without a wait that lets Connect through")
					}
				}
				if err := change(); err != nil {
					t.Errorf("Connect while the pass waits: %v", err)
				}
				if v := m.s.copy.view(time.Now()); v.State != stCopying || v.Contact != "connecting" || !v.On {
					t.Errorf("while the pass waits: %+v", v)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if v := m.s.copy.view(time.Now()); v.State != stUpToDate || v.Contact != "ok" {
					t.Errorf("after the next try: %+v", v)
				}
			})
		})
	}
}

// A lost connection the telescope refuses to replace ends the check as
// unreachable.
func TestCopyReconnectRefused(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.faults = map[string]remote.Fault{"MyWorks/a.jpg": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
	connected := e.c.dial
	e.c.dial = func(ctx context.Context, to Target) (remote.Session, error) {
		if engine.Reconnecting(ctx) {
			return nil, &protocol.ResponseError{Code: 0xC000006D} // STATUS_LOGON_FAILURE
		}
		return connected(ctx, to)
	}
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	if v := e.wait(stUnreachable); v.Contact != "err" {
		t.Errorf("refused: %+v", v)
	}
}

// Stop during a download discards it, says so, and leaves no temp file.
func TestCopyStopMidFile(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc"), "MyWorks/big.fit": image(strings.Repeat("x", 1000))})
	held := make(chan struct{})
	e.faults = map[string]remote.Fault{"MyWorks/big.fit": {After: 10, Stall: sync.OnceFunc(func() { close(held) })}}
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("big.fit was not held")
	}
	v := e.wait(stCopying)
	if v.Chip != "Copying" || v.Progress == nil || v.Progress.Total != 1003 {
		t.Errorf("copying: %+v", v)
	}
	// Stop once a.jpg is copied and big.fit is held.
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.c.mu.Lock()
		_, held := e.c.st.flight["MyWorks/big.fit"]
		ready := held && e.c.st.finished == 1
		e.c.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a.jpg was not copied while big.fit was held")
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.c.stop()
	if v := e.c.view(time.Now()); v.State != stStopping && v.State != stStopped {
		t.Errorf("right after Stop: %q", v.State)
	}
	e.waitOff()
	v = e.wait(stStopped)
	if v.Title != "Stopped." || v.Text != "1 file was copied. The 1 in progress was discarded and will be copied next time." {
		t.Errorf("stopped: %+v", v)
	}
	filepath.WalkDir(e.set.Folder, func(p string, d fs.DirEntry, err error) error {
		if err == nil && plan.IsTempName(d.Name()) {
			t.Errorf("temp file left: %s", p)
		}
		return nil
	})
	if e.locked() {
		t.Error("the lock is held after Stop")
	}
}

// Copying refuses to start, without dialing, while another copy holds
// the folder's history lock or, with another history folder, its folder
// lock, and starts once it is released.
func TestCopyFolderInUse(t *testing.T) {
	for _, held := range []string{"history lock", "folder lock"} {
		t.Run(held, func(t *testing.T) {
			e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
			var other io.Closer
			if held == "history lock" {
				st, err := state.Open(e.stateDir, e.set.Folder, slog.New(slog.NewTextHandler(io.Discard, nil)))
				if err != nil {
					t.Fatal(err)
				}
				other = st
			} else {
				other = holdFolder(t, e.set.Folder)
			}
			if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
				t.Fatal(err)
			}
			e.waitOff()
			v := e.wait(stInUse)
			if v.On || v.Title != "Another copy or delete is using this folder." ||
				v.Text != "It's in another seestar-wormhole window, or a seestar-wormhole-cli sync or delete. Stop it, then start copying here." || v.Chip != "" {
				t.Errorf("in use: %+v", v)
			}
			if e.dials != 0 {
				t.Errorf("dialed %d times while in use", e.dials)
			}
			other.Close()
			if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
				t.Fatal(err)
			}
			e.wait(stUpToDate)
		})
	}
}

// holdFolder creates folder and takes its folder lock, as another writer
// with another history folder would.
func holdFolder(t *testing.T, folder string) *os.File {
	t.Helper()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lock, err := state.LockFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	return lock
}

// A pass after the first that finds the folder lock held is skipped
// without dialing: copying stays on, says the folder is in use and when it
// tries again, and the passes after the release copy again.
func TestCopyFolderBusyBetweenPasses(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.wait(stUpToDate)
	lock := holdFolder(t, e.set.Folder)
	e.files["MyWorks/b.jpg"] = image("b")
	dials := e.dialCount()
	e.c.check()
	v := e.wait(stListFail)
	if v.State != stListFail || !v.On || v.Title != "Another copy or delete is using this folder." ||
		!strings.HasPrefix(v.Text, "No files were copied. Trying again at ") || v.Chip != "Copying is on" {
		t.Fatalf("a pass with the folder busy: %+v", v)
	}
	if n := e.dialCount(); n != dials {
		t.Errorf("dialed %d times with the folder busy", n-dials)
	}
	lock.Close()
	// b.jpg is new: the first pass after the release sees it waiting.
	if v := e.next(); v.State != stUpToDate || v.Settling == "" {
		t.Errorf("the pass after the release: %+v", v)
	}
	e.next()
	if _, err := os.Stat(filepath.Join(e.set.Folder, "MyWorks", "b.jpg")); err != nil {
		t.Errorf("b.jpg after the release: %v", err)
	}
}

// A startup error turns copying off and names its cause; only a refused
// write says to choose another folder.
func TestCopyCantWrite(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{})
	parent := filepath.Join(t.TempDir(), "file")
	writeFile(t, parent, "x")
	e.set.Folder = filepath.Join(parent, "Seestar")
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.waitOff()
	v := e.wait(stCantWrite)
	if !strings.HasPrefix(v.Title, "Couldn't start copying: create destination: ") ||
		v.Text != "Fix the problem, then start copying." || v.On {
		t.Errorf("can't start: %+v", v)
	}
	denied := fmt.Errorf("create destination: %w", &fs.PathError{Op: "mkdir", Path: e.set.Folder, Err: fs.ErrPermission})
	e.c.finish(denied)
	v = e.c.view(time.Now())
	if v.Title != "Can't write to "+e.set.Folder+": "+denied.Error()+"." || v.Text != "Choose a writable folder with Change…, then start copying." {
		t.Errorf("can't write: %+v", v)
	}
	// A refused write elsewhere, such as the state's folder, isn't the
	// folder's fault.
	stateErr := fmt.Errorf("open state: %w", &fs.PathError{Op: "open", Path: filepath.Join(e.c.stateDir, "sync", "x.lock"), Err: fs.ErrPermission})
	e.c.finish(stateErr)
	v = e.c.view(time.Now())
	if v.Title != "Couldn't start copying: "+stateErr.Error()+"." || v.Text != "Fix the problem, then start copying." {
		t.Errorf("can't write the state: %+v", v)
	}
}

// A failed connection keeps copying on, and Check now tries again.
func TestCopyUnreachable(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.dialErr = errors.New("connection refused")
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	v := e.wait(stUnreachable)
	if v.Title != "Can't reach the telescope at 192.0.2.10:445." || v.Chip != "Copying is on" || v.Contact != "err" || !v.On ||
		!strings.HasSuffix(v.Text, ". Check that the telescope is on and on this computer's network. Copying stays on and keeps trying.") {
		t.Errorf("unreachable: %+v", v)
	}
	e.mu.Lock()
	e.dialErr = nil
	e.mu.Unlock()
	v = e.next()
	if v.Contact != "ok" {
		t.Errorf("contact %q after reaching it", v.Contact)
	}
}

// Through Telescope Network, a failed connection points at the Connection
// tab rather than the telescope's network.
func TestCopyUnreachableRemote(t *testing.T) {
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.dialErr = errors.New("connection refused")
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address, Device: "synthetic", Run: 1}); err != nil {
		t.Fatal(err)
	}
	v := e.wait(stUnreachable)
	if !strings.HasSuffix(v.Text, ". Check the connection and telescope status on the Connection tab. Copying stays on and keeps trying.") {
		t.Errorf("unreachable: %+v", v)
	}
}

// syncWorkers records the Workers each copy or preview runs with until t
// ends.
func syncWorkers(t *testing.T) func() []int {
	var mu sync.Mutex
	var got []int
	old := runSync
	runSync = func(ctx context.Context, o engine.SyncOptions, log *slog.Logger) error {
		mu.Lock()
		got = append(got, o.Workers)
		mu.Unlock()
		return old(ctx, o, log)
	}
	t.Cleanup(func() { runSync = old })
	return func() []int {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// Copying runs as many files at once as the settings say.
func TestCopyFilesAtOnce(t *testing.T) {
	workers := syncWorkers(t)
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.set.FilesAtOnce = 2
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.wait(stUpToDate)
	if got := workers(); !slices.Equal(got, []int{2}) {
		t.Errorf("copied with Workers %v, want [2]", got)
	}
}

// On macOS, copying that can't reach an address on this network points at
// Local Network access; through the account, or elsewhere, it doesn't.
func TestCopyUnreachableLocalNetworkHint(t *testing.T) {
	tests := []struct {
		goos   string
		target func(endpoint string) Target
		hint   string
	}{
		{"darwin", func(ep string) Target { return Target{Endpoint: ep} }, lanHint},
		{"darwin", func(ep string) Target { return Target{Endpoint: ep, Device: "synthetic", Run: 1} }, ""},
		{"linux", func(ep string) Target { return Target{Endpoint: ep} }, ""},
	}
	for _, tt := range tests {
		setHostOS(t, tt.goos)
		e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
		e.dialErr = noRoute
		if err := e.c.start(e.set, tt.target(e.set.Address)); err != nil {
			t.Fatal(err)
		}
		v := e.wait(stUnreachable)
		if !strings.HasSuffix(v.Text, " Copying stays on and keeps trying."+tt.hint) {
			t.Errorf("%s, %+v: text %q", tt.goos, tt.target(e.set.Address), v.Text)
		}
	}
}

// On macOS, copying on this network waits out the Local Network prompt:
// its dial is tried again while the system fails it at once. Through the
// account it is not, and a dial through the account, even the app's first,
// leaves the wait to the first dial on this network.
func TestCopyWaitsForLocalNetwork(t *testing.T) {
	waited := setRetry(t, "darwin")
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.dialErr = noRoute
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address, Device: "synthetic", Run: 1}); err != nil {
		t.Fatal(err)
	}
	if e.wait(stUnreachable); e.dialCount() != 1 || waited.Load() != 0 {
		t.Errorf("through the account: %d dials over %v", e.dialCount(), time.Duration(waited.Load()))
	}

	e = newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	e.dialErr = connectFailed(syscall.EPERM)
	e.failDials = 2
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	if v := e.wait(stUpToDate); e.dialCount() != 3 || time.Duration(waited.Load()) != 2*time.Second {
		t.Errorf("then on this network: %d dials over %v, view %+v", e.dialCount(), time.Duration(waited.Load()), v)
	}
}

// The folder removed between passes is created again while the lock stays
// held.
func TestCopyRecreatesFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses to remove a folder the copier has open, so it can't go missing while copying is on")
	}
	e := newCopyEnv(t, fstest.MapFS{"MyWorks/a.jpg": image("abc")})
	if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
		t.Fatal(err)
	}
	e.wait(stUpToDate)
	if err := os.RemoveAll(e.set.Folder); err != nil {
		t.Fatal(err)
	}
	e.files["MyWorks/b.jpg"] = image("b")
	if v := e.next(); v.Settling == "" {
		t.Errorf("b.jpg not waiting: %+v", v)
	}
	if !e.locked() {
		t.Error("the lock is free between passes")
	}
	v := e.next()
	if _, err := os.Stat(filepath.Join(e.set.Folder, "MyWorks", "b.jpg")); err != nil || v.Failed != nil {
		t.Errorf("b.jpg after the folder was removed: %v, %+v", err, v)
	}
}

// A listing failure names the folder, a pass with failures lists them, and
// neither is "Up to date".
func TestCopyPassStates(t *testing.T) {
	e := newCopyEnv(t, nil)
	c := e.c
	c.st = status{state: stListing, endpoint: "192.0.2.10:445", contact: "ok", interval: 5 * time.Minute}
	h := c.hooks(t.Context())
	h.PassDone(engine.Summary{Err: fmt.Errorf("list the share: %w", &fs.PathError{Op: "readdir", Path: `MyWorks\M 42_sub`, Err: errors.New("access denied")})})
	v := c.view(time.Now())
	if v.State != stListFail || !strings.HasPrefix(v.Title, "Couldn't read MyWorks/M 42_sub.") || !strings.HasPrefix(v.Text, "No files were copied. Trying again at ") || v.Chip != "" {
		t.Errorf("list failed: %+v", v)
	}
	h.PassDone(engine.Summary{Copied: 3, Bytes: 1_200_000, Elapsed: 151 * time.Second, Failed: []engine.Failure{{Path: "a:b.jpg", Reason: "Windows can't store this name (it contains :)"}, {Path: "c.jpg", Reason: "Disk full"}}})
	v = c.view(time.Now())
	if v.State != stFailures || v.Chip != "2 files not copied" || !strings.HasPrefix(v.Title, "Check finished with 2 files not copied. Next check at ") ||
		v.Notice != "2 files couldn't be copied. They'll be tried again at the next check." || len(v.Failed) != 2 || v.Failed[0].Path != "a:b.jpg" ||
		v.Summary != "Copied 3 files (1.2 MB) in 2 min 31 s. 2 failed." {
		t.Errorf("failures: %+v", v)
	}
}

// While a pass lists the share, lines under the title name the folder
// being listed and what is found to copy so far. The folder goes once the
// pass has planned, and the count then is the planned one, until copying
// starts.
func TestCopyListingPath(t *testing.T) {
	c := newCopyEnv(t, nil).c
	c.st = status{state: stConnecting}
	h := c.hooks(t.Context())
	h.Listed("MyWorks/M 31", 2)
	if v := c.view(time.Now()); v.State != stListing || v.Title != "Looking for new files… 2 folders checked." || v.Path != "Listing MyWorks/M 31…" ||
		v.ToCopy != "Nothing to copy so far" {
		t.Errorf("listing: %+v", v)
	}
	for _, tc := range []struct {
		files int
		bytes int64
		want  string
	}{{1, 2, "1 to copy so far (2 B)"}, {1234, 4_100_000_000, "1,234 to copy so far (4.1 GB)"}, {0, 0, "Nothing to copy so far"}} {
		h.ToCopy(tc.files, tc.bytes)
		if v := c.view(time.Now()); v.ToCopy != tc.want {
			t.Errorf("ToCopy(%d, %d): got %q, want %q", tc.files, tc.bytes, v.ToCopy, tc.want)
		}
	}
	h.ToCopy(5, 50)
	h.Planned(0, 0)
	if v := c.view(time.Now()); v.Path != "" || v.ToCopy != "Nothing to copy so far" {
		t.Errorf("after planning nothing: %+v", v)
	}
	h.ToCopy(5, 50)
	h.Planned(3, 9)
	if v := c.view(time.Now()); v.State != stCopying || v.Title != "Copying 0 of 3 files" || v.ToCopy != "" {
		t.Errorf("after planning 3: %+v", v)
	}
	h.PassDone(engine.Summary{Copied: 3, Bytes: 9})
	if v := c.view(time.Now()); v.ToCopy != "" {
		t.Errorf("after the pass: %+v", v)
	}
	// A stopped pass's count changes nothing.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.st = status{state: stListing}
	c.hooks(ctx).ToCopy(7, 70)
	if v := c.view(time.Now()); v.ToCopy != "Nothing to copy so far" {
		t.Errorf("after a stopped pass's count: %+v", v)
	}
}

// The progress view combines the hooks' calls: a fixed total, bytes done
// and in flight, each file's percentage, and speed and time left only
// once they are known. A failed file's bytes leave the count, and the
// speed that then drops below zero is hidden.
func TestCopyProgress(t *testing.T) {
	c := newCopyEnv(t, nil).c
	c.st = status{state: stListing}
	h := c.hooks(t.Context())
	h.Planned(2, 30e6)
	t0 := time.Unix(1000, 0)
	c.st.copyStart, c.st.meter = t0, meter{}
	c.st.meter.add(t0, 0)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	file := func(p string, kind plan.Kind) plan.Decision { return plan.Decision{Kind: kind, Path: p} }

	h.Copying("a.fit", 0, 10e6)
	h.Copying("b.fit", 0, 20e6)
	h.Copying("a.fit", 5e6, 10e6)
	h.Copying("b.fit", 10e6, 20e6)
	c.sample(at(5))
	v := c.view(at(5))
	p := v.Progress
	if v.Title != "Copying 2 of 2 files" || p == nil || p.Done != 15e6 || p.Total != 30e6 || p.Bytes != "15.0 MB of 30.0 MB" ||
		p.Speed != "3.0 MB/s" || p.Left != "" || p.Found != "" ||
		!slices.Equal(p.Flight, []flight{{"a.fit", 50}, {"b.fit", 50}}) {
		t.Errorf("at 5 s: %q %+v", v.Title, p)
	}

	h.Done(copier.Result{Decision: file("a.fit", plan.Copy), Record: state.Record{Size: 10e6}})
	h.Done(copier.Result{Decision: file("c.fit", plan.Adopt)})
	h.Copying("b.fit", 15e6, 20e6)
	c.sample(at(10))
	v = c.view(at(10))
	p = v.Progress
	if v.Title != "Copying 2 of 2 files" || p.Done != 25e6 || p.Total != 30e6 || p.Speed != "2.5 MB/s" || p.Left != "Less than a minute left" ||
		p.Found != "Found already in your folder: 1" || !slices.Equal(p.Flight, []flight{{"b.fit", 75}}) {
		t.Errorf("at 10 s: %q %+v", v.Title, p)
	}

	h.Done(copier.Result{Decision: file("b.fit", plan.Copy), Err: errors.New("the connection was reset")})
	c.sample(at(16))
	v = c.view(at(16))
	p = v.Progress
	if p.Done != 10e6 || p.Speed != "" || p.Left != "" || len(p.Flight) != 0 {
		t.Errorf("after b.fit failed: %+v", p)
	}
}

func TestTimeLeft(t *testing.T) {
	for _, c := range []struct {
		copying   time.Duration
		speed     float64
		remaining int64
		want      string
	}{
		{9 * time.Second, 1e6, 1e9, ""},     // under 10 s of copying
		{10 * time.Second, 99_999, 1e9, ""}, // under 100 KB/s
		{10 * time.Second, 100e3, 5_900_000, "Less than a minute left"},
		{time.Minute, 1e6, 89e6, "About 1 min left"}, // 1.48 min
		{time.Minute, 1e6, 90e6, "About 2 min left"}, // 1.5 min
		{time.Minute, 1e6, 3570e6, "About 1 h left"}, // 59.5 min
		{time.Minute, 1e6, 5430e6, "About 1 h 31 min left"},
	} {
		if got := timeLeft(c.copying, c.speed, c.remaining); got != c.want {
			t.Errorf("timeLeft(%v, %v, %v) = %q, want %q", c.copying, c.speed, c.remaining, got, c.want)
		}
	}
}

// The speed is the average over the last 10 s of samples.
func TestMeter(t *testing.T) {
	var m meter
	t0 := time.Unix(0, 0)
	m.add(t0, 0)
	if _, ok := m.speed(); ok {
		t.Error("a speed from one sample")
	}
	for i := 1; i <= 10; i++ {
		m.add(t0.Add(time.Duration(i)*time.Second), int64(i)*1e6)
	}
	if s, _ := m.speed(); s != 1e6 {
		t.Errorf("10 s at 1 MB/s: %v", s)
	}
	// Five more seconds at 3 MB/s: the window is now 5 s at 1 and 5 s at 3.
	for i := 11; i <= 15; i++ {
		m.add(t0.Add(time.Duration(i)*time.Second), 10e6+int64(i-10)*3e6)
	}
	if s, _ := m.speed(); s != 2e6 {
		t.Errorf("the last 10 s: %v, want 2e6", s)
	}
	if len(m.samples) != 11 {
		t.Errorf("kept %d samples, want 11", len(m.samples))
	}
}

func TestWording(t *testing.T) {
	for n, want := range map[float64]string{0: "0 B", 999: "999 B", 1000: "1.0 KB", 312e6: "312 MB", 1.2e9: "1.2 GB", 99_949: "99.9 KB", 8.1e6: "8.1 MB"} {
		if got := size(n); got != want {
			t.Errorf("size(%v) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{0: "less than a second", 4 * time.Second: "4 s", 151 * time.Second: "2 min 31 s", 2*time.Hour + 5*time.Minute: "2 h 5 min"} {
		if got := elapsed(d); got != want {
			t.Errorf("elapsed(%v) = %q, want %q", d, got, want)
		}
	}
	got := summaryLine(engine.Summary{Copied: 51, Replaced: 1, Adopted: 3, Waiting: 6, Bytes: 1.2e9, Elapsed: 151 * time.Second, Failed: make([]engine.Failure, 2)})
	want := "Copied 52 files (1.2 GB) in 2 min 31 s. 3 were already in your folder. 1 changed on the telescope and was copied again. 6 are still being written. 2 failed."
	if got != want {
		t.Errorf("summary:\n got %q\nwant %q", got, want)
	}
	// Every file failed: none were copied, though there were new files.
	if got, want := summaryLine(engine.Summary{Failed: make([]engine.Failure, 2)}), "No files were copied. 2 failed."; got != want {
		t.Errorf("all failed: got %q, want %q", got, want)
	}
}

// Recent activity keeps the last 200 records at Info and above, newest
// first, with their attributes.
func TestActivity(t *testing.T) {
	a := &activity{}
	var out strings.Builder
	log := slog.New(newTee(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn}), a, "copy"))
	log.Debug("hidden")
	log.With("endpoint", "192.0.2.10:445").WithGroup("g").Info("pass done", "copied", 3, "dest", "/data/My Seestar")
	log.Warn("copy failed", "path", "a.jpg", "err", "Disk full")
	lines, seq := a.lines()
	if seq != 2 || len(lines) != 2 {
		t.Fatalf("got %d lines, seq %d: %+v", len(lines), seq, lines)
	}
	if lines[0].Source != "copy" || lines[0].At.IsZero() || lines[0].Time != lines[0].At.Local().Format(time.TimeOnly) {
		t.Errorf("newest's source and time: %+v", lines[0])
	}
	if lines[0].Text != `copy failed path=a.jpg err="Disk full"` || !lines[0].Warn {
		t.Errorf("newest: %+v", lines[0])
	}
	if lines[1].Text != `pass done endpoint=192.0.2.10:445 g.copied=3 g.dest="/data/My Seestar"` || lines[1].Warn {
		t.Errorf("oldest: %+v", lines[1])
	}
	if strings.Contains(out.String(), "pass done") || !strings.Contains(out.String(), "copy failed") {
		t.Errorf("the next handler got: %q", out.String())
	}
	for i := range 250 {
		log.Info("n", "i", i)
	}
	lines, seq = a.lines()
	if seq != 252 || len(lines) != activitySize || lines[0].Text != "n i=249" || lines[len(lines)-1].Text != "n i=50" {
		t.Errorf("after 250 more: seq %d, %d lines, %q to %q", seq, len(lines), lines[0].Text, lines[len(lines)-1].Text)
	}
}

// The copy API starts, checks and stops copying; Settings can't be saved
// while copying is on.
func TestCopyAPI(t *testing.T) {
	e := newAppEnv(t, nil)
	if w := e.post("/copy/api/copy", `{"action":"start"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "Couldn't start copying: save the copy settings first.") {
		t.Errorf("start before settings are saved: %d %q", w.Code, w.Body.String())
	}
	input := `{"folder":` + quote(filepath.Join(t.TempDir(), "Seestar")) + `,"interval":"5","files_at_once":"4","skip_built_in":true}`
	if w := e.post("/copy/api/settings", input); w.Code != 200 {
		t.Fatalf("save: %d %q", w.Code, w.Body.String())
	}
	if w := e.post("/copy/api/copy", `{"action":"jump"}`); w.Code != 400 {
		t.Errorf("unknown action: %d", w.Code)
	}
	w := e.post("/copy/api/copy", `{"action":"start"}`)
	if v := decode[copyView](t, w); w.Code != 200 || !v.On {
		t.Errorf("start: %d %+v", w.Code, v)
	}
	if w := e.post("/copy/api/copy", `{"action":"start"}`); w.Code != 409 {
		t.Errorf("a second start: %d", w.Code)
	}
	if w := e.post("/copy/api/settings", input); w.Code != 409 || !strings.Contains(w.Body.String(), "Stop copying to change settings.") {
		t.Errorf("save while on: %d %q", w.Code, w.Body.String())
	}
	status := func() copyView {
		return decode[struct {
			Copy copyView `json:"copy"`
		}](t, e.serve("GET", "/copy/api/status", "")).Copy
	}
	deadline := time.Now().Add(10 * time.Second)
	// The fake's file has no mtime, so it fails.
	for v := status(); v.State != stFailures; v = status() {
		if time.Now().After(deadline) {
			t.Fatalf("status %+v", v)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w := e.post("/copy/api/copy", `{"action":"check"}`); w.Code != 200 {
		t.Errorf("check: %d", w.Code)
	}
	if w := e.post("/copy/api/copy", `{"action":"stop"}`); w.Code != 200 {
		t.Errorf("stop: %d", w.Code)
	}
	e.s.copy.quit()
	if v := status(); v.State != stOff || v.On {
		t.Errorf("after stop: %+v", v)
	}
	got := decode[struct {
		Activity []entry `json:"activity"`
		Seq      int     `json:"activity_seq"`
	}](t, e.serve("GET", "/copy/api/status", ""))
	if len(got.Activity) == 0 || got.Activity[0].Text != "copying stopped" || got.Seq != len(got.Activity) {
		t.Errorf("activity %+v", got)
	}
}

func TestCopyPendingPressDoesNotSurviveRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newCopyEnv(t, fstest.MapFS{})
		var once sync.Once
		wrapSync(t, func(o *engine.SyncOptions) {
			dial := o.Dial
			o.Dial = func(ctx context.Context, endpoint string) (remote.Session, error) {
				once.Do(func() {
					e.c.check()
					e.c.stop()
				})
				return dial(ctx, endpoint)
			}
		})
		if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if e.c.on() {
			t.Fatal("first run did not stop")
		}
		before := e.dialCount()
		if err := e.c.start(e.set, Target{Endpoint: e.set.Address}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := e.dialCount() - before; got != 1 {
			t.Errorf("restart ran %d passes, want exactly 1; pending press replayed", got)
		}
	})
}
