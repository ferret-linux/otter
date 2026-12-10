package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
)

// Daemon kinds, as a daemon's hello names itself.
const (
	KindUser   = "user"
	KindSystem = "system"
)

// Message types besides the requests.
const (
	TypeHello = "hello"
	TypeError = "error"
	TypeOK    = "ok"
)

// Requests a client makes once the hellos are exchanged. The user daemon
// serves subscribe, status and run_pass; the system daemon subscribe and
// the box requests.
const (
	RequestSubscribe     = "subscribe"
	RequestStatus        = "status"
	RequestRunPass       = "run_pass"
	RequestInspect       = "inspect"
	RequestProbeSessions = "probe_sessions"
	RequestStop          = "stop"
	RequestRemove        = "remove"
)

// Status codes of request errors.
const (
	CodeUnavailable = "daemon_unavailable"
	CodeOutdated    = "daemon_outdated"
	CodeRefused     = "request_refused"
)

const (
	// MaxRequest bounds a line a daemon reads from a client.
	MaxRequest = 4 << 10
	// MaxReply bounds a line a client reads from a daemon: a snapshot of
	// every box.
	MaxReply = 64 << 20
)

// ErrTooLong is returned for a line longer than the reader allows.
var ErrTooLong = errors.New("message too long")

// Error is an error in otter's ActionError shape. A request-level error
// names no manager or mode.
type Error struct {
	Manager    string `json:"manager,omitempty"`
	Rootful    *bool  `json:"rootful,omitempty"`
	StatusCode string `json:"status_code"`
	Detail     string `json:"detail"`
}

func (e *Error) Error() string { return e.Detail }

// Hello opens a connection in each direction.
type Hello struct {
	Type    string `json:"type"`
	BuildID string `json:"build_id"`
	// Kind is the daemon's kind, in the daemon's hello.
	Kind string `json:"kind,omitempty"`
}

// Request asks a daemon for something. A box request names its box by
// engine and full ID; stop and remove also carry its creation token, and
// probe_sessions the session PIDs it asks after.
type Request struct {
	Type          string `json:"type"`
	Manager       string `json:"manager,omitempty"`
	ID            string `json:"id,omitempty"`
	CreationToken string `json:"creation_token,omitempty"`
	PIDs          []int  `json:"pids,omitempty"`
}

// Box is a rootful box as the system daemon's inspect reads it: what a
// removal decision needs, with its state resolved as list resolves it.
type Box struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	ExitCode      int    `json:"exit_code"`
	State         string `json:"state"`
	CreationToken string `json:"creation_token"`
	CustomHome    string `json:"custom_home"`
}

// BoxReply answers a box request: the box for inspect, the boot ID and
// live sessions for probe_sessions, nothing more for stop and remove.
type BoxReply struct {
	Type   string         `json:"type"`
	Errors []Error        `json:"errors"`
	Box    *Box           `json:"box,omitempty"`
	BootID string         `json:"boot_id,omitempty"`
	Alive  map[int]uint64 `json:"alive,omitempty"`
}

// Reply answers a request that returns nothing but whether it worked.
type Reply struct {
	Type   string  `json:"type"`
	Errors []Error `json:"errors"`
}

// Conn is one end of a connection: lines of JSON, each at most limit bytes.
type Conn struct {
	net.Conn

	reader *bufio.Reader
	limit  int
}

// NewConn wraps c, reading lines of at most limit bytes.
func NewConn(c net.Conn, limit int) *Conn {
	return &Conn{Conn: c, reader: bufio.NewReaderSize(c, 64<<10), limit: limit}
}

// Send writes v as one line.
func (c *Conn) Send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode a message: %w", err)
	}
	if _, err := c.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("send a message: %w", err)
	}
	return nil
}

// Receive reads the next line, without its newline.
func (c *Conn) Receive() ([]byte, error) {
	var line []byte
	for {
		chunk, err := c.reader.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > c.limit+1 {
			return nil, ErrTooLong
		}
		switch {
		case err == nil:
			return bytes.TrimSuffix(line, []byte("\n")), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return nil, io.ErrUnexpectedEOF
		default:
			return nil, err //nolint:wrapcheck // callers test for io.EOF
		}
	}
}

