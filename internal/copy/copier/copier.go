// Package copier carries out a pass's downloads and adoptions in the
// destination.
//
// A [Copier] owns the destination for the life of the process. Every file
// operation under the destination goes through an [os.Root] opened on it, so
// a symbolic link in the destination, at any depth, cannot lead a stat, a
// read, a temporary file, a new folder or a rename outside it.
//
// A download goes to a temporary file in the folder of its final path, named
// by [plan.TempName], so the rename never leaves that folder. The temporary
// file is hashed while it is written, its byte count must equal the listed
// size, and it is fsynced, closed, and given the device's mtime. It is
// then renamed over the final path, its folder is fsynced, and only then is
// its state record appended, with its own fsync. So a crash leaves either
// no record or a complete file with its mtime under its final name, and the
// next pass adopts a file whose record was lost. Go cannot fsync a folder
// on Windows, so there the folder is not fsynced, and a crash may lose a
// recorded file's rename. A failure removes the temporary file;
// [Copier.Sweep] removes whatever a crash left behind.
//
// An adoption only reads the local file, and then records it.
//
// The package is named copier, not copy, so that importing it does not
// shadow the builtin copy.
package copier

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/guard"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/plan"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/readonly"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/state"
)

// Copier copies files into one destination and records them in its state.
type Copier struct {
	// Copying, if set, is called as a download writes its temporary file,
	// with the share path, the bytes written so far and the listed size:
	// once with 0 bytes when the download starts, then at most about once a
	// second, and once more when it stops, however it stops. Calls for
	// different files can overlap.
	Copying func(path string, done, size int64)

	root  *os.Root
	state *state.State
	log   *slog.Logger
	now   func() time.Time // the time recorded in a record's at
}

// Open opens dest, whose state st the caller holds open (and so locked),
// for a [Copier]. It changes nothing: [Copier.Sweep] removes what a crash
// left behind, once the caller holds the folder lock ([Copier.Lock]). A nil
// log means slog.Default().
func Open(dest string, st *state.State, log *slog.Logger) (*Copier, error) {
	if log == nil {
		log = slog.Default()
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return nil, fmt.Errorf("open destination: %w", err)
	}
	return &Copier{root: root, state: st, log: log, now: time.Now}, nil
}

// Lock takes the destination's folder lock through the copier's root with
// take, which is state.LockFolder outside tests, so the lock guards the
// folder this copier writes, wherever it now is. The lock lasts until the
// returned file is closed.
func (c *Copier) Lock(take func(*os.Root) (*os.File, error)) (*os.File, error) {
	return take(c.root)
}

// Sweep removes every temporary file a crash or a failed cleanup left
// anywhere under the destination. The caller must hold the folder lock:
// it is what keeps a second writer from removing a running pass's
// temporary files. A folder below the destination that Sweep is not
// allowed to read is skipped with a warning; any other folder that cannot
// be read fails Sweep, since it may hold a leftover.
func (c *Copier) Sweep() error {
	readonly.Check("copier.Sweep")
	if err := removeTemps(c.root, c.log); err != nil {
		return fmt.Errorf("remove leftover temporary files in %s: %w", c.root.Name(), err)
	}
	return nil
}

