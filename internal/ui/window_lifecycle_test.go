package ui

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func awaitWindow(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("native action did not run")
	}
}

func TestNativeWindowCallbacks(t *testing.T) {
	for _, trigger := range []string{"quit", "close", "session"} {
		t.Run(trigger, func(t *testing.T) {
			ctx, release := context.WithCancel(t.Context())
			defer release()
			requested := make(chan struct{}, 4)
			nativeQuit := make(chan struct{})
			err := runWindow(ctx, "http://example.invalid/#original", func() { requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
				return windowActions{quit: func() { close(nativeQuit) }, run: func() error {
					c.started()
					shutdownDone := make(chan struct{})
					switch trigger {
					case "quit":
						if !c.shouldQuit() {
							t.Fatal("native termination canceled")
						}
					case "close":
						canceled := false
						c.closing(func() { canceled = true })
						if !canceled {
							t.Fatal("close bypassed joined release")
						}
					case "session":
						if code, swallow := c.endSession(0x16, 0); code != 0 || !swallow {
							t.Fatal("canceled session reached Wails")
						}
						select {
						case <-requested:
							t.Fatal("canceled session requested quit")
						default:
						}
						if _, swallow := c.endSession(0x11, 1); swallow {
							t.Fatal("unrelated message swallowed")
						}
					}
					if trigger != "session" {
						awaitWindow(t, requested)
					}
					go func() {
						if trigger == "session" {
							if code, swallow := c.endSession(0x16, 1); code != 0 || !swallow {
								t.Error("session message reached Wails")
							}
						} else {
							c.shutdown()
						}
						close(shutdownDone)
					}()
					awaitWindow(t, requested)
					select {
					case <-shutdownDone:
						t.Fatal("shutdown returned before release")
					case <-nativeQuit:
						t.Fatal("native quit before release")
					case <-time.After(20 * time.Millisecond):
					}
					release()
					awaitWindow(t, shutdownDone)
					awaitWindow(t, nativeQuit)
					canceled := false
					c.closing(func() { canceled = true })
					if canceled {
						t.Fatal("close canceled after release")
					}
					return nil
				}}
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeActivation(t *testing.T) {
	ctx, release := context.WithCancel(t.Context())
	defer release()
	activate, focused, nativeQuit := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	var calls []string
	err := runWindow(ctx, "http://example.invalid/#original", func() {}, activate, func(c windowCallbacks) windowActions {
		return windowActions{
			setURL: func(url string) {
				if url != "http://example.invalid/#original" {
					t.Error("activation lost original capability URL")
				}
				calls = append(calls, "setURL")
			},
			unminimise: func() { calls = append(calls, "unminimise") },
			show:       func() { calls = append(calls, "show") },
			focus: func() {
				calls = append(calls, "focus")
				if !reflect.DeepEqual(calls, []string{"unminimise", "show", "setURL", "focus"}) {
					t.Errorf("activation must show the webview before navigating: %v", calls)
				}
				close(focused)
			},
			quit: func() { close(nativeQuit) },
			run: func() error {
				c.started()
				activate <- struct{}{}
				awaitWindow(t, focused)
				release()
				awaitWindow(t, nativeQuit)
				return nil
			},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNativeRunReturns(t *testing.T) {
	for _, started := range []bool{false, true} {
		for _, runErr := range []error{nil, errors.New("startup failed")} {
			ctx, release := context.WithCancel(t.Context())
			err := runWindow(ctx, "http://example.invalid/#original", func() {}, nil, func(c windowCallbacks) windowActions {
				return windowActions{quit: func() {}, run: func() error {
					if started {
						c.started()
					}
					return runErr
				}}
			})
			// Run completion owns native lifetime, including startup failure.
			release()
			if !errors.Is(err, runErr) {
				t.Fatalf("Run error lost: %v", err)
			}
		}
	}
}

func TestNativeCanceledBeforeStarted(t *testing.T) {
	ctx, release := context.WithCancel(t.Context())
	release()
	quitCalls := make(chan struct{})
	runWindow(ctx, "http://example.invalid/#original", func() {}, nil, func(c windowCallbacks) windowActions {
		return windowActions{quit: func() { close(quitCalls) }, run: func() error {
			select {
			case <-quitCalls:
				t.Fatal("Quit before ApplicationStarted")
			default:
			}
			c.started()
			awaitWindow(t, quitCalls)
			return nil
		}}
	})
}

// nativeRun is a window whose shell asks for the tabs through the app's
// handler.
type nativeRun struct {
	t         *testing.T
	a         *app
	c         windowCallbacks
	asked     chan int64
	requested chan struct{}
	trigger   string
}

// poll is the shell asking for the tabs, saying query.
func (n *nativeRun) poll(query string) {
	r := httptest.NewRequest("GET", "http://127.0.0.1:1/api/tabs?"+query, nil)
	r.Header.Set("X-Seestar-Token", n.a.token)
	w := httptest.NewRecorder()
	n.a.ServeHTTP(w, r)
	if w.Code != 200 {
		n.t.Fatalf("tabs?%s: %d", query, w.Code)
	}
}

// say is the shell saying what of the ask to quit id.
func (n *nativeRun) say(what string, id int64) { n.poll(what + "=" + strconv.FormatInt(id, 10)) }

// close closes the window by its trigger, and is the ask the shell was
// asked; 0 when the window quit at once, and -1 when it did neither, as
// for a close while one is asked.
func (n *nativeRun) close() int64 {
	switch n.trigger {
	case "quit":
		if n.c.shouldQuit() {
			return 0
		}
	case "close":
		canceled := false
		n.c.closing(func() { canceled = true })
		if !canceled {
			n.t.Fatal("the close went on to Wails")
		}
	}
	select {
	case id := <-n.asked:
		return id
	case <-n.requested:
		return 0
	case <-time.After(100 * time.Millisecond):
		return -1
	}
}

// quits is whether the window quits within wait.
func (n *nativeRun) quits(wait time.Duration) bool {
	select {
	case <-n.requested:
		return true
	case <-time.After(wait):
		return false
	}
}

// Bounds of the runs: the shell's answer to an ask, its saying its
// confirmation shows, and a quit's wait on its judgment.
const nativeAnswer, nativeQuiet, nativeJudge = 300 * time.Millisecond, 400 * time.Millisecond, 100 * time.Millisecond

// runNative runs check in a window closed by shouldQuit and by closing,
// whose shell polled last at polled.
func runNative(t *testing.T, polled time.Time, check func(n *nativeRun)) {
	for _, trigger := range []string{"quit", "close"} {
		t.Run(trigger, func(t *testing.T) {
			ctx, release := context.WithCancel(t.Context())
			defer release()
			n := &nativeRun{t: t, a: &app{host: "127.0.0.1:1", token: "synthetic-token", quit: make(chan struct{})}, asked: make(chan int64, 4), requested: make(chan struct{}, 4), trigger: trigger}
			n.a.seen.Store(polled.UnixNano())
			shell := &windowShell{ask: func() (int64, bool) { return n.a.askClose(3 * time.Second) },
				settle: func(ctx context.Context, id int64) bool { return n.a.settleClose(ctx, id, nativeAnswer, nativeQuiet) },
				judged: func(id int64, fresh bool) bool { return n.a.judged(id, judgeWait(fresh, nativeJudge)) }}
			runWindow(context.WithValue(ctx, windowShellKey{}, shell), "synthetic", func() { n.requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
				n.c = c
				return windowActions{quit: func() {}, exec: func(js string) {
					id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(js, "typeof confirmQuit === 'function' && confirmQuit("), ")"), 10, 64)
					if err != nil {
						t.Errorf("asked %q", js)
					}
					n.asked <- id
				}, run: func() error {
					check(n)
					return nil
				}}
			})
		})
	}
}

// A shell that hasn't asked for the tabs lately, as one that crashed or
// was navigated away, isn't asked: the window quits at once.
func TestNativeQuietShellQuits(t *testing.T) {
	runNative(t, time.Now().Add(-4*time.Second), func(n *nativeRun) {
		if id := n.close(); id != 0 {
			t.Fatalf("a quiet shell was asked: %d", id)
		}
	})
}

// A live shell is asked whatever it said before, so that it judges the
// close as things are then, an edit just made included; with nothing to
// ask, the window quits at once, with no confirmation.
func TestNativeIdleCloseQuits(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		n.poll("")
		id := n.close()
		if id != 1 {
			t.Fatalf("a live shell wasn't asked: %d", id)
		}
		n.say("clean", id)
		if !n.quits(nativeAnswer / 2) {
			t.Fatal("the shell said nothing is unsaved and the window didn't quit")
		}
	})
}

// A quit, as an Apple event or logging out asks, is accepted at once
// when the shell says, while it waits, that there is nothing to ask, and
// refused as soon as it says its confirmation shows. A shell that says
// nothing in time has it refused, and its ask goes on as a close's.
func TestNativeQuitWaitsOnJudgment(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		if n.trigger != "quit" {
			return
		}
		go func() { n.say("clean", <-n.asked) }()
		if !n.c.shouldQuit() {
			n.t.Fatal("a quit with nothing to ask was refused")
		}
		if !n.quits(nativeJudge) {
			n.t.Fatal("an accepted quit didn't quit")
		}
	})
	runNative(t, time.Now(), func(n *nativeRun) {
		if n.trigger != "quit" {
			return
		}
		shown := make(chan int64, 1)
		go func() {
			id := <-n.asked
			n.say("shown", id)
			shown <- id
		}()
		start := time.Now()
		if n.c.shouldQuit() {
			n.t.Fatal("a quit was accepted with its confirmation showing")
		}
		if waited := time.Since(start); waited >= nativeJudge {
			n.t.Fatalf("a quit waited %v with its confirmation showing", waited)
		}
		id := <-shown
		for range 10 {
			n.say("shown", id)
			if n.quits(50 * time.Millisecond) {
				n.t.Fatal("quit with its confirmation showing")
			}
		}
	})
	runNative(t, time.Now(), func(n *nativeRun) {
		if n.trigger != "quit" {
			return
		}
		if n.c.shouldQuit() {
			n.t.Fatal("a quit the shell didn't judge was accepted")
		}
		id := <-n.asked
		n.say("shown", id)
		n.say("canceled", id)
		if n.quits(2 * nativeQuiet) {
			n.t.Fatal("quit after the confirmation was canceled")
		}
	})
}

// Quits queued on the window's thread, as Windows runs them, each before
// the shell's answer can arrive, as on Windows it can't while that thread
// waits: only the fresh ask is waited on, and the rest are refused at
// once, so the shell still has time to answer. At the app's own bounds.
func TestNativeQueuedQuitsLeaveTheShellTimeToAnswer(t *testing.T) {
	ctx, release := context.WithCancel(t.Context())
	defer release()
	n := &nativeRun{t: t, a: &app{host: "127.0.0.1:1", token: "synthetic-token", quit: make(chan struct{})}, asked: make(chan int64, 4), requested: make(chan struct{}, 4), trigger: "quit"}
	n.a.seen.Store(time.Now().UnixNano())
	runWindow(context.WithValue(ctx, windowShellKey{}, n.a.windowShell()), "synthetic", func() { n.requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
		return windowActions{quit: func() {}, exec: func(string) { n.asked <- 1 }, run: func() error {
			start := time.Now()
			for range 3 {
				if c.shouldQuit() {
					t.Error("a quit the shell didn't judge was accepted")
				}
			}
			if waited := time.Since(start); waited >= 1500*time.Millisecond {
				t.Errorf("queued quits waited %v", waited)
			}
			n.say("shown", <-n.asked)
			if n.quits(time.Second) {
				t.Error("quit with its confirmation showing")
			}
			return nil
		}}
	})
}

// A quit while the ask is pending is accepted at once once the shell has
// said there is nothing to ask. With the app's own shell.
func TestNativePendingCleanQuitIsAccepted(t *testing.T) {
	ctx, release := context.WithCancel(t.Context())
	defer release()
	n := &nativeRun{t: t, a: &app{host: "127.0.0.1:1", token: "synthetic-token", quit: make(chan struct{})}, asked: make(chan int64, 4), requested: make(chan struct{}, 4), trigger: "close"}
	n.a.seen.Store(time.Now().UnixNano())
	runWindow(context.WithValue(ctx, windowShellKey{}, n.a.windowShell()), "synthetic", func() { n.requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
		n.c = c
		return windowActions{quit: func() {}, exec: func(string) { n.asked <- 1 }, run: func() error {
			n.say("clean", n.close())
			start := time.Now()
			if !c.shouldQuit() {
				t.Error("a quit after the shell said it was clean was refused")
			}
			if waited := time.Since(start); waited >= 100*time.Millisecond {
				t.Errorf("a quit after a clean verdict waited %v", waited)
			}
			return nil
		}}
	})
}

// A live shell may show its confirmation as long as the user likes;
// canceled, the ask is done, a late word of it showing changes nothing,
// and the next close is a new ask.
func TestNativeLiveConfirmationHolds(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		id := n.close()
		for range 20 {
			n.say("shown", id)
			if n.quits(50 * time.Millisecond) {
				t.Fatal("quit while the confirmation showed")
			}
		}
		n.say("canceled", id)
		n.say("shown", id)
		if n.quits(2 * nativeQuiet) {
			t.Fatal("quit after the confirmation was canceled")
		}
		if next := n.close(); next != id+1 {
			t.Fatalf("the close after Cancel asked %d", next)
		}
	})
}

// Cancel heard before, or instead of, the shell's word that its
// confirmation shows retires the ask: it never quits.
func TestNativeCancelBeforeShown(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		id := n.close()
		n.say("canceled", id)
		if n.quits(2 * nativeAnswer) {
			t.Fatal("quit after Cancel, its confirmation not yet heard to show")
		}
	})
}

