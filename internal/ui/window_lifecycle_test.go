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

// A close or a quit asks the shell to confirm only when it should, and
// quits after all when the shell doesn't take the ask up: one that
// crashed or navigated away after its last poll can't hold the app open.
// One that takes it up isn't hurried while its confirmation shows.
func TestNativeCloseAsksShell(t *testing.T) {
	for _, trigger := range []string{"quit", "close"} {
		for _, answers := range []bool{false, true} {
			t.Run(trigger+"/"+strconv.FormatBool(answers), func(t *testing.T) {
				ctx, release := context.WithCancel(t.Context())
				defer release()
				a := &app{}
				a.seen.Store(time.Now().UnixNano())
				a.unsaved.Store(true)
				wait := 200 * time.Millisecond
				shell := &windowShell{confirm: a.confirmQuit, took: func(ask int64) bool { return a.took(ask, wait) },
					held: func(ctx context.Context, ask int64) bool { return a.held(ctx, ask, time.Minute) }}
				ctx = context.WithValue(ctx, windowShellKey{}, shell)
				requested := make(chan struct{}, 4)
				var asked []string
				runWindow(ctx, "synthetic", func() { requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
					return windowActions{exec: func(js string) {
						asked = append(asked, js)
						// The shell takes the ask up as it asks for the tabs.
						if answers {
							a.answered.Store(int64(len(asked)))
						}
					}, quit: func() {}, run: func() error {
						switch trigger {
						case "quit":
							if c.shouldQuit() {
								t.Fatal("quit didn't ask the shell")
							}
						case "close":
							canceled := false
							c.closing(func() { canceled = true })
							if !canceled {
								t.Fatal("close didn't ask the shell")
							}
						}
						if len(asked) != 1 || asked[0] != "typeof confirmQuit === 'function' && confirmQuit(1)" {
							t.Fatalf("asked %q", asked)
						}
						select {
						case <-requested:
							if answers {
								t.Fatal("quit while the shell's confirmation shows")
							}
						case <-time.After(3 * wait):
							if !answers {
								t.Fatal("a shell that never took the ask up held quitting up")
							}
						}
						return nil
					}}
				})
			})
		}
	}
}

// A shell that polled lately asks first only while a tab copies or it
// said a tab has unsaved edits; otherwise closing quits at once.
func TestConfirmQuitNeedsSomethingToAsk(t *testing.T) {
	a := &app{}
	a.seen.Store(time.Now().UnixNano())
	if a.confirmQuit() {
		t.Fatal("an idle, saved app asks the shell")
	}
	a.unsaved.Store(true)
	if !a.confirmQuit() {
		t.Fatal("unsaved edits don't ask the shell")
	}
	a.seen.Store(time.Now().Add(-4 * time.Second).UnixNano())
	if a.confirmQuit() {
		t.Fatal("a shell that stopped polling is asked")
	}
}

// nativeRun is a window whose shell asks for the tabs through the app's
// handler, numbering its asks as the shell does.
type nativeRun struct {
	t         *testing.T
	a         *app
	c         windowCallbacks
	seq       int
	asked     chan int64
	requested chan struct{}
	trigger   string
}

