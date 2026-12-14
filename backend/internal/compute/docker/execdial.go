// SPDX-License-Identifier: AGPL-3.0-only

package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/sandboxaccess"
)

const dockerMaxFrame = 1 << 20

// Leave most of the sandbox's PID budget for the desktop and bot workload.
const maxApprovedLoopbackRelays = 16

// agentRelayScript splices exec stdio onto the agent at 127.0.0.1:9090.
// websockifyRelayScript does the same for the desktop at 127.0.0.1:6080.
// The image has Python and no socat. Both scripts are fixed: the only
// difference is the port, and that port is not taken from a request.
var (
	agentRelayScript      = loopbackRelayScript(9090)
	websockifyRelayScript = loopbackRelayScript(6080)
)

func loopbackRelayScript(port int) string {
	switch port {
	case 9090, 6080:
	default:
		// A request must not be able to choose the in-sandbox connect target.
		panic("relay port is not a fixed sandbox port")
	}
	return buildLoopbackRelayScript(port, 0)
}

func approvedLoopbackRelayScript(port int, maxLifetime time.Duration) (string, error) {
	if err := sandboxaccess.ValidatePort(port); err != nil {
		return "", err
	}
	if maxLifetime <= 0 {
		return "", context.DeadlineExceeded
	}
	return buildLoopbackRelayScript(port, maxLifetime), nil
}

func buildLoopbackRelayScript(port int, maxLifetime time.Duration) string {
	inputWatcher := ""
	if maxLifetime > 0 {
		// A blocked upload can keep Docker's stdin copier from seeing EOF.
		// Bound the helper's lifetime even when no hangup reaches the pipe.
		// Round up because poll takes a signed millisecond timeout.
		timeoutMS := min(1+int64((maxLifetime-1)/time.Millisecond), 1<<31-1)
		inputWatcher = `
import select

def watch_input():
    poller = select.poll()
    poller.register(0, select.POLLHUP | select.POLLERR)
    events = poller.poll(` + strconv.FormatInt(timeoutMS, 10) + `)
    os._exit(0 if events else 124)

threading.Thread(target=watch_input, daemon=True).start()
`
	}
	return `
import os, socket, threading
` + inputWatcher + `s = socket.create_connection(("127.0.0.1", ` + strconv.Itoa(port) + `))
s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
def upload():
    try:
        while True:
            chunk = os.read(0, 65536)
            if not chunk:
                break
            s.sendall(chunk)
    finally:
        try:
            s.shutdown(socket.SHUT_WR)
        except OSError:
            pass
threading.Thread(target=upload, daemon=True).start()
try:
    while True:
        chunk = s.recv(65536)
        if not chunk:
            break
        view = memoryview(chunk)
        while len(view):
            wrote = os.write(1, view)
            if wrote <= 0:
                raise SystemExit(1)
            view = view[wrote:]
finally:
    s.close()
`
}

// publishedLoopback reports whether addr is a host loopback port Docker
// actually allocated. Bot networks are internal, so a requested binding often
// has no host port and this returns false.
func publishedLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (d *Driver) dialAgentGRPC(ctx context.Context, id compute.EnvID, addr string) (*grpc.ClientConn, error) {
	if d.agentDialer != nil {
		return d.agentDialer(ctx, addr)
	}
	// passthrough skips DNS so the dialer below is the only connect path.
	target := addr
	if !strings.Contains(addr, "://") {
		target = "passthrough:///" + addr
	}
	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		if publishedLoopback(addr) {
			var nd net.Dialer
			return nd.DialContext(ctx, "tcp", addr)
		}
		// An internal network never publishes 9090, and a local Go binary
		// cannot use Docker Desktop's bridge route (EHOSTUNREACH). The Docker
		// socket is the remaining path. The sandbox gains no new route.
		return d.dialAgentExec(ctx, string(id))
	}
	return grpc.NewClient(target,
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(8<<20), grpc.MaxCallSendMsgSize(8<<20)),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(dialer),
	)
}

