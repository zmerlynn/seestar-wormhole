package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"sync"

	"github.com/hirochachacha/go-smb2/v2"
	"github.com/hirochachacha/go-smb2/v2/auth"
	"github.com/hirochachacha/go-smb2/v2/x/protocol"

	"github.com/zmerlynn/seestar-wormhole/internal/copy/guard"
)

// NTSTATUS values ([MS-ERREF] 2.3.1).
const (
	statusNotADirectory         = 0xC0000103
	statusNetworkNameDeleted    = 0xC00000C9
	statusUserSessionDeleted    = 0xC0000203
	statusNetworkSessionExpired = 0xC000035C
)

// Lost reports whether err, from a call on an [SMB] session, says that the
// session itself is gone, not just the call: the connection broke or was
// closed, nothing arrived on it for 30 seconds while a call waited, or the
// server ended the session or disconnected the share. Every later call on
// that session fails too. A refusal of one file, such as one not found or
// not allowed, is not a lost session.
func Lost(err error) bool {
	if _, ok := errors.AsType[*protocol.TransportError](err); ok || errors.Is(err, net.ErrClosed) {
		return true
	}
	if rerr, ok := errors.AsType[*protocol.ResponseError](err); ok {
		switch rerr.Code {
		case statusNetworkNameDeleted, statusUserSessionDeleted, statusNetworkSessionExpired:
			return true
		}
	}
	return false
}

// SMB is a Session on the telescope's share, through go-smb2.
//
// go-smb2 does not give up on a request it has sent when that request's
// context is canceled: it waits for the server's answer, or for the
// connection to close. So an SMB method whose ctx is canceled may not return
// at once while a server that is connected but silent holds its request: it
// returns when the session ends, which [silence] brings about once nothing
// at all has arrived for 30 seconds. The ctx given to Dial is the session's
// lifetime; canceling it, or calling Close, logs off and closes the
// connection, which ends every pending request.
type SMB struct {
	endpoint string
	session  *smb2.Session
	share    *smb2.Share
	// stopWatch stops the watcher that closes the session when the Dial
	// context is done.
	stopWatch func() bool
	// silence counts every call that waits on the server.
	silence *silence
}

var _ Session = (*SMB)(nil)

// Dial connects to endpoint (host:port), logs in as guest with an empty
// password and mounts ShareName. There are no retries.
//
// ctx bounds the session, not just the dial: when it is done, the session
// logs off and closes as if by Close, and pending calls fail. Canceling ctx
// during Dial makes Dial return its error.
//
// log gets the record of a panic recovered in the callbacks ctx runs; nil
// discards it.
func Dial(ctx context.Context, endpoint string, log *slog.Logger) (*SMB, error) {
	return dial(ctx, endpoint, tcp(endpoint), newDialer(), log)
}

// tcp opens a TCP connection to endpoint, as go-smb2 itself would.
func tcp(endpoint string) Conn {
	return func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", endpoint)
	}
}

// newDialer is the fixed go-smb2 configuration Dial uses. signIn sets its
// TransportDialer.
func newDialer() *smb2.Dialer {
	return &smb2.Dialer{
		Credentials: auth.NTLMCredential{User: "guest", Password: ""},
		// The AAPL extension is for macOS servers; the telescope runs Samba.
		DisableAAPLExtension: true,
	}
}

func dial(ctx context.Context, endpoint string, conn Conn, dialer *smb2.Dialer, log *slog.Logger) (*SMB, error) {
	return dialShare(ctx, endpoint, conn, dialer, ShareName, log)
}

// Reach checks that an SMB server lets a guest in at endpoint, host:port:
// it connects, negotiates and sets up the guest session Dial would, then
// drops the connection without logging off. It mounts no share, so it
// takes about half of Test's round trips.
func Reach(ctx context.Context, endpoint string) error {
	return reach(ctx, endpoint, tcp(endpoint), newDialer())
}

func reach(ctx context.Context, endpoint string, conn Conn, dialer *smb2.Dialer) error {
	if host, port, err := net.SplitHostPort(endpoint); err != nil || host == "" || port == "" {
		return fmt.Errorf("endpoint %q is not host:port", endpoint)
	}
	quiet := &silence{log: slog.New(slog.DiscardHandler)}
	quiet.start()
	defer quiet.stop()
	session, via, err := signIn(ctx, endpoint, conn, dialer, quiet)
	if err != nil {
		via.close()
		return fmt.Errorf("dial %s: %w", endpoint, err)
	}
	_ = session.Abort()
	return nil
}

