package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zmerlynn/seestar-wormhole/internal/cloud/cloudhttp"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/copier"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/engine"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/guard"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/plan"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/state"
	"github.com/zmerlynn/seestar-wormhole/internal/diagnostic"
	"github.com/zmerlynn/seestar-wormhole/internal/landiscovery"
)

// The copy loop's options that Settings doesn't hold are the CLI's
// defaults.
const (
	readyAge     = 2 * time.Minute
	firstPassAge = 10 * time.Minute
)

// runSync runs a copy or a preview; tests replace it.
var runSync = engine.RunSync

// The Copy tab's states, as the page names them.
const (
	stOff         = "off"
	stConnecting  = "connecting"
	stListing     = "listing"
	stCopying     = "copying"
	stUpToDate    = "uptodate"    // waiting after a pass with no failures
	stFailures    = "failures"    // waiting after a pass with failed files
	stListFail    = "listfail"    // waiting after a listing failed, or a pass skipped for a busy folder
	stUnreachable = "unreachable" // waiting after the connection failed
	stStopping    = "stopping"
	stStopped     = "stopped" // stopped during a pass's downloads
	stInUse       = "inuse"
	stCantWrite   = "cantwrite" // the loop ended with an error, other than the lock
	stDone        = "done"      // a copy once ended after its check
)

// checkReach is what to check when the telescope can't be reached: on
// this network, the telescope; through Telescope Network, the connection.
func checkReach(lan bool) string {
	if lan {
		return "Check that the telescope is on and on this computer's network."
	}
	return "Check the connection and telescope status on the Connection tab."
}

// otherAnswered words a connect that failed because another telescope
// answered where the saved one was expected: its title, and the text's
// sentence naming both, before what to do. name names the saved one; nil
// is "Seestar". ok is false for any other failure. A telescope is named
// only by a valid serial, and its model capped, so the text stays within
// the 4096-byte message budget the account's selection errors keep.
func otherAnswered(err error, name func(Target) string) (title, what string, ok bool) {
	e, ok := errors.AsType[*landiscovery.OtherTelescopeError](err)
	if !ok {
		return "", "", false
	}
	expected := "Seestar"
	if name != nil && cloudhttp.ValidSerial(e.Serial) {
		expected = name(Target{Serial: e.Serial})
	}
	if e.Other == nil {
		return "Too many addresses answered the scan.", "The scan couldn't safely choose an address for " + expected + ".", true
	}
	other := "another telescope"
	if cloudhttp.ValidSerial(e.Other.Serial) {
		other = cloudhttp.Device{Serial: e.Other.Serial, Model: e.Other.Model}.DisplayName()
	}
	return "Another telescope answered at " + e.Address.String() + ".", "Expected " + expected + ", but " + other + " answered there.", true
}

// pickTelescope is what to do once another telescope answered.
const pickTelescope = "Pick the telescope in Connection and Save"

// errBusy is a start while copying is on or stopping, or the app quitting.
var errBusy = errors.New("copying is already on")

// errOtherTelescope ends copying once its target is another telescope.
var errOtherTelescope = errors.New("the connection now reaches another telescope")

// controller runs the copy loop, at most one at a time, and keeps its
// status. Its mutex is never held while waiting on the engine, the disk,
// the network or the log.
type controller struct {
	parent   context.Context
	stateDir string       // the default history folder
	log      *slog.Logger // the loop's: it also feeds activity
	activity *activity
	// dial opens a pass's session; tests replace it.
	dial func(ctx context.Context, t Target) (remote.Session, error)
	// target, if set, is where the telescope is now, which each pass
	// follows while it is the telescope copying started for: a [Mount]'s.
	target func() (Target, error)
	// admit, if set, is the server's admission, which a pass holds only
	// while it marks itself started: it starts either before a change of
	// target checks for a pass, which then refuses, or after that change
	// has committed, and then follows the target the change left.
	admit *sync.Mutex
	// admitting, if set, runs as a pass is about to take admit; tests
	// hold a change of target there.
	admitting func()
	// rep, if set, reports each pass and how the loop ended: a [Mount]'s.
	rep *reporter
	// name, if set, names a target's telescope: a [Mount]'s.
	name func(Target) string

	mu       sync.Mutex
	cancel   context.CancelFunc // nil when no loop runs
	done     chan struct{}      // closed when the loop has returned
	stopping bool
	quitting bool
	bound    Target // the loop's target, which a pass follows
	pass     bool   // a pass has dialed, or is dialing, and is not done or waiting to dial again
	ended    error  // why the loop ended itself, if it did
	// checkNow is the loop's Check now, which holds one press: each
	// start makes its own, so a press never outlives its loop.
	checkNow chan struct{}
	st       status
}