// DialVNC returns a stream to websockify inside the sandbox. The API process
// dials the Docker socket, and the exec connects to 127.0.0.1:6080. The bridge
// address is not used (ADR-0013).
func (d *Driver) DialVNC(ctx context.Context, id compute.EnvID) (net.Conn, error) {
	return d.dialRelayExec(ctx, string(id), websockifyRelayScript)
}

// DialApprovedLoopback returns a stream to an explicit, non-platform loopback
// port inside the running sandbox over the Docker socket tunnel. The helper
// exits by maxLifetime even if Docker never closes its stdin pipe.
func (d *Driver) DialApprovedLoopback(ctx context.Context, id compute.EnvID, port int, maxLifetime time.Duration) (net.Conn, error) {
	script, err := approvedLoopbackRelayScript(port, maxLifetime)
	if err != nil {
		return nil, err
	}
	id = compute.EnvID(strings.TrimSpace(string(id)))
	release, ok := d.reserveApprovedLoopback(id)
	if !ok {
		return nil, compute.ErrLoopbackCapacity
	}
	conn, execID, err := d.execLoopbackRelay(ctx, string(id), script)
	if execID == "" {
		release()
		return nil, err
	}
	watchExit := func() { go d.releaseExitedLoopback(context.WithoutCancel(ctx), execID, maxLifetime, release) }
	if err != nil {
		watchExit()
		return nil, err
	}
	return &approvedLoopbackConn{Conn: conn, watchExit: watchExit}, nil
}

type approvedLoopbackConn struct {
	net.Conn
	once      sync.Once
	watchExit func()
}

func (c *approvedLoopbackConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.watchExit()
	})
	return err
}

func (d *Driver) reserveApprovedLoopback(id compute.EnvID) (release func(), ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.httpRelays[id] >= maxApprovedLoopbackRelays {
		return nil, false
	}
	if d.httpRelays == nil {
		d.httpRelays = make(map[compute.EnvID]int)
	}
	d.httpRelays[id]++
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.httpRelays[id]--
		if d.httpRelays[id] == 0 {
			delete(d.httpRelays, id)
		}
	}, true
}

func (d *Driver) releaseExitedLoopback(ctx context.Context, execID string, maxLifetime time.Duration, release func()) {
	defer release()
	// Closing an attach socket need not end the exec immediately. Keep the slot
	// until Docker reports exit or the helper's own watchdog has had time to run.
	ctx, cancel := context.WithTimeout(ctx, maxLifetime+10*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state struct {
			Running  bool
			ExitCode *int
		}
		status, err := d.doJSON(ctx, http.MethodGet, "/exec/"+url.PathEscape(execID)+"/json", nil, &state)
		if status == http.StatusNotFound || (err == nil && !state.Running && state.ExitCode != nil) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Driver) dialAgentExec(ctx context.Context, id string) (net.Conn, error) {
	return d.dialRelayExec(ctx, id, agentRelayScript)
}

func (d *Driver) dialRelayExec(ctx context.Context, id, script string) (net.Conn, error) {
	if script != agentRelayScript && script != websockifyRelayScript {
		return nil, errors.New("invalid sandbox relay")
	}
	conn, _, err := d.execLoopbackRelay(ctx, id, script)
	return conn, err
}

func (d *Driver) execLoopbackRelay(ctx context.Context, id, script string) (net.Conn, string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, "/\\") {
		return nil, "", errors.New("invalid sandbox id")
	}
	payload := map[string]any{
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"Cmd":          []string{"/usr/bin/python3", "-c", script},
	}
	var created struct {
		ID string `json:"Id"`
	}
	if _, err := d.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", payload, &created); err != nil {
		return nil, "", fmt.Errorf("open sandbox tunnel: %w", err)
	}
	if strings.TrimSpace(created.ID) == "" {
		return nil, "", errors.New("open sandbox tunnel: docker returned no exec id")
	}
	start := []byte(`{"Detach":false,"Tty":false}`)
	conn, err := d.hijack(ctx, "/exec/"+url.PathEscape(created.ID)+"/start", start)
	if err != nil {
		return nil, created.ID, fmt.Errorf("start sandbox tunnel: %w", err)
	}
	return conn, created.ID, nil
}