// closeSession and abortSession are the session calls ctx's callbacks
// make. Tests replace them to panic.
var (
	closeSession = (*smb2.Session).Close
	abortSession = (*smb2.Session).Abort
)

// dialShare is dial for the share named share; only tests name another.
func dialShare(ctx context.Context, endpoint string, conn Conn, dialer *smb2.Dialer, share string, log *slog.Logger) (*SMB, error) {
	// go-smb2 would add port 445 to a bare host, and an empty host dials
	// the local machine; both would connect somewhere the caller did not name.
	if host, port, err := net.SplitHostPort(endpoint); err != nil || host == "" || port == "" {
		return nil, fmt.Errorf("endpoint %q is not host:port", endpoint)
	}
	return open(ctx, endpoint, endpoint, conn, dialer, share, log)
}

// signIn logs in to server with dialer, over a stream conn opens and quiet
// watches. The caller closes the returned transport if this or a later
// step fails.
func signIn(ctx context.Context, server string, conn Conn, dialer *smb2.Dialer, quiet *silence) (*smb2.Session, *connTransport, error) {
	via := &connTransport{conn: conn, silence: quiet}
	d := *dialer
	d.TransportDialer = via
	// go-smb2's Dial closes its connection itself when ctx is canceled.
	session, err := d.Dial(ctx, server)
	return session, via, err
}

// open logs in to server with dialer, over a stream conn opens, and mounts
// share. server is the name go-smb2 is given; name is the one error text
// shows. If a step fails, the stream is closed.
func open(ctx context.Context, name, server string, conn Conn, dialer *smb2.Dialer, share string, log *slog.Logger) (_ *SMB, err error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	quiet := &silence{log: log}
	quiet.start()
	defer quiet.stop()
	session, via, err := signIn(ctx, server, conn, dialer, quiet)
	defer func() {
		if err != nil {
			via.close()
		}
	}()
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", name, err)
	}
	mounted, err := mount(ctx, session, share, log)
	if err != nil {
		return nil, fmt.Errorf("mount %q on %s: %w", share, name, err)
	}
	stop := context.AfterFunc(ctx, func() {
		defer guard.Recover(log, "closing the device session")
		_ = closeSession(session)
	})
	return &SMB{endpoint: name, session: session, share: mounted, stopWatch: stop, silence: quiet}, nil
}

// Conn opens a stream to the telescope's SMB server. It returns once the
// stream is open, or with ctx's error if ctx ends first.
type Conn func(context.Context) (net.Conn, error)

// viaServer is the server name DialVia gives go-smb2. Nothing is dialed at
// it: the supplied stream carries the session. go-smb2 names the server in
// the NTLM exchange from it as is, cifs/127.0.0.1:445, and takes the share
// path's host from it with the port removed, \\127.0.0.1\<share>. A fixed
// loopback name carries nothing about the user's settings.
const viaServer = "127.0.0.1:445"

// DialVia is Dial over a stream conn opens, in place of a TCP connection
// to an endpoint. name is shown in error text only and is never dialed or
// parsed. If the login or mount fails, the stream is closed.
func DialVia(ctx context.Context, name string, conn Conn, log *slog.Logger) (*SMB, error) {
	return dialVia(ctx, name, conn, newDialer(), log)
}

func dialVia(ctx context.Context, name string, conn Conn, dialer *smb2.Dialer, log *slog.Logger) (*SMB, error) {
	return open(ctx, name, viaServer, conn, dialer, ShareName, log)
}

// connTransport is a go-smb2 TransportDialer over the streams conn opens.
// It keeps each stream it handed out, so open can close them on failure
// whatever go-smb2 has already closed.
type connTransport struct {
	conn    Conn
	silence *silence

	mu    sync.Mutex
	conns []*sessionConn
}

func (c *connTransport) Dial(ctx context.Context, _ string) (smb2.Transport, error) {
	nc, err := c.conn(ctx)
	if err != nil {
		return nil, err
	}
	sc := &sessionConn{Conn: nc, silence: c.silence}
	c.mu.Lock()
	c.conns = append(c.conns, sc)
	c.mu.Unlock()
	c.silence.opened(sc)
	if tc, ok := nc.(*net.TCPConn); ok {
		return smb2.NewTransport(tcpSessionConn{tc, sc}), nil
	}
	return smb2.NewTransport(sc), nil
}

// close closes every stream Dial handed out.
func (c *connTransport) close() {
	c.mu.Lock()
	conns := c.conns
	c.conns = nil
	c.mu.Unlock()
	for _, sc := range conns {
		_ = sc.Close()
	}
}

