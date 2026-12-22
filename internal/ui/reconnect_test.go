package ui

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/hirochachacha/go-smb2/v2/x/protocol"

	copyapp "github.com/zmerlynn/seestar-wormhole/internal/copy/app"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/engine"
	"github.com/zmerlynn/seestar-wormhole/internal/copy/remote"
	"github.com/zmerlynn/seestar-wormhole/internal/landiscovery"
)

// Copying that loses its connection stops trying when the telescope, where
// a scan found it, refuses the sign-in on 445, though 4445 then hangs or
// doesn't connect. It goes on trying when another telescope at the address
// it copied from refuses.
func TestCopyReconnectRefusedWhereFound(t *testing.T) {
	const telescope = "192.0.2.20"
	for _, mode := range []landiscovery.Mode{landiscovery.ScanStart, landiscovery.ScanConnect} {
		for _, c := range []struct {
			name        string
			hang, other bool
			state       string
		}{
			{"4445 hangs", true, false, "unreachable"},
			{"4445 is unreachable", false, false, "unreachable"},
			{"another telescope", false, true, "copying"},
		} {
			t.Run(fmt.Sprintf("%s/%s", mode, c.name), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					l := &lanTCP{}
					useLANTCP(t, l)
					n := &lanNet{answers: map[netip.Addr][3]string{netip.MustParseAddr(telescope): {"SERIAL-A", "S50_A", "Seestar S50"}}}
					useLAN(t, n)
					old := time.Now().Add(-time.Hour)
					tcpDial = func(ctx context.Context, endpoint string, _ *slog.Logger) (remote.Session, error) {
						switch {
						case !engine.Reconnecting(ctx):
							if c.other {
								n.set(map[netip.Addr][3]string{netip.MustParseAddr(telescope): {"SERIAL-B", "Other", "Seestar S30"}})
							}
							f := remote.NewFake(fstest.MapFS{"MyWorks/a.jpg": {Data: []byte("abc"), ModTime: old}})
							f.Faults = map[string]remote.Fault{"MyWorks/a.jpg": {After: 1, ReadErr: &protocol.TransportError{Err: io.EOF}}}
							return f, nil
						case endpoint == telescope+":445":
							return nil, &protocol.ResponseError{Code: 0xC000006D} // STATUS_LOGON_FAILURE
						case c.hang:
							<-ctx.Done()
							return nil, ctx.Err()
						}
						return nil, l.reach("dial", endpoint)
					}
					s := testServer(t)
					s.controller.log = &eventLog{storage: s.storage}
					if err := s.controller.persistRoute(routeLAN, telescope+":445", "SERIAL-A"); err != nil {
						t.Fatal(err)
					}
					if w := doPost(s, "/api/lan-scan", `{"settings":{"lan_scan":"`+string(mode)+`"}}`); w.Code != 200 {
						t.Fatalf("lan-scan = %d %s", w.Code, w.Body)
					}
					set := copyapp.DefaultSettings()
					set.Folder, set.FilesAtOnce = filepath.Join(t.TempDir(), "copy"), 1
					s.copy = copyapp.NewMount(t.Context(), copyMountOptions(s, copyapp.MountOptions{Addr: netip.MustParseAddrPort(s.host), StateDir: t.TempDir(),
						Settings: &set, Log: slog.New(slog.DiscardHandler)}))
					defer s.copy.Quit()
					if w := doPost(s, "/copy/api/copy", `{"action":"start"}`); w.Code != 200 {
						t.Fatalf("start = %d %s", w.Code, w.Body)
					}
					time.Sleep(2 * time.Minute)
					synctest.Wait()
					body := serve(s, request(s, "GET", "/copy/api/status", "")).Body
					var v struct {
						Copy struct {
							State string `json:"state"`
						} `json:"copy"`
					}
					if err := json.Unmarshal(body.Bytes(), &v); err != nil || v.Copy.State != c.state {
						t.Errorf("state %q (%v), want %q: %s", v.Copy.State, err, c.state, body)
					}
				})
			})
		}
	}
}
