package ui

import (
	"context"
	"errors"
	"reflect"
	"strconv"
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
				shell := &windowShell{confirm: a.confirmQuit, took: func(ask int64) bool { return a.took(ask, wait) }}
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