// mount mounts share. On failure it has closed the session. Canceling
// ctx aborts the session, so a server that never answers TREE_CONNECT cannot
// hold mount; mount returns only once that abort has finished. A panic in
// the abort is logged to log after aborted is closed, so mount never waits
// on the log.
func mount(ctx context.Context, session *smb2.Session, share string, log *slog.Logger) (*smb2.Share, error) {
	aborted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		p := guard.Catch(func() { _ = abortSession(session) })
		close(aborted)
		_ = p.Report(log, "aborting the device session")
	})
	mounted, err := session.Mount(ctx, share)
	if !stop() {
		<-aborted
		return nil, ctx.Err()
	}
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return mounted, nil
}

// Walk lists the share; see Session.
func (s *SMB) Walk(ctx context.Context, skip func(string, bool) bool, kept func(Entry)) ([]Entry, error) {
	if f := skip; f != nil {
		skip = func(p string, dir bool) (out bool) {
			s.silence.pause(func() { out = f(p, dir) })
			return out
		}
	}
	if f := kept; f != nil {
		kept = func(e Entry) { s.silence.pause(func() { f(e) }) }
	}
	s.silence.start()
	defer s.silence.stop()
	entries, err := walk(ctx, s.share.WithContext(ctx), skip, kept)
	if err != nil {
		return nil, fmt.Errorf("walk on %s: %w", s.endpoint, err)
	}
	return entries, nil
}

// ReadDir lists one folder; see Session. go-smb2 opens the folder with
// read-only access and FILE_OPEN, queries its entries and closes it.
func (s *SMB) ReadDir(ctx context.Context, dir string) ([]Entry, error) {
	if !validDir(dir) {
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: fs.ErrInvalid}
	}
	s.silence.start()
	defer s.silence.stop()
	entries, err := readDir(s.share.WithContext(ctx), dir)
	if rerr, ok := errors.AsType[*protocol.ResponseError](err); ok && rerr.Code == statusNotADirectory {
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: ErrNotDir}
	}
	if err != nil {
		return nil, fmt.Errorf("list %q on %s: %w", dir, s.endpoint, err)
	}
	return entries, nil
}

// Open opens path read-only. go-smb2's Share.Open asks for GENERIC_READ with
// FILE_OPEN, so it never creates the file, and shares it for reading and
// writing; it has no way to also share it for deletion.
func (s *SMB) Open(ctx context.Context, path string) (File, error) {
	if !ValidPath(path) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrInvalid}
	}
	s.silence.start()
	defer s.silence.stop()
	f, err := s.share.Open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("open %q on %s: %w", path, s.endpoint, err)
	}
	return &smbFile{ctx: ctx, f: f, silence: s.silence}, nil
}

// Close logs off and closes the connection, which ends every pending call.
// go-smb2 bounds the log-off wait for a server that does not answer. Close
// is safe to call more than once and concurrently.
func (s *SMB) Close() error {
	s.stopWatch()
	return s.session.Close()
}

// smbFile binds a go-smb2 File to its Open context and exposes only reads.
type smbFile struct {
	ctx     context.Context
	f       *smb2.File
	silence *silence
}

func (f *smbFile) Read(p []byte) (int, error) {
	f.silence.start()
	defer f.silence.stop()
	return f.f.Read(f.ctx, p)
}

// Seek moves the file's offset; io.SeekEnd asks the server for the size.
func (f *smbFile) Seek(offset int64, whence int) (int64, error) {
	f.silence.start()
	defer f.silence.stop()
	return f.f.Seek(f.ctx, offset, whence)
}

// Stat asks the server for the open file's information.
func (f *smbFile) Stat() (fs.FileInfo, error) {
	f.silence.start()
	defer f.silence.stop()
	return f.f.Stat(f.ctx)
}

// WriteTo uses go-smb2's pipelined copy. It collects the replies to every
// read it sent before it writes them to w, so it waits on nothing from the
// server while w writes.
func (f *smbFile) WriteTo(w io.Writer) (int64, error) {
	f.silence.start()
	defer f.silence.stop()
	return f.f.WriteTo(f.ctx, pausingWriter{w, f.silence})
}

// Close uses the Open context, so it returns at once after a cancel; the
// server then drops the handle when the session logs off.
func (f *smbFile) Close() error {
	f.silence.start()
	defer f.silence.stop()
	return f.f.Close(f.ctx)
}