// TypeOf is the type of a message line. otter writes type first, so a
// snapshot of every box is not read in full to learn it is one.
func TypeOf(line []byte) string {
	dec := json.NewDecoder(bytes.NewReader(line))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return ""
	}
	if key, err := dec.Token(); err == nil && key == "type" {
		value, _ := dec.Token()
		typ, _ := value.(string)
		return typ
	}
	var message struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(line, &message)
	return message.Type
}

// ReceiveInto reads the next line into v. A daemon's error reply comes
// back as its *Error.
func (c *Conn) ReceiveInto(v any) error {
	line, err := c.Receive()
	if err != nil {
		return err
	}
	if err := ReplyError(line); err != nil {
		return err
	}
	if err := json.Unmarshal(line, v); err != nil {
		return fmt.Errorf("read the daemon's reply: %w", err)
	}
	return nil
}

// Greet is the daemon's side of the hellos: it reads the client's and
// answers with its own, or with daemon_outdated when they were built
// apart.
func Greet(c *Conn, buildID, kind string) error {
	line, err := c.Receive()
	if err != nil {
		return fmt.Errorf("read the client's hello: %w", err)
	}
	var hello Hello
	if err := json.Unmarshal(line, &hello); err != nil || hello.Type != TypeHello {
		return errors.New("the client sent no hello")
	}
	if hello.BuildID != buildID {
		outdated := Outdated(kind)
		_ = c.Send(Reply{Type: TypeError, Errors: []Error{*outdated}})
		return outdated
	}
	return c.Send(Hello{Type: TypeHello, BuildID: buildID, Kind: kind})
}

// Outdated is the error for a client and a daemon of kind built from
// different binaries.
func Outdated(kind string) *Error {
	return &Error{
		StatusCode: CodeOutdated,
		Detail:     fmt.Sprintf("the %s daemon runs another build of otter: restart it", kind),
	}
}

// Open connects to the daemon serving dir and exchanges hellos. A daemon
// that isn't there gives daemon_unavailable; one built apart,
// daemon_outdated.
func Open(ctx context.Context, dir, buildID, kind string) (*Conn, error) {
	raw, err := Dial(ctx, dir)
	if err != nil {
		return nil, &Error{
			StatusCode: CodeUnavailable,
			Detail:     fmt.Sprintf("the %s daemon is not running: %v", kind, err),
		}
	}
	c := NewConn(raw, MaxReply)
	// A daemon that refuses a client may say why and close before the
	// hello arrives: its reply is still there to read.
	sendErr := c.Send(Hello{Type: TypeHello, BuildID: buildID})
	line, err := c.Receive()
	if err != nil {
		_ = c.Close()
		return nil, &Error{StatusCode: CodeUnavailable, Detail: fmt.Sprintf("the %s daemon: %v", kind, cmp.Or(sendErr, err))}
	}
	if err := ReplyError(line); err != nil {
		_ = c.Close()
		return nil, err
	}
	var hello Hello
	if err := json.Unmarshal(line, &hello); err != nil || hello.Type != TypeHello {
		_ = c.Close()
		return nil, &Error{StatusCode: CodeUnavailable, Detail: fmt.Sprintf("the %s daemon sent no hello", kind)}
	}
	if hello.BuildID != buildID {
		_ = c.Close()
		return nil, Outdated(kind)
	}
	return c, nil
}

// ReplyError is the first error of an error reply, nil for any other line.
func ReplyError(line []byte) error {
	if TypeOf(line) != TypeError {
		return nil
	}
	var reply Reply
	if err := json.Unmarshal(line, &reply); err != nil || len(reply.Errors) == 0 {
		return &Error{StatusCode: CodeUnavailable, Detail: "the daemon sent an unreadable error"}
	}
	return &reply.Errors[0]
}