func (d *Driver) hijack(ctx context.Context, path string, payload []byte) (net.Conn, error) {
	if d.daemonDial == nil {
		return nil, errors.New("docker dial is not configured")
	}
	raw, err := d.daemonDial(ctx)
	if err != nil {
		return nil, fmt.Errorf("dial docker engine: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	success := false
	defer func() {
		if !success {
			_ = raw.Close()
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+path, strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if err := req.Write(raw); err != nil {
		return nil, fmt.Errorf("write docker exec start: %w", err)
	}
	reader := bufio.NewReader(raw)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return nil, fmt.Errorf("read docker exec start: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("docker exec start HTTP %d: %s", resp.StatusCode, msg)
	}
	var prefix []byte
	if n := reader.Buffered(); n > 0 {
		prefix = make([]byte, n)
		if _, err := io.ReadFull(reader, prefix); err != nil {
			return nil, err
		}
	}
	// The dial deadline must not carry into the chat stream.
	_ = raw.SetDeadline(time.Time{})
	success = true
	conn := raw
	if len(prefix) > 0 {
		conn = &prefixConn{Conn: raw, rest: prefix}
	}
	return &dockerStream{c: conn}, nil
}

type prefixConn struct {
	net.Conn
	rest []byte
}

func (p *prefixConn) Read(b []byte) (int, error) {
	if len(p.rest) > 0 {
		n := copy(b, p.rest)
		p.rest = p.rest[n:]
		return n, nil
	}
	return p.Conn.Read(b)
}

// dockerStream unwraps the Docker exec multiplex so gRPC sees a plain byte stream.
// Stderr frames are dropped. They are relay diagnostics, not agent bytes.
type dockerStream struct {
	c       net.Conn
	mu      sync.Mutex
	header  [8]byte
	have    int
	rest    int
	skip    bool
	empties int
	pending []byte
}

func (s *dockerStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pending) == 0 {
		if err := s.pull(); err != nil {
			return 0, err
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *dockerStream) pull() error {
	if s.rest == 0 {
		for s.have < len(s.header) {
			n, err := s.c.Read(s.header[s.have:])
			s.have += n
			if err != nil {
				if errors.Is(err, io.EOF) && s.have == 0 {
					return io.EOF
				}
				if n == 0 || s.have < len(s.header) {
					if errors.Is(err, io.EOF) {
						return io.ErrUnexpectedEOF
					}
					return err
				}
			}
		}
		s.have = 0
		size := int(binary.BigEndian.Uint32(s.header[4:8]))
		if size > dockerMaxFrame {
			return errors.New("docker exec frame is too large")
		}
		if size == 0 {
			s.empties++
			if s.empties > 32 {
				return errors.New("docker exec sent empty frames")
			}
			return nil
		}
		s.empties = 0
		s.skip = s.header[0] != 1
		s.rest = size
	}
	buf := make([]byte, s.rest)
	n, err := s.c.Read(buf)
	if n > 0 {
		s.rest -= n
		if !s.skip {
			s.pending = append(s.pending, buf[:n]...)
		}
	}
	if err != nil {
		if s.rest > 0 && errors.Is(err, io.EOF) {
			if len(s.pending) > 0 {
				return nil
			}
			return io.ErrUnexpectedEOF
		}
		if len(s.pending) > 0 {
			return nil
		}
		return err
	}
	return nil
}

func (s *dockerStream) Write(p []byte) (int, error)       { return s.c.Write(p) }
func (s *dockerStream) Close() error                      { return s.c.Close() }
func (s *dockerStream) LocalAddr() net.Addr               { return s.c.LocalAddr() }
func (s *dockerStream) RemoteAddr() net.Addr              { return s.c.RemoteAddr() }
func (s *dockerStream) SetDeadline(t time.Time) error     { return s.c.SetDeadline(t) }
func (s *dockerStream) SetReadDeadline(t time.Time) error { return s.c.SetReadDeadline(t) }
func (s *dockerStream) SetWriteDeadline(t time.Time) error {
	return s.c.SetWriteDeadline(t)
}