// status is the loop's state, for the page.
type status struct {
	state    string
	endpoint string
	folder   string
	interval time.Duration
	once     bool   // the loop ends after one pass
	contact  string // the last contact: "", "connecting", "ok" or "err"

	// The current pass.
	unreachable   bool  // its connection failed
	reachErr      error // and why
	folders       int
	listed        string // the folder being listed
	files         int    // planned downloads, or while listing those so far
	bytes         int64
	finished      int   // downloads finished, copied or failed
	finishedBytes int64 // bytes of those copied
	adopted       int
	flight        map[string][2]int64 // done and size of each download running
	copyStart     time.Time
	meter         meter

	last    *engine.Summary // the last pass that listed the share
	passErr error           // why the last pass failed before copying
	next    time.Time       // the next pass's start, while waiting
	outcome string          // how a copy once's pass ended, as a waiting state

	// A stop during downloads.
	stopCopied, stopDiscarded int
	wasCopying                bool

	startErr error // why the loop couldn't start, or go on
}

func newController(parent context.Context, stateDir string, log *slog.Logger, dial func(context.Context, Target) (remote.Session, error)) *controller {
	act := &activity{}
	return &controller{
		parent: parent, stateDir: stateDir, activity: act,
		log:  slog.New(withReasons{newTee(log.Handler(), act, "copy")}),
		dial: dial,
		st:   status{state: stOff},
	}
}

// start turns copying on with set at t, which the loop keeps for its
// life; each pass follows t's telescope to where it is now.
func (c *controller) start(set Settings, t Target) error {
	sel, err := selector(set)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.done != nil || c.quitting {
		c.mu.Unlock()
		return errBusy
	}
	ctx, cancel := context.WithCancel(c.parent)
	// Copying is one run for the scan on this network, every pass of it.
	ctx = landiscovery.WithRun(ctx, &landiscovery.Run{})
	done := make(chan struct{})
	c.cancel, c.done, c.stopping = cancel, done, false
	c.bound, c.pass, c.ended = t, false, nil
	c.checkNow = make(chan struct{}, 1)
	interval := time.Duration(set.IntervalMinutes) * time.Minute
	c.st = status{state: stConnecting, endpoint: set.Address, folder: set.Folder, interval: interval, once: set.Once, contact: c.st.contact, last: c.st.last}
	o := engine.SyncOptions{
		Endpoint: t.Endpoint, Dest: set.Folder, StateDir: set.historyDir(c.stateDir), Selector: sel, Interval: interval, Once: set.Once,
		ReadyAge: readyAge, FirstPassAge: firstPassAge, Workers: set.FilesAtOnce,
		Dial: c.dialPass, Hooks: c.hooks(ctx), CheckNow: c.checkNow, Recreate: true,
	}
	c.mu.Unlock()
	c.log.Info("copying started", t.logKeys()...)
	// The loop is over, and done closes, on every exit, a recovered panic's
	// included, so Quit and the next start never wait on a dead loop.
	go func() {
		defer func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.cancel, c.done = nil, nil
			close(done)
		}()
		defer guard.Recover(c.log, "copying")
		defer cancel()
		err := guard.Run(c.log, "copying", func() error { return c.run(ctx, cancel, o) })
		cancel()
		c.finish(err)
	}()
	return nil
}

