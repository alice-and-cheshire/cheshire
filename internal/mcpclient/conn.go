package mcpclient

// conn.go: one connection: connect, fetch the tool list, hold the session while it is alive, and
// reconnect after a pause when it is not. A stdio server process lives as long as the session: a
// new connection is a new process.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// State is the connection state for the UI and the hub.mcp.servers metric.
type State string

const (
	StateDisabled   State = "disabled"   // switched off in the registry
	StateConnecting State = "connecting" // the first connection is still in progress
	StateReady      State = "ready"      // connected, the tools are with the model
	StateFailing    State = "failing"    // not answering; waiting for the next attempt
)

type conn struct {
	m      *Manager
	reg    mcpreg.Server // never changes: a changed record is a new connection
	cancel context.CancelFunc
	done   chan struct{}
	kick   chan struct{} // refresh the tool list (list_changed)
	broken chan error    // a call saw that the connection is gone

	// server is the built-in server instance: one per connection, its state (a stock of jokes,
	// a rate cache) survives reconnects.
	server *mcp.Server

	mu      sync.Mutex
	title   string
	session *mcp.ClientSession
	tools   []*mcp.Tool
	state   State
	err     string
	since   time.Time // when the state became what it is
	listed  time.Time // when the tool list was refreshed
}

func (c *conn) setTitle(t string) {
	c.mu.Lock()
	c.title = t
	c.mu.Unlock()
}

func (c *conn) close() {
	c.cancel()
	<-c.done
}

// current returns the live session or nil.
func (c *conn) current() *mcp.ClientSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

func (c *conn) setState(s State, err error) {
	c.mu.Lock()
	if c.state != s {
		c.since = time.Now()
	}
	c.state = s
	c.err = ""
	if err != nil {
		c.err = err.Error()
	}
	if s != StateReady {
		c.session, c.tools = nil, nil
	}
	c.mu.Unlock()
}

func (c *conn) toolCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.tools)
}

// awaitSession returns a new live session in place of old if one appears within wait; nil if not.
func (c *conn) awaitSession(ctx context.Context, old *mcp.ClientSession, wait time.Duration) *mcp.ClientSession {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if s := c.current(); s != nil && s != old {
			return s
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			return nil
		case <-tick.C:
		}
	}
}

// markBroken: a call failed on the connection, so run reconnects without waiting for the timer.
func (c *conn) markBroken(err error) {
	select {
	case c.broken <- err:
	default:
	}
}

func (c *conn) nudge() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

func (c *conn) run(ctx context.Context) {
	defer close(c.done)
	log := c.m.log.With("mcp_server", c.reg.ID)
	backoff := c.m.opts.MinBackoff
	failed := false
	for {
		var lived time.Duration
		sess, closeFn, err := c.connect(ctx)
		if err == nil {
			err = c.refresh(ctx, sess)
			if err == nil {
				// The pause and the failure flag are reset not here but once the session has lived
				// healthyAfter: otherwise a server that crashes a couple of seconds after connecting
				// would spin once a second forever, each time with a new process and two log lines.
				log.Info("mcp server connected", "tools", c.toolCount(), "after_failure", failed)
				start := time.Now()
				err = c.serve(ctx, sess)
				lived = time.Since(start)
			}
			// First take the session away from callers, then close it.
			c.setState(StateFailing, err)
			closeFn()
		}
		if ctx.Err() != nil {
			c.setState(StateDisabled, nil)
			c.m.rebuild()
			return
		}
		c.setState(StateFailing, err)
		c.m.rebuild()
		if lived >= c.healthyAfter() {
			// A working session broke (the process died, the server forgot the session): a new one
			// right away; the call that noticed waits for it to retry (mcpTool.call). A session that
			// dies soon after connecting gets a growing pause, like an unreachable server.
			failed, backoff = false, c.m.opts.MinBackoff
			log.Info("mcp server connection lost, reconnecting", "err", err, "lived", lived.Round(time.Second))
			continue
		}
		if !failed {
			// One warning per failure, not per attempt: a server that is down for hours must not
			// flood the log.
			log.Warn("mcp server unavailable", "err", err, "retry_in", backoff)
			failed = true
		} else {
			log.Debug("mcp server still unavailable", "err", err, "retry_in", backoff)
		}
		select {
		case <-ctx.Done():
			c.setState(StateDisabled, nil)
			c.m.rebuild()
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, c.m.opts.MaxBackoff)
	}
}

// healthyAfter is how long a session must live for its break to count as accidental (a new one
// at once and the pause from the start) rather than a sign of a crashing server: at least the
// pause ceiling.
func (c *conn) healthyAfter() time.Duration { return c.m.opts.MaxBackoff }

// serve holds the session: refreshes the tools and returns when it dies.
func (c *conn) serve(ctx context.Context, sess *mcp.ClientSession) error {
	closed := make(chan error, 1)
	go func() { closed <- sess.Wait() }()
	tick := time.NewTicker(c.m.opts.Refresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-closed:
			if err == nil {
				err = io.EOF
			}
			return fmt.Errorf("connection closed: %w", err)
		case err := <-c.broken:
			return err
		case <-c.kick:
		case <-tick.C:
		}
		if err := c.refresh(ctx, sess); err != nil {
			return err
		}
	}
}

// refresh runs tools/list in full (all pages); on success the server is ready.
func (c *conn) refresh(ctx context.Context, sess *mcp.ClientSession) error {
	ctx, cancel := context.WithTimeout(ctx, c.m.opts.ConnectTimeout)
	defer cancel()
	var tools []*mcp.Tool
	for t, err := range sess.Tools(ctx, nil) {
		if err != nil {
			return fmt.Errorf("tools/list: %w", err)
		}
		tools = append(tools, t)
	}
	c.mu.Lock()
	if c.state != StateReady {
		c.since = time.Now()
	}
	c.session, c.tools, c.state, c.err, c.listed = sess, tools, StateReady, "", time.Now()
	c.mu.Unlock()
	c.m.rebuild()
	return nil
}

// connect returns a session with the server and a function that closes it (both the stdio
// process and the server side of a built-in).
func (c *conn) connect(ctx context.Context) (*mcp.ClientSession, func(), error) {
	cctx, cancel := context.WithTimeout(ctx, c.m.opts.ConnectTimeout)
	defer cancel()
	client := c.m.newClient(c)
	switch c.reg.Transport {
	case mcpreg.TransportBuiltin:
		if c.server == nil {
			if c.m.opts.Builtin == nil {
				return nil, nil, errors.New("built-in servers are not available here")
			}
			s, err := c.m.opts.Builtin(c.reg.Builtin)
			if err != nil {
				return nil, nil, err
			}
			c.server = s
		}
		ct, st := mcp.NewInMemoryTransports()
		// The server session lives until the connection is closed, not until connect returns.
		ss, err := c.server.Connect(ctx, st, nil)
		if err != nil {
			return nil, nil, err
		}
		cs, err := client.Connect(cctx, ct, nil)
		if err != nil {
			_ = ss.Close()
			return nil, nil, err
		}
		return cs, func() { _ = cs.Close(); _ = ss.Close() }, nil
	default:
		t, err := clientTransport(c.reg, c.m.log)
		if err != nil {
			return nil, nil, err
		}
		cs, err := client.Connect(cctx, t, nil)
		if err != nil {
			return nil, nil, err
		}
		return cs, func() { _ = cs.Close() }, nil
	}
}

// isConnError reports whether a call error means the connection is gone.
func isConnError(err error) bool {
	return errors.Is(err, mcp.ErrConnectionClosed) || errors.Is(err, mcp.ErrSessionMissing) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe)
}