// removeTemps removes each regular file under root whose name
// [plan.IsTempName] accepts. The walk does not follow symbolic links, and
// nothing else is removed: not a link, not a folder, and not a name in
// another case, which the pass decisions refuse but never wrote.
func removeTemps(root *os.Root, log *slog.Logger) error {
	readonly.Check("copier.removeTemps")
	return fs.WalkDir(rootFS(root), ".", func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			// Sync cannot have written in a folder it may not read,
			// such as a lost+found at the top of a mount.
			if p != "." && errors.Is(err, fs.ErrPermission) {
				log.Warn("skipped a folder that cannot be read while removing leftover temporary files", "folder", p, "reason", err)
				return fs.SkipDir
			}
			return err
		}
		if !de.Type().IsRegular() || !plan.IsTempName(de.Name()) {
			return nil
		}
		if err := root.Remove(filepath.FromSlash(p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

// rootFS returns the file system that [Copier.Sweep] walks. Tests replace it to fail
// reading a folder.
var rootFS = (*os.Root).FS

// Close closes the destination. It does not close the state.
func (c *Copier) Close() error {
	return c.root.Close()
}

// Stat returns the local stat of the share path p, without following a
// symbolic link at p itself, for [plan.Input.Local]. A path that does not
// exist has Exists false; a symbolic link in a parent that leads outside the
// destination is an error.
func (c *Copier) Stat(p string) plan.Local {
	return stat(c.root, p)
}

// Dest is a read-only view of a destination, for a dry run. It can only
// stat; unlike a [Copier] it removes no temporary files and needs no state.
type Dest struct {
	root *os.Root // nil if the destination does not exist
}

// OpenDest opens dest for [Dest.Stat]. A destination that does not exist is
// not created; every path in it then does not exist.
func OpenDest(dest string) (*Dest, error) {
	root, err := os.OpenRoot(dest)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &Dest{}, nil
	case err != nil:
		return nil, fmt.Errorf("open destination: %w", err)
	}
	return &Dest{root: root}, nil
}

// Stat is [Copier.Stat] for the view.
func (d *Dest) Stat(p string) plan.Local {
	if d.root == nil {
		return plan.Local{}
	}
	return stat(d.root, p)
}

// Close closes the view.
func (d *Dest) Close() error {
	if d.root == nil {
		return nil
	}
	return d.root.Close()
}

// stat is [Copier.Stat] under root.
func stat(root *os.Root, p string) plan.Local {
	fi, err := root.Lstat(filepath.FromSlash(p))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return plan.Local{}
	case err != nil:
		return plan.Local{Err: err}
	}
	return plan.Local{Exists: true, Regular: fi.Mode().IsRegular(), Size: fi.Size(), ModTime: fi.ModTime()}
}

// Result is the outcome of one Copy, Replace or Adopt decision.
type Result struct {
	Decision plan.Decision
	// Record is the record appended to the state, with times in UTC. It is
	// the zero Record when Err is set.
	Record state.Record
	// Err says why the file failed. Nothing was recorded for it, and its
	// temporary file was removed. A file that was not started because ctx
	// was done has an Err wrapping ctx's error.
	Err error
	// Elapsed is how long the file took once a worker started it.
	Elapsed time.Duration
}

// maxLosses is how many lost sessions in a row, with no file downloaded
// in between, end a [Copier.Run]. A slow link loses a session now and
// then, and a new one carries on; three in a row, each after up to
// go-smb2's 30-second wait for a packet, mean the device is not delivering
// at all, and the next pass will try again.
const maxLosses = 3

// A redial that fails is tried again after a wait, from retryFirst,
// doubling, to retryMost. While it goes on failing, that is logged at
// most once every retryLogEvery.
const (
	retryFirst    = time.Second
	retryMost     = 30 * time.Second
	retryLogEvery = 5 * time.Minute
)

// Stats counts what a [Copier.Run] met on the way.
type Stats struct {
	// Stalls counts the sessions found lost, each once however many
	// files it cut off; Reconnects those replaced by a new one.
	Stalls, Reconnects int
	// Transfer is the time from the first download's start to the last
	// one's end, every attempt counted, whether it worked or not, and
	// adoptions not, less the time from finding a session lost to having
	// a new one.
	Transfer time.Duration
}

// ErrLost is the cause of a [Copier.Run] that lost its session maxLosses
// times in a row with no file downloaded.
var ErrLost = errors.New("lost the connection to the device")

// Run carries out the Copy, Replace and Adopt decisions in ds, with up to
// workers files at a time (at least one) over the one session sess, and
// calls done with each one's result as soon as that file finishes, so in
// the order files finish. Calls to done never overlap, and Run returns
// after the last. Decisions of other kinds are left out. A failure is in
// its file's result and does not stop the others.
//
// A file that fails because its session was lost ([remote.Lost]), or
// because a session found lost meanwhile was closed, is not a result yet.
// The first worker to find a session lost logs it and calls redial, which
// ends that session and returns a new one; the other workers wait for it,
// then go on over the new session. A redial that fails is tried again,
// after a wait, until one works or ctx is done, however long that takes.
// Each such file gets one more attempt, and its result is the outcome of
// that: a file whose second attempt is cut off again fails. Run ends with
// an error once the server refuses a redial ([remote.Refused]) or maxLosses
// sessions in a row are lost with no file downloaded in between
// ([ErrLost]), which failed redials don't count toward: the other files not
// finished by then, started or not, get no result.
// Calls to redial never overlap.
//
// A Copy, with or without Overwrite, is recorded as copied and a Replace as
// replaced; both rename over whatever is at the path. An Adopt hashes the
// local file and records it as adopted, without a download. It fails if the
// file changed or another file took its path while it was hashed.
//
// Once ctx is done, reads stop, their temporary files are removed and
// nothing is recorded for them, and files not yet started are not started.
// Run returns when every started file has finished, with every file in a
// result. A file already renamed into place is still recorded. Run waits
// for calls on sess to return; as [remote.Session] says, ending the session
// is what bounds a call the server does not answer.
//
// Run returns the lost sessions it met and replaced.
//
// Run must not be called again until it returns.
func (c *Copier) Run(ctx context.Context, sess remote.Session, redial func(context.Context) (remote.Session, error),
	workers int, ds []plan.Decision, done func(Result)) (Stats, error) {
	readonly.Check("copier.Run")
	l := &link{sess: sess, redial: redial, log: c.log}
	for _, d := range ds {
		switch d.Kind {
		case plan.Copy, plan.Replace, plan.Adopt:
			l.jobs = append(l.jobs, job{d: d})
		}
	}
	// mu keeps calls to done from overlapping.
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range min(max(workers, 1), len(l.jobs)) {
		wg.Go(func() {
			// A panic in a download fails that file, as any error does.
			defer guard.Recover(c.log, "copying")
			for {
				j, sess, gen, ok := l.take()
				if !ok {
					return
				}
				var r Result
				start := time.Now()
				if err := guard.Run(c.log, "copying "+j.d.Path, func() error {
					r = c.do(ctx, sess, j.d)
					return nil
				}); err != nil {
					r = Result{Decision: j.d, Err: err}
				}
				if j.d.Kind != plan.Adopt {
					l.downloaded(start, time.Now())
				}
				if !l.finished(ctx, j, gen, r) {
					continue
				}
				func() {
					mu.Lock()
					defer mu.Unlock()
					done(r)
				}()
			}
		})
	}
	wg.Wait()
	l.stats.Transfer = l.last.Sub(l.first)
	for _, o := range l.outages {
		// Nothing may have downloaded after the last one.
		end := o.end
		if l.last.Before(end) {
			end = l.last
		}
		l.stats.Transfer -= max(end.Sub(o.start), 0)
	}
	return l.stats, l.err
}

// job is a decision for [Copier.Run], and whether a lost session already
// cut it off once.
type job struct {
	d     plan.Decision
	again bool
}

// link is the session a [Copier.Run] downloads over, and the files still
// to do.
type link struct {
	redial func(context.Context) (remote.Session, error)
	log    *slog.Logger

	mu   sync.Mutex
	sess remote.Session
	// gen counts the sessions replaced, so a worker can tell whether the
	// one it used is still current.
	gen  int
	jobs []job
	// next is the index of the next job in jobs to start; retry holds jobs
	// to try again, which start first.
	next  int
	retry []job
	// losses counts the sessions lost since a file last downloaded, and
	// redials those redialed in the whole run, however many tries each took.
	losses, redials int
	stats           Stats
	// first and last bound the download attempts.
	first, last time.Time
	outages     []outage
	// err ends the run: no job starts once it is set.
	err error
}

// outage is the time from finding a session lost to the end of its redial.
type outage struct{ start, end time.Time }

// downloaded widens the bounds of the download attempts to one from
// start to end.
func (l *link) downloaded(start, end time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.first.IsZero() || start.Before(l.first) {
		l.first = start
	}
	if end.After(l.last) {
		l.last = end
	}
}

// take returns the next job and the session to do it over, and false once
// there is none or the run has ended.
func (l *link) take() (job, remote.Session, int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return job{}, nil, 0, false
	}
	if len(l.retry) > 0 {
		j := l.retry[0]
		l.retry = l.retry[1:]
		return j, l.sess, l.gen, true
	}
	if l.next >= len(l.jobs) {
		return job{}, nil, 0, false
	}
	l.next++
	return l.jobs[l.next-1], l.sess, l.gen, true
}