// run runs the loop in its own goroutine, sampling its progress each
// second, and returns once the loop has, even if sampling panics.
func (c *controller) run(ctx context.Context, cancel context.CancelFunc, o engine.SyncOptions) error {
	ran := make(chan error, 1)
	go func() {
		ran <- guard.Run(c.log, "copying", func() error { return runSync(ctx, o, c.log) })
	}()
	joined := false
	defer func() {
		if !joined {
			cancel()
			<-ran
		}
	}()
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	for {
		select {
		case <-ticks.C:
			c.sample(time.Now())
		case err := <-ran:
			joined = true
			return err
		}
	}
}

// selector is the CLI's selection for set's patterns.
func selector(set Settings) (engine.Selector, error) {
	excludes := set.Excludes
	if set.SkipBuiltIn {
		excludes = append(append([]string{}, engine.DefaultExcludes...), excludes...)
	}
	var sel engine.Selector
	for _, list := range []struct {
		in  []string
		out *[]engine.Pattern
	}{{excludes, &sel.Excludes}, {set.Includes, &sel.Includes}} {
		for _, s := range list.in {
			p, err := engine.ParsePattern(s)
			if err != nil {
				return engine.Selector{}, fmt.Errorf("pattern %q: %w", s, err)
			}
			*list.out = append(*list.out, p)
		}
	}
	return sel, nil
}

// moved follows a change of where the telescope is: a copy once that
// couldn't reach or read it was told so about where it was, so copying
// shows as off instead, with no contact.
func (c *controller) moved() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.state == stDone && (c.st.outcome == stUnreachable || c.st.outcome == stListFail) {
		c.st.state, c.st.contact = stOff, ""
	}
}

// finish records how the loop ended.
func (c *controller) finish(err error) {
	c.mu.Lock()
	st := &c.st
	c.pass = false
	if c.ended != nil {
		err = c.ended
	}
	switch {
	case errors.Is(err, state.ErrLocked), errors.Is(err, state.ErrFolderLocked):
		st.state = stInUse
	case st.state == stDone && !c.stopping:
		// A copy once's check ended the loop; the state words how,
		// failed files included.
		err = nil
	case err != nil:
		st.state, st.startErr = stCantWrite, err
	case c.stopping && st.wasCopying:
		st.state = stStopped
	default:
		st.state = stOff
	}
	// A loop that ended with an error, other than by Stop or the app
	// quitting, couldn't open its folder or history, or found another
	// telescope. Its outcome is numbered here and reported once c.mu is
	// released.
	var ended []Outcome
	if err != nil && !c.stopping && c.parent.Err() == nil {
		o := Outcome{Source: diagnostic.SourceCopy, Op: diagnostic.OpOpen, Err: classified(err), Seq: c.rep.next()}
		if errors.Is(err, errOtherTelescope) {
			o.Op, o.Err = diagnostic.OpOtherTelescope, err
		}
		ended = append(ended, o)
	}
	c.mu.Unlock()
	c.rep.send(ended...)
	if err != nil {
		c.log.Error("copying stopped", "err", err)
	} else {
		c.log.Info("copying stopped")
	}
}

// stop turns copying off: the loop's context ends, which discards the
// files in flight. The state stays "stopping" until the loop returns.
func (c *controller) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel == nil || c.stopping {
		return
	}
	c.stopping = true
	st := &c.st
	st.wasCopying = st.state == stCopying
	st.state = stStopping
	c.cancel()
}

// check starts the next pass now if the loop is waiting for it, or as
// soon as the running pass ends. Presses before then are one press; one
// while copying is off, stopping or quitting does nothing.
func (c *controller) check() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done == nil || c.stopping || c.quitting {
		return
	}
	select {
	case c.checkNow <- struct{}{}:
	default:
	}
}

// quit stops copying for good and waits for the loop to return.
func (c *controller) quit() {
	c.mu.Lock()
	c.quitting = true
	if c.cancel != nil {
		c.cancel()
	}
	done := c.done
	c.mu.Unlock()
	if done != nil {
		<-done
	}
}