// A close the moment Cancel is heard is a new ask, judged afresh, and
// the canceled ask's wait neither ends it nor quits for it.
func TestNativeCloseRightAfterCancel(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		id := n.close()
		n.say("shown", id)
		n.say("canceled", id)
		next := n.close()
		if next != id+1 {
			t.Fatalf("the close right after Cancel asked %d", next)
		}
		for range 10 {
			n.say("shown", next)
			if n.quits(50 * time.Millisecond) {
				t.Fatal("quit while the new ask's confirmation showed")
			}
		}
		if again := n.close(); again != -1 {
			t.Fatalf("the new ask was no longer pending: %d", again)
		}
		n.say("clean", next)
		if !n.quits(nativeAnswer) {
			t.Fatal("the new ask, clean, didn't quit")
		}
	})
}

// A shell that never answers, or that stops saying its confirmation
// shows, as one that crashed, or was reloaded or replaced and polls on
// with no confirmation, doesn't hold quitting up.
func TestNativeShellGoneQuits(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		n.close()
		if !n.quits(2 * nativeAnswer) {
			t.Fatal("a shell that never answered held quitting up")
		}
	})
	runNative(t, time.Now(), func(n *nativeRun) {
		n.say("shown", n.close())
		if !n.quits(2 * nativeQuiet) {
			t.Fatal("a shell gone quiet with its confirmation showing held quitting up")
		}
	})
	runNative(t, time.Now(), func(n *nativeRun) {
		n.say("shown", n.close())
		for range 20 {
			n.poll("")
			if n.quits(50 * time.Millisecond) {
				return
			}
		}
		t.Fatal("a reloaded shell, polling with no confirmation, held quitting up")
	})
}