// finished reports whether r, the result of j over session gen, is j's
// result. When r failed because gen was lost, or was closed once replaced,
// it replaces the session if
// gen is still the current one, then puts j back to try again over the new
// one, unless this was j's second attempt, and returns false.
func (l *link) finished(ctx context.Context, j job, gen int, r Result) bool {
	if ctx.Err() != nil {
		// After a stop, every file is a result, whatever cut it off.
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Err == nil {
		if j.d.Kind != plan.Adopt {
			l.losses = 0
		}
		return true
	}
	// A session replaced meanwhile was closed, which fails its calls as
	// closed: fs.ErrClosed from a fake or a go-smb2 file. Any other
	// failure is the file's own, whichever session it came from.
	if !remote.Lost(r.Err) && (gen == l.gen || !errors.Is(r.Err, fs.ErrClosed)) {
		return true
	}
	if gen == l.gen {
		l.lost(ctx, j, r.Err)
	}
	switch {
	case j.again:
		return true
	case l.err != nil:
		return false
	}
	l.retry = append(l.retry, job{d: j.d, again: true})
	return false
}

// lost replaces the current session, which cut off j with err, trying
// until it can or ctx is done, or ends the run. The caller holds l.mu, so
// the other workers wait for the new session.
func (l *link) lost(ctx context.Context, j job, err error) {
	l.gen++
	l.stats.Stalls++
	if l.losses++; l.losses >= maxLosses {
		l.err = fmt.Errorf("%w %d times in a row with no file copied: %w", ErrLost, l.losses, err)
		// End the session, as redial would, so the calls other workers
		// still wait on return and Run can end.
		l.sess.Close()
		return
	}
	l.redials++
	var got int64
	if s, ok := errors.AsType[*stoppedError](err); ok {
		got = s.got
	}
	l.log.Warn("connection lost; reconnecting", "path", j.d.Path, "bytes", got, "size", j.d.Size, "reconnect", l.redials, "error", err)
	start := time.Now()
	defer func() { l.outages = append(l.outages, outage{start, time.Now()}) }()
	wait := retryFirst
	var logged time.Time
	for tries := 1; ; tries++ {
		sess, err := l.redial(ctx)
		if err == nil {
			l.sess = sess
			l.stats.Reconnects++
			if tries > 1 {
				l.log.Info("reconnected", "reconnect", l.redials, "tries", tries, "elapsed", time.Since(start).Round(time.Millisecond))
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		if remote.Refused(err) {
			l.err = err
			return
		}
		if tries == 1 || time.Since(logged) >= retryLogEvery {
			logged = time.Now()
			l.log.Warn("reconnect failed; trying again", "reconnect", l.redials, "tries", tries,
				"elapsed", time.Since(start).Round(time.Millisecond), "wait", wait, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMost)
	}
}

// do carries out one decision.
func (c *Copier) do(ctx context.Context, sess remote.Session, d plan.Decision) (r Result) {
	r = Result{Decision: d}
	if err := ctx.Err(); err != nil {
		r.Err = fmt.Errorf("not started: %w", err)
		return r
	}
	start := time.Now()
	defer func() { r.Elapsed = time.Since(start) }()
	switch d.Kind {
	case plan.Adopt:
		r.Record, r.Err = c.adopt(ctx, d)
	case plan.Replace:
		r.Record, r.Err = c.download(ctx, sess, d, state.Replaced)
	default:
		r.Record, r.Err = c.download(ctx, sess, d, state.Copied)
	}
	return r
}