// on reports whether copying is on, or still stopping.
func (c *controller) on() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done != nil
}

// passing reports whether a pass has dialed, or is dialing, and is not
// done or waiting to dial again: a change of target must wait for it.
func (c *controller) passing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done != nil && c.pass
}

// dialPass opens a pass's session, which starts the pass, at the target's
// endpoint now. A session that replaces one the pass lost while it copies
// ([engine.Reconnecting]) changes only the contact, and the pass goes on
// showing its copying. While such a dial fails and is tried again, the
// contact stays "connecting", and between the tries a change of target is
// let through: Connect may be what brings the telescope back.
//
// Locks are taken in this order: admit, then c.mu, as everywhere in the
// server. admit is released before the target is asked and the session
// dialed, and nothing that ends a pass takes it.
func (c *controller) dialPass(ctx context.Context, endpoint string) (remote.Session, error) {
	again := engine.Reconnecting(ctx)
	if c.admit != nil {
		if c.admitting != nil {
			c.admitting()
		}
		c.admit.Lock()
	}
	c.mu.Lock()
	st := &c.st
	// From here a change of target is refused until the pass is done, or
	// waits to dial again. A change admitted before this has committed, as
	// admit was held until it had, so the target followed below is the one
	// the session reaches.
	c.pass = true
	if ctx.Err() == nil {
		if !again {
			last, contact := st.last, st.contact
			*st = status{state: stConnecting, endpoint: st.endpoint, folder: st.folder, interval: st.interval, once: st.once, last: last, contact: contact}
		}
		st.contact = "connecting"
	}
	c.mu.Unlock()
	if c.admit != nil {
		c.admit.Unlock()
	}
	t, err := c.follow(endpoint)
	var sess remote.Session
	if err == nil {
		// On this network, the dial waits out macOS's Local Network prompt.
		dial := func(ctx context.Context) (remote.Session, error) { return c.dial(ctx, t) }
		c.mu.Lock()
		lan := c.bound.onLAN()
		c.mu.Unlock()
		if lan {
			sess, err = retryLAN(ctx, localNetworkRetry, dial)
		} else {
			sess, err = dial(ctx)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failed := err
	if ctx.Err() != nil {
		// A redial cut off for taking too long failed like any other;
		// otherwise the pass was stopped.
		failed = context.Cause(ctx)
		if !again || !errors.Is(failed, context.DeadlineExceeded) {
			return sess, err
		}
	}
	switch {
	case failed != nil:
		st.unreachable, st.reachErr = true, failed
		if again {
			c.pass = false
		} else {
			st.contact = "err"
		}
	case again:
		st.unreachable, st.reachErr, st.contact = false, nil, "ok"
	default:
		st.state, st.contact = stListing, "ok"
	}
	return sess, err
}

// follow is the target a pass dials: the target's now, while it reaches
// the telescope copying started for. Once it reaches another, the loop
// ends, and copying must be started again for that telescope. Without a
// target, it is endpoint on this network.
func (c *controller) follow(endpoint string) (Target, error) {
	if c.target == nil {
		return Target{Endpoint: endpoint}, nil
	}
	now, err := c.target()
	if err != nil {
		return Target{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.bound.sameTelescope(now) {
		c.ended = errOtherTelescope
		c.cancel()
		return Target{}, errOtherTelescope
	}
	c.bound, c.st.endpoint = now, now.Endpoint
	return now, nil
}

// hooks turns the engine's calls into the status. Calls after ctx is
// done, from a stopped pass, change only the stop's counts.
func (c *controller) hooks(ctx context.Context) engine.Hooks {
	return engine.Hooks{
		Listed: func(p string, n int) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if ctx.Err() == nil {
				c.st.state, c.st.folders, c.st.listed = stListing, n, p
			}
		},
		ToCopy: func(files int, bytes int64) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if ctx.Err() == nil {
				c.st.files, c.st.bytes = files, bytes
			}
		},
		Planned: func(files int, bytes int64) {
			c.mu.Lock()
			defer c.mu.Unlock()
			st := &c.st
			st.files, st.bytes, st.listed = files, bytes, ""
			if files > 0 && ctx.Err() == nil {
				now := time.Now()
				st.state, st.copyStart = stCopying, now
				st.flight = map[string][2]int64{}
				st.meter = meter{}
				st.meter.add(now, 0)
			}
		},
		Copying: func(p string, done, size int64) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.st.flight != nil {
				c.st.flight[p] = [2]int64{done, size}
			}
		},
		Done: func(r copier.Result) {
			c.mu.Lock()
			defer c.mu.Unlock()
			st := &c.st
			_, started := st.flight[r.Decision.Path]
			delete(st.flight, r.Decision.Path)
			if started && r.Err != nil && ctx.Err() != nil {
				st.stopDiscarded++
			}
			switch {
			case r.Decision.Kind != plan.Copy && r.Decision.Kind != plan.Replace:
				if r.Err == nil {
					st.adopted++
				}
			case r.Err == nil:
				st.finished++
				st.finishedBytes += r.Record.Size
			default:
				st.finished++
			}
		},
		PassDone: func(sum engine.Summary) {
			c.mu.Lock()
			st := &c.st
			st.flight, c.pass = nil, false
			if ctx.Err() != nil {
				// A stopped pass neither fails nor clears.
				st.stopCopied = sum.Copied + sum.Replaced
				c.mu.Unlock()
				return
			}
			st.next = time.Now().Add(st.interval)
			st.passErr = sum.Err
			switch {
			case errors.Is(sum.Err, state.ErrFolderLocked):
				st.state = stListFail
			case sum.Err != nil && st.unreachable:
				st.state, st.contact = stUnreachable, "err"
			case errors.Is(sum.Err, copier.ErrLost):
				// The telescope kept dropping the connection mid-copy.
				st.state, st.reachErr = stUnreachable, sum.Err
			case sum.Err != nil:
				st.state = stListFail
			case len(sum.Failed) > 0:
				st.last, st.state = &sum, stFailures
			default:
				st.last, st.state = &sum, stUpToDate
			}
			if st.once {
				st.outcome, st.state = st.state, stDone
			}
			// The outcome is numbered here and reported once c.mu is
			// released.
			seq := c.rep.next()
			c.mu.Unlock()
			c.rep.send(passOutcomes(sum, seq)...)
		},
	}
}

// sample adds the bytes copied so far to the speed meter, while copying.
func (c *controller) sample(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.state == stCopying {
		c.st.meter.add(now, c.st.copied())
	}
}

// copied is the bytes the pass has copied so far, in flight or done.
func (st *status) copied() int64 {
	n := st.finishedBytes
	for _, f := range st.flight {
		n += f[0]
	}
	return n
}

// speedWindow is how far back the speed is averaged; time left shows only
// after copying this long. minSpeed is the speed below which time left is
// hidden.
const (
	speedWindow = 10 * time.Second
	minSpeed    = 100e3 // bytes a second
)

// meter keeps the samples of the last speedWindow, and the one before.
type meter struct {
	samples []sample
}

type sample struct {
	t     time.Time
	bytes int64
}

func (m *meter) add(t time.Time, bytes int64) {
	m.samples = append(m.samples, sample{t, bytes})
	for len(m.samples) > 2 && !m.samples[1].t.After(t.Add(-speedWindow)) {
		m.samples = m.samples[1:]
	}
}

// speed is the bytes a second over the samples kept; ok is false before
// there are two.
func (m *meter) speed() (float64, bool) {
	if len(m.samples) < 2 {
		return 0, false
	}
	first, last := m.samples[0], m.samples[len(m.samples)-1]
	dt := last.t.Sub(first.t).Seconds()
	if dt <= 0 {
		return 0, false
	}
	return float64(last.bytes-first.bytes) / dt, true
}

// timeLeft words the time to copy remaining bytes at speed, once copying
// has run for speedWindow and only while speed is at least minSpeed.
func timeLeft(copying time.Duration, speed float64, remaining int64) string {
	if copying < speedWindow || speed < minSpeed {
		return ""
	}
	secs := float64(remaining) / speed
	if secs < 60 {
		return "Less than a minute left"
	}
	m := int(math.Round(secs / 60))
	switch {
	case m < 60:
		return fmt.Sprintf("About %d min left", m)
	case m%60 == 0:
		return fmt.Sprintf("About %d h left", m/60)
	default:
		return fmt.Sprintf("About %d h %d min left", m/60, m%60)
	}
}

// copyView is the Copy tab's state and its text, for the page.
type copyView struct {
	State    string        `json:"state"`
	On       bool          `json:"on"`                // copying is on or stopping: Settings are locked
	Waiting  bool          `json:"waiting,omitempty"` // copying waits to start as the app opens: Settings are locked
	Chip     string        `json:"chip"`
	Contact  string        `json:"contact"`
	Title    string        `json:"title"`
	Text     string        `json:"text,omitempty"`
	Path     string        `json:"path,omitempty"` // what is being looked at
	ToCopy   string        `json:"tocopy,omitempty"`
	Summary  string        `json:"summary,omitempty"`
	Settling string        `json:"settling,omitempty"`
	Notice   string        `json:"notice,omitempty"`
	Failed   []failure     `json:"failed,omitempty"`
	Progress *progressView `json:"progress,omitempty"`
	Preview  *previewView  `json:"preview,omitempty"`
}

type failure struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type progressView struct {
	Done   int64    `json:"done"` // the bar's value and max
	Total  int64    `json:"total"`
	Bytes  string   `json:"bytes"`
	Speed  string   `json:"speed,omitempty"`
	Left   string   `json:"left,omitempty"`
	Found  string   `json:"found,omitempty"`
	Flight []flight `json:"flight"`
}

type flight struct {
	Path    string `json:"path"`
	Percent int    `json:"percent"`
}

// view is the status as the page shows it at now.
func (c *controller) view(now time.Time) copyView {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := &c.st
	v := copyView{State: st.state, On: c.done != nil, Contact: st.contact}
	at := func(t time.Time) string { return t.Local().Format("15:04") }
	switch st.state {
	case stOff:
		v.Title = "Copying is off."
	case stConnecting:
		v.Title = "Connecting to " + st.endpoint + "…"
	case stListing:
		v.Title = "Looking for new files…"
		if st.folders > 0 {
			v.Title += " " + count(st.folders, "folder", "folders") + " checked."
		}
		v.Path = listingLine(st.listed)
		v.ToCopy = toCopyLine(st.files, st.bytes)
	case stCopying:
		v.Title = fmt.Sprintf("Copying %d of %s", min(st.finished+len(st.flight), st.files), count(st.files, "file", "files"))
		v.Progress = st.progress(now)
	case stUpToDate:
		v.Title = "Up to date. Next check at " + at(st.next) + "."
	case stFailures:
		n := len(st.last.Failed)
		v.Title = "Check finished with " + count(n, "file", "files") + " not copied. Next check at " + at(st.next) + "."
		v.Notice = count(n, "file", "files") + " couldn't be copied. They'll be tried again at the next check."
		if n == 1 {
			v.Notice = "1 file couldn't be copied. It will be tried again at the next check."
		}
		for _, f := range st.last.Failed {
			v.Failed = append(v.Failed, failure{f.Path, f.Reason})
		}
	case stListFail:
		v.Title = "Couldn't read " + unread(st.passErr) + "."
		if errors.Is(st.passErr, state.ErrFolderLocked) {
			// A pass after the first was skipped.
			v.Title = "Another copy or delete is using this folder."
		}
		v.Text = "No files were copied. Trying again at " + at(st.next) + "."
	case stUnreachable:
		if title, what, ok := otherAnswered(st.reachErr, c.name); ok {
			v.Title = title
			v.Text = "Trying again at " + at(st.next) + ". " + what + " Copying stays on and keeps trying. To switch telescopes, stop copying, then pick the telescope in Connection and Save."
			break
		}
		v.Title = "Can't reach the telescope at " + st.endpoint + "."
		v.Text = "Trying again at " + at(st.next) + ". " + checkReach(c.bound.onLAN()) + " Copying stays on and keeps trying."
		if c.bound.onLAN() {
			v.Text += LocalNetworkHint(hostOS, st.reachErr)
		}
	case stDone:
		const once = " Checked once; copying is off."
		switch st.outcome {
		case stUnreachable:
			if title, what, ok := otherAnswered(st.reachErr, c.name); ok {
				v.Title = title + once
				v.Text = what + " " + pickTelescope + "."
				break
			}
			v.Title = "Can't reach the telescope at " + st.endpoint + "." + once
			v.Text = checkReach(c.bound.onLAN())
			if c.bound.onLAN() {
				v.Text += LocalNetworkHint(hostOS, st.reachErr)
			}
		case stListFail:
			v.Title = "Couldn't read " + unread(st.passErr) + "." + once
			v.Text = "No files were copied."
		case stFailures:
			n := len(st.last.Failed)
			v.Title = "Check finished with " + count(n, "file", "files") + " not copied." + once
			v.Notice = count(n, "file", "files") + " couldn't be copied. Start copying to try them again."
			if n == 1 {
				v.Notice = "1 file couldn't be copied. Start copying to try it again."
			}
			for _, f := range st.last.Failed {
				v.Failed = append(v.Failed, failure{f.Path, f.Reason})
			}
		default:
			v.Title = "Up to date." + once
		}
	case stStopping:
		v.Title = "Stopping…"
	case stStopped:
		v.Title = "Stopped."
		var parts []string
		if st.stopCopied > 0 {
			parts = append(parts, count(st.stopCopied, "file was", "files were")+" copied.")
		}
		if n := st.stopDiscarded; n == 1 {
			parts = append(parts, "The 1 in progress was discarded and will be copied next time.")
		} else if n > 1 {
			parts = append(parts, fmt.Sprintf("The %d in progress were discarded and will be copied next time.", n))
		}
		v.Text = strings.Join(parts, " ")
	case stInUse:
		v.Title = "Another copy or delete is using this folder."
		v.Text = "It's in another seestar-wormhole window, or a seestar-wormhole-cli sync or delete. Stop it, then start copying here."
	case stCantWrite:
		// Only a refused write in the folder names it as the cause.
		switch {
		case errors.Is(st.startErr, fs.ErrPermission) && inFolder(st.startErr, st.folder):
			v.Title = "Can't write to " + st.folder + ": " + reason(st.startErr) + "."
			v.Text = "Choose a writable folder with Change…, then start copying."
		case errors.Is(st.startErr, errOtherTelescope):
			v.Title = "Copying stopped: " + st.startErr.Error() + "."
			v.Text = "Start copying again to copy from it."
		default:
			v.Title = "Couldn't start copying: " + st.startErr.Error() + "."
			v.Text = "Fix the problem, then start copying."
		}
	}
	checked := st.state == stUpToDate || st.state == stFailures
	onceChecked := st.state == stDone && (st.outcome == stUpToDate || st.outcome == stFailures)
	if (checked || onceChecked || st.state == stOff) && st.last != nil {
		v.Summary = summaryLine(*st.last)
	}
	if checked && st.last.Waiting > 0 {
		v.Settling = count(st.last.Waiting, "new file is", "new files are") + " still being written. They'll be copied on a later check."
	}
	if onceChecked && st.last.Waiting > 0 {
		v.Settling = count(st.last.Waiting, "new file is", "new files are") + " still being written. Start copying again in a few minutes to copy them."
	}
	// The chip shows only while copying runs: a pass, or the wait for the
	// next one. Copying off, or a copy once that ended, has none.
	switch {
	case st.state == stConnecting || st.state == stListing || st.state == stCopying:
		v.Chip = "Copying"
	case st.state == stUpToDate:
		v.Chip = "Up to date"
	case st.state == stFailures:
		v.Chip = count(len(st.last.Failed), "file", "files") + " not copied"
	case v.On:
		v.Chip = "Copying is on"
	}
	return v
}

func (st *status) progress(now time.Time) *progressView {
	done := st.copied()
	p := &progressView{Done: done, Total: max(st.bytes, 1), Bytes: size(float64(done)) + " of " + size(float64(st.bytes)), Flight: []flight{}}
	// A failed download's bytes leave the count, so the speed can drop
	// below zero for a while; it is hidden then.
	if speed, ok := st.meter.speed(); ok && speed > 0 {
		p.Speed = size(speed) + "/s"
		p.Left = timeLeft(now.Sub(st.copyStart), speed, st.bytes-done)
	}
	if st.adopted > 0 {
		p.Found = fmt.Sprintf("Found already in your folder: %d", st.adopted)
	}
	for path, f := range st.flight {
		pct := 100
		if f[1] > 0 {
			pct = int(f[0] * 100 / f[1])
		}
		p.Flight = append(p.Flight, flight{path, pct})
	}
	slices.SortFunc(p.Flight, func(a, b flight) int { return strings.Compare(a.Path, b.Path) })
	return p
}

// inFolder reports whether err's path is folder or inside it.
func inFolder(err error, folder string) bool {
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return false
	}
	rel, err := filepath.Rel(folder, pe.Path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// unread names the folder a failed listing couldn't read.
func unread(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) && pe.Path != "" && pe.Path != "." {
		return strings.ReplaceAll(pe.Path, `\`, "/")
	}
	return "the telescope's files"
}

// summaryLine words a pass's counts.
func summaryLine(s engine.Summary) string {
	var parts []string
	if n := s.Copied + s.Replaced; n == 0 {
		parts = append(parts, "No files were copied.")
	} else {
		parts = append(parts, fmt.Sprintf("Copied %s (%s) in %s.", count(n, "file", "files"), size(float64(s.Bytes)), elapsed(s.Elapsed)))
	}
	if n := s.Adopted; n > 0 {
		parts = append(parts, count(n, "was", "were")+" already in your folder.")
	}
	if n := s.Replaced; n > 0 {
		parts = append(parts, count(n, "changed on the telescope and was", "changed on the telescope and were")+" copied again.")
	}
	if n := s.Waiting; n > 0 {
		parts = append(parts, count(n, "is", "are")+" still being written.")
	}
	if n := len(s.Failed); n > 0 {
		parts = append(parts, fmt.Sprintf("%d failed.", n))
	}
	return strings.Join(parts, " ")
}

// listingLine words the folder being listed, if any, for the line under a
// stage's title. The title alone is announced.
func listingLine(folder string) string {
	if folder == "" {
		return ""
	}
	return "Listing " + folder + "…"
}

// toCopyLine words what a listing has found to copy so far, for the line
// under a stage's title.
func toCopyLine(files int, bytes int64) string {
	if files == 0 {
		return "Nothing to copy so far"
	}
	return num(files) + " to copy so far (" + size(float64(bytes)) + ")"
}

// count is n with the singular or plural words after it.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// size words a byte count in decimal units, with one decimal below 100.
func size(n float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for n >= 1000 && i < len(units)-1 {
		n /= 1000
		i++
	}
	switch {
	case i == 0:
		return fmt.Sprintf("%d B", int64(n))
	case n < 100:
		return fmt.Sprintf("%.1f %s", n, units[i])
	default:
		return fmt.Sprintf("%.0f %s", n, units[i])
	}
}

// elapsed words a pass's duration: "2 min 31 s".
func elapsed(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 1:
		return "less than a second"
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return fmt.Sprintf("%d min %d s", s/60, s%60)
	default:
		return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
	}
}