// poll is the shell asking for the tabs, saying query, numbered seq, or
// the next number.
func (n *nativeRun) poll(query string, seq ...int) {
	n.seq++
	at := n.seq
	if len(seq) > 0 {
		at = seq[0]
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:1/api/tabs?seq="+strconv.Itoa(at)+query, nil)
	r.Header.Set("X-Seestar-Token", n.a.token)
	w := httptest.NewRecorder()
	n.a.ServeHTTP(w, r)
	if w.Code != 200 {
		n.t.Fatalf("tabs %s: %d", query, w.Code)
	}
}

// close closes the window by its trigger, and is the ask the shell was
// asked, or 0 when the window quit at once.
func (n *nativeRun) close() int64 {
	switch n.trigger {
	case "quit":
		n.c.shouldQuit()
	case "close":
		n.c.closing(func() {})
	}
	select {
	case ask := <-n.asked:
		return ask
	case <-n.requested:
		return 0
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

// runNative runs check in a window, closed by shouldQuit and by closing,
// whose shell is taken to have gone quiet after quiet without a poll.
func runNative(t *testing.T, quiet time.Duration, check func(n *nativeRun)) {
	for _, trigger := range []string{"quit", "close"} {
		t.Run(trigger, func(t *testing.T) {
			ctx, release := context.WithCancel(t.Context())
			defer release()
			n := &nativeRun{t: t, a: &app{host: "127.0.0.1:1", token: "synthetic-token"}, asked: make(chan int64, 4), requested: make(chan struct{}, 4), trigger: trigger}
			shell := &windowShell{confirm: n.a.confirmQuit, took: func(ask int64) bool { return n.a.took(ask, 200*time.Millisecond) },
				held: func(ctx context.Context, ask int64) bool { return n.a.held(ctx, ask, quiet) }}
			runWindow(context.WithValue(ctx, windowShellKey{}, shell), "synthetic", func() { n.requested <- struct{}{} }, nil, func(c windowCallbacks) windowActions {
				n.c = c
				return windowActions{quit: func() {}, exec: func(js string) {
					ask, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(js, "typeof confirmQuit === 'function' && confirmQuit("), ")"), 10, 64)
					n.asked <- ask
				}, run: func() error {
					check(n)
					return nil
				}}
			})
		})
	}
}

// A shell that took up the ask, its confirmation showing, then went quiet,
// as one that crashed or was navigated away, or whose answer was lost
// after the app had its ask, doesn't hold quitting up.
func TestNativeShellQuietAfterAsk(t *testing.T) {
	runNative(t, 300*time.Millisecond, func(n *nativeRun) {
		n.poll("&unsaved=1")
		ask := n.close()
		if ask == 0 {
			t.Fatal("unsaved edits quit without asking the shell")
		}
		n.poll("&unsaved=1&ask=" + strconv.FormatInt(ask, 10))
		if n.quits(200 * time.Millisecond) {
			t.Fatal("quit while the shell was live")
		}
		if !n.quits(2 * time.Second) {
			t.Fatal("a shell gone quiet with its confirmation showing held quitting up")
		}
	})
}

// A live shell may show its confirmation as long as the user likes;
// canceled, it is done with the ask, and quiet then quits nothing.
func TestNativeLiveConfirmationHolds(t *testing.T) {
	runNative(t, 300*time.Millisecond, func(n *nativeRun) {
		n.poll("&unsaved=1")
		ask := n.close()
		if ask == 0 {
			t.Fatal("unsaved edits quit without asking the shell")
		}
		took := "&unsaved=1&ask=" + strconv.FormatInt(ask, 10)
		for range 20 {
			n.poll(took)
			if n.quits(50 * time.Millisecond) {
				t.Fatal("quit while the confirmation showed")
			}
		}
		n.poll("&unsaved=1&done=" + strconv.FormatInt(ask, 10))
		if n.quits(time.Second) {
			t.Fatal("quit after the confirmation was canceled")
		}
	})
}

// An older ask for the tabs that arrives after a newer one doesn't undo
// what the newer said: the still unsaved edits are asked about.
func TestNativeOldPollKeepsUnsaved(t *testing.T) {
	runNative(t, time.Minute, func(n *nativeRun) {
		n.poll("&unsaved=1", 2)
		n.poll("", 1)
		if n.close() == 0 {
			t.Fatal("an older clean ask undid the unsaved edits")
		}
	})
}

// An edit just before the close, which the shell says at once, is asked
// about; with nothing to ask, the window quits at once.
func TestNativeEditThenClose(t *testing.T) {
	runNative(t, time.Minute, func(n *nativeRun) {
		n.poll("")
		n.poll("&unsaved=1")
		if n.close() == 0 {
			t.Fatal("an edit just before the close wasn't asked about")
		}
	})
	runNative(t, time.Minute, func(n *nativeRun) {
		n.poll("&unsaved=1")
		n.poll("")
		if n.close() != 0 {
			t.Fatal("a saved, idle app asked the shell")
		}
	})
}
