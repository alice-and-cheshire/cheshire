// Package ipc is the cheshired ↔ cheshire-audiod transport over the unix socket
// /run/cheshire/audio.sock: each message is a varint length + protobuf
// (audio.proto), the google.golang.org/protobuf/encoding/protodelim format. audiod lives in an empty network namespace, and this socket is its
// only way out; channel messages do not depend on the network.
//
// The client (cheshired) sends ToAudio and receives FromAudio. The server (audiod)
// accepts exactly one client: a second Dial is refused, because the audio engine
// has a single session.
package ipc

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"

	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/proto"
)

// MaxMessage guards against garbage in the socket: 1 MB (a 20 ms Opus frame is ≈ 200 bytes,
// but PCM frames in a 24 kHz stereo configuration are ~96 KB).
const MaxMessage = 1 << 20

// ErrClosed means the connection is closed (used for a normal stop).
var ErrClosed = errors.New("ipc: connection closed")

// Conn is a framed connection over any duplex stream. The frame format is
// the one protodelim reads; reading from a bufio.Reader parses the body right from its
// buffer (frames up to 64 KB need no allocation for the body). Writes are not goroutine-safe:
// there is one frame buffer per connection.
type Conn struct {
	rw   io.ReadWriter
	br   *bufio.Reader
	max  int
	wbuf []byte
}

func NewConn(rw io.ReadWriter) *Conn {
	return &Conn{rw: rw, br: bufio.NewReaderSize(rw, 64*1024), max: MaxMessage}
}

// keepWriteBuf: a write buffer larger than this is not kept between frames: a rare large
// frame must not hold the speaker's memory forever.
const keepWriteBuf = 128 << 10

// WriteMessage writes a frame with the message in one Write.
func (c *Conn) WriteMessage(m proto.Message) error {
	size := proto.Size(m)
	if size > c.max {
		return fmt.Errorf("ipc: message %T above the limit (%d > %d)", m, size, c.max)
	}
	buf := binary.AppendUvarint(c.wbuf[:0], uint64(size))
	buf, err := proto.MarshalOptions{UseCachedSize: true}.MarshalAppend(buf, m)
	if err != nil {
		return fmt.Errorf("ipc: marshal: %w", err)
	}
	if cap(buf) <= keepWriteBuf {
		c.wbuf = buf
	} else {
		c.wbuf = nil
	}
	if _, err := c.rw.Write(buf); err != nil {
		return fmt.Errorf("ipc: write: %w", err)
	}
	return nil
}

// ReadMessage reads a frame into m (m's content is replaced); io.EOF only on
// a close between frames, truncation inside a frame is a different error.
func (c *Conn) ReadMessage(m proto.Message) error {
	// protodelim would accept an empty frame as an empty message; nobody here sends one,
	// and a zero in the header means the stream is out of sync.
	if b, err := c.br.Peek(1); err == nil && b[0] == 0 {
		_, _ = c.br.Discard(1)
		return errors.New("ipc: empty frame")
	}
	err := protodelim.UnmarshalOptions{MaxSize: int64(c.max)}.UnmarshalFrom(c.br, m)
	switch {
	case err == nil:
		return nil
	case err == io.EOF:
		return io.EOF
	default:
		return fmt.Errorf("ipc: read: %w", err)
	}
}

// Client is the cheshired side: sends ToAudio, receives FromAudio.
// Not goroutine-safe for writes: cheshired writes from the event multiplexer,
// reads happen in a separate goroutine.
type Client struct {
	c    *Conn
	conn net.Conn
}

func Dial(ctx context.Context, path string) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("ipc: dial %s: %w", path, err)
	}
	return &Client{c: NewConn(conn), conn: conn}, nil
}

func (cl *Client) Send(m proto.Message) error {
	if err := cl.c.WriteMessage(m); err != nil {
		return err
	}
	return nil
}

// RecvInto reads the next message into the given buffer m (reuse
// one *devicev1.FromAudio so as not to allocate per frame).
// Returns io.EOF on close; cheshired reconnects on that signal.
func (cl *Client) RecvInto(m proto.Message) error {
	return cl.c.ReadMessage(m)
}

func (cl *Client) Close() error { return cl.conn.Close() }

// Server is the audiod side: one listener, one active client.
type Server struct {
	ln net.Listener
}

func Listen(path string) (*Server, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("ipc: listen %s: %w", path, err)
	}
	return &Server{ln: ln}, nil
}

// Accept waits for a connection; a concurrent second client is refused
// (the caller handles it: the audio engine has a single session).
func (s *Server) Accept() (*Conn, net.Conn, error) {
	conn, err := s.ln.Accept()
	if err != nil {
		return nil, nil, fmt.Errorf("ipc: accept: %w", err)
	}
	return NewConn(conn), conn, nil
}

func (s *Server) Close() error { return s.ln.Close() }
