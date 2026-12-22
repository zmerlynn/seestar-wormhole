package remote_test

// These tests run a sync pass against a telescope that stays connected and
// sends nothing.

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/wire"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/engine"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
)

const (
	silentPath = "MyWorks/M 42/a.fit"
	silentData = "hello"
)

// listed is an SMB session listed from a Fake: the scripted server answers
// no listing.
type listed struct {
	remote.Session
	list remote.Session
}

func (l listed) Walk(ctx context.Context, skip func(string, bool) bool, kept func(remote.Entry)) ([]remote.Entry, error) {
	return l.list.Walk(ctx, skip, kept)
}

// pass is a sync pass over one session from each server in turn. It returns
// the pass's log, its summary and RunSync's error.
func pass(t *testing.T, ctx context.Context, fakeList bool, servers ...*remote.SilentServer) (dest, log string, sum engine.Summary, err error) {
	base := t.TempDir()
	dest = filepath.Join(base, "dest")
	files := fstest.MapFS{silentPath: {Data: []byte(silentData), ModTime: time.Now().Add(-time.Hour)}}
	dials := 0
	o := engine.SyncOptions{
		Endpoint: "device:445", Dest: dest, StateDir: filepath.Join(base, "state"),
		Interval: time.Hour, Once: true, Workers: 1,
		Dial: func(ctx context.Context, _ string) (remote.Session, error) {
			if dials++; dials > len(servers) {
				return nil, fmt.Errorf("dial %d, want %d", dials, len(servers))
			}
			s, err := servers[dials-1].Dial(ctx)
			if err != nil {
				return nil, err
			}
			if fakeList {
				return listed{s, remote.NewFake(files)}, nil
			}
			return s, nil
		},
	}
	o.Hooks.PassDone = func(s engine.Summary) { sum = s }
	var b bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- engine.RunSync(ctx, o, slog.New(slog.NewTextHandler(&b, nil))) }()
	select {
	case err = <-done:
	case <-time.After(5 * time.Minute):
		// Ending the connections lets the pass, and so the bubble, end.
		for _, s := range servers {
			s.Stop()
		}
		t.Fatal("the pass still runs after 5 minutes")
	}
	return dest, b.String(), sum, err
}

// A telescope that goes silent during a download is reconnected to, and the
// pass copies the file.
func TestSyncReconnectsAfterSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := remote.NewSilentServer(t, silentPath, silentData, wire.SMB2_READ)
		defer silent.Stop()
		well := remote.NewSilentServer(t, silentPath, silentData, 0)
		defer well.Stop()
		dest, log, sum, err := pass(t, t.Context(), true, silent, well)
		if err != nil || sum.Copied != 1 || len(sum.Failed) != 0 {
			t.Errorf("got %v, %+v; want 1 file copied and none failed", err, sum)
		}
		if got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(silentPath))); err != nil || string(got) != silentData {
			t.Errorf("the copy: got %q, %v", got, err)
		}
		if strings.Count(log, `msg="connection lost; reconnecting"`) != 1 || !strings.Contains(log, "the telescope sent nothing for 30 seconds") {
			t.Errorf("want one reconnect that names the silence, got\n%s", log)
		}
	})
}

// A telescope that goes silent while the pass lists it fails the pass.
func TestSyncFailsAfterSilentListing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := remote.NewSilentServer(t, "", "", wire.SMB2_QUERY_DIRECTORY)
		defer silent.Stop()
		_, log, _, err := pass(t, t.Context(), false, silent)
		if err == nil || !strings.Contains(err.Error(), "the telescope sent nothing for 30 seconds") {
			t.Errorf("got %v, want an error that names the silence", err)
		}
		if !strings.Contains(log, `msg="pass failed"`) {
			t.Errorf("want a pass failed line, got\n%s", log)
		}
	})
}

// A stop while the telescope is silent is a stop, not a lost connection.
func TestSyncStoppedDuringSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := remote.NewSilentServer(t, silentPath, silentData, wire.SMB2_READ)
		defer silent.Stop()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var stopped time.Time
		go func() {
			<-silent.Held
			time.Sleep(10 * time.Second)
			stopped = time.Now()
			cancel()
		}()
		_, log, sum, _ := pass(t, ctx, true, silent)
		if d := time.Since(stopped); d > 6*time.Second {
			t.Errorf("the pass ended %v after the stop", d)
		}
		if len(sum.Failed) != 0 || !strings.Contains(log, `msg="pass stopped"`) ||
			strings.Contains(log, "connection lost") || strings.Contains(log, "pass failed") {
			t.Errorf("want only a stopped pass, got %+v and\n%s", sum, log)
		}
	})
}
