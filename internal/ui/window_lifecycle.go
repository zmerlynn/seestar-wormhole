package ui

import (
	"context"
	"strconv"
	"time"
)

// Keep native calls at one boundary so headless tests exercise the callbacks
// and worker used by the actual presenter.
type windowActions struct {
	run                           func() error
	setURL                        func(string)
	exec                          func(string)
	quit, unminimise, show, focus func()
}
type windowCallbacks struct {
	shouldQuit        func() bool
	shutdown, started func()
	closing           func(cancel func())
	endSession        func(uint32, uintptr) (uintptr, bool)
}

// windowShell is what the window asks the app of the shell page it shows:
// whether the shell asked for its tabs since a time, waiting briefly for
// it to; the ask to quit for a close, pending or fresh, or none when the
// shell isn't there to ask; waiting while the shell answers it, whether
// the window quits; and, waiting briefly for a fresh ask, whether the
// shell said there is nothing to ask.
type windowShell struct {
	live   func(time.Time) bool
	ask    func() (id int64, fresh bool)
	settle func(ctx context.Context, id int64) bool
	judged func(id int64, fresh bool) bool
}

type windowShellKey struct{}

// shellOf is the shell of the window under ctx; nil when the run has
// none, as the tagged GUI fixture's.
func shellOf(ctx context.Context) *windowShell {
	s, _ := ctx.Value(windowShellKey{}).(*windowShell)
	return s
}

// confirmQuitJS is the ask numbered id for the shell to quit, which
// confirms first while a tab copies or has unsaved edits.
func confirmQuitJS(id int64) string {
	return "typeof confirmQuit === 'function' && confirmQuit(" + strconv.FormatInt(id, 10) + ")"
}

func runWindow(ctx context.Context, url string, quit func(), activate <-chan struct{}, create func(windowCallbacks) windowActions) error {
	started, returned := make(chan struct{}, 1), make(chan struct{})
	shutdown := func() { quit(); <-ctx.Done() }
	shell := shellOf(ctx)
	var actions windowActions
	// ask asks the shell whether to quit, when it is there to: it says
	// nothing is copying or unsaved, and the window quits, or shows its
	// confirmation for as long as the user likes, which quits or doesn't.
	// A shell that doesn't answer soon, or stops showing it, as one that
	// crashed, reloaded or was navigated away, doesn't hold quitting up.
	// A close while one is asked is the same ask. It is the ask's number,
	// 0 when the shell isn't asked, and whether it was asked just now.
	ask := func() (int64, bool) {
		if ctx.Err() != nil || shell == nil || shell.ask == nil || shell.settle == nil || actions.exec == nil {
			return 0, false
		}
		id, fresh := shell.ask()
		if id != 0 && fresh {
			actions.exec(confirmQuitJS(id))
			go func() {
				if shell.settle(ctx, id) {
					quit()
				}
			}()
		}
		return id, fresh
	}
	callbacks := windowCallbacks{
		// A quit refused here is refused to whoever asked it, as an Apple
		// event, or logging out, which then stops, so it waits briefly for
		// the shell to say there is nothing to ask: then it quits at once.
		// Otherwise it is refused, and the ask goes on as a close's does.
		// Only a fresh ask is waited on: the wait may hold up the shell's
		// answer, as on Windows, so quits queued behind it each waiting
		// could outlast the time it has to answer. One already asked is
		// refused at once, unless the shell already said it was clean.
		shouldQuit: func() bool {
			if id, fresh := ask(); id != 0 && (shell.judged == nil || !shell.judged(id, fresh)) {
				return false
			}
			quit()
			return true
		},
		shutdown: shutdown,
		started: func() {
			select {
			case started <- struct{}{}:
			default:
			}
		},
		closing: func(cancel func()) {
			if ctx.Err() == nil {
				cancel()
				if id, _ := ask(); id == 0 {
					quit()
				}
			}
		},
		endSession: func(msg uint32, confirmed uintptr) (uintptr, bool) {
			const wmEndSession = 0x0016
			if msg != wmEndSession {
				return 0, false
			}
			if confirmed != 0 {
				shutdown()
			}
			// A canceled session end must never reach Wails' unconditional App.Quit.
			return 0, true
		},
	}
	actions = create(callbacks)
	go func() {
		select {
		case <-returned:
			return
		case <-started:
		}
		for {
			select {
			case <-returned:
				return
			case <-ctx.Done():
				actions.quit()
				return
			case <-activate:
				mark := time.Now()
				actions.unminimise()
				actions.show()
				// A shell that is live keeps its tabs; one that isn't, as
				// after the page was navigated away, is loaded again.
				if shell == nil || shell.live == nil || !shell.live(mark) {
					actions.setURL(url)
				}
				actions.focus()
			}
		}
	}()
	err := actions.run()
	close(returned)
	// A synchronous native call may be stranded after Run stops its dispatcher.
	// The caller still joins Go release; it must not wait for this native worker.
	return err
}