// A close while one is asked is the same ask: the window neither asks
// again nor quits, and the ask holds or quits as before.
func TestNativeSecondCloseReusesAsk(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		id := n.close()
		n.say("shown", id)
		if again := n.close(); again != -1 {
			t.Fatalf("a second close asked %d", again)
		}
		n.say("shown", id)
		n.say("canceled", id)
		if n.quits(2 * nativeQuiet) {
			t.Fatal("quit after the confirmation was canceled")
		}
	})
	// The shell, its confirmation showing, crashed: the second close
	// waits on the first ask, which quits.
	runNative(t, time.Now(), func(n *nativeRun) {
		n.say("shown", n.close())
		if again := n.close(); again != -1 {
			t.Fatalf("a second close asked %d", again)
		}
		if !n.quits(2 * nativeQuiet) {
			t.Fatal("a second close after the shell crashed didn't quit")
		}
	})
}

// What the shell said of an earlier ask, arriving late, doesn't answer
// the pending one: not clean, not shown.
func TestNativeOldAnswerIgnored(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		old := n.close()
		n.say("canceled", old)
		n.quits(2 * nativeAnswer)
		id := n.close()
		if id != old+1 {
			t.Fatalf("asked %d after %d", id, old)
		}
		n.say("clean", old)
		if n.quits(nativeAnswer / 2) {
			t.Fatal("an earlier ask's clean answer quit")
		}
		n.say("canceled", id)
		n.say("shown", old)
		if n.quits(2 * nativeAnswer) {
			t.Fatal("quit after Cancel")
		}
	})
	runNative(t, time.Now(), func(n *nativeRun) {
		old := n.close()
		n.say("canceled", old)
		n.quits(2 * nativeAnswer)
		n.close()
		for range 10 {
			n.say("shown", old)
		}
		if !n.quits(2 * nativeAnswer) {
			t.Fatal("an earlier ask's confirmation held the new one")
		}
	})
}

// Quitting retires the ask: the app quits by its own path, and the ask
// asks no quit of the window.
func TestNativeQuitRetiresAsk(t *testing.T) {
	runNative(t, time.Now(), func(n *nativeRun) {
		n.say("shown", n.close())
		n.a.requestQuit()
		if n.quits(2 * nativeQuiet) {
			t.Fatal("the ask quit the window after the app quit")
		}
	})
}
