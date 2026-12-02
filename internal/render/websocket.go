package render

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// webSocketGUID is the fixed RFC 6455 key suffix.
	webSocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	// maxWebSocketMessage bounds one assembled message. A full-page capture of
	// a 4K page is a few megabytes of base64 and an accessibility tree of a
	// large application can be larger, so the cap is generous but finite.
	maxWebSocketMessage = 64 << 20

	// maxWebSocketWrite bounds one outgoing message. Every request this client
	// sends is a small JSON command; the cap makes an accidental giant write a
	// local error instead of a sidecar problem.
	maxWebSocketWrite = 8 << 20

	// webSocketHandshakeTimeout bounds the dial and upgrade handshake.
	webSocketHandshakeTimeout = 10 * time.Second

	// closeFrameTimeout bounds the best-effort close frame, so a peer that
	// stopped reading cannot hold the caller inside Close.
	closeFrameTimeout = time.Second
)

// Frame opcodes from RFC 6455 §5.2.
const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// errWebSocketProtocol reports a peer that violated the frame protocol.
var errWebSocketProtocol = errors.New("websocket protocol error")

// wsConn is a client-side RFC 6455 connection. It owns the socket and both
// directions of the frame codec; concurrent writes are serialized, and a
// single reader drives readMessage.
//
// The codec implements the subset one trusted local CDP peer needs. It verifies
// the accept key (the security-relevant check) and refuses a masked server
// frame, reserved bits, a fragmented or over-long control frame, a one-byte
// close payload, an assembled message over the cap, and non-UTF-8 text. It does
// not re-check the response's `Upgrade`/`Connection` headers: a peer that
// answered the handshake it was sent is the only one this client talks to, and a
// full conformance pass is not worth the code for that peer.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader

	writeMu   sync.Mutex
	readMu    sync.Mutex
	closeOnce sync.Once
	closed    bool
	closeMu   sync.Mutex
}

// dialWebSocket opens a WebSocket connection to rawURL. The optional bearer is
// sent in the upgrade request and never logged. The context bounds the dial,
// the TLS handshake, and the upgrade response.
func dialWebSocket(ctx context.Context, rawURL, bearer string) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse websocket URL: %w", err)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("websocket URL must use ws or wss, got %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("websocket URL has no host")
	}
	if u.User != nil {
		return nil, errors.New("websocket URL must not contain userinfo")
	}
	// A CDP endpoint is a bare address. A query or fragment would either be
	// dropped silently or reach the server as a surprise, so both are refused.
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("websocket URL must not contain a query or fragment")
	}
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}

	dialCtx, cancel := context.WithTimeout(ctx, webSocketHandshakeTimeout)
	defer cancel()
	dialer := &net.Dialer{}
	address, err := webSocketAddress(u)
	if err != nil {
		return nil, err
	}
	conn, err := dialer.DialContext(dialCtx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", address, err)
	}
	if u.Scheme == "wss" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS handshake with %s: %w", u.Host, err)
		}
		conn = tlsConn
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket key: %w", err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	var request strings.Builder
	fmt.Fprintf(&request, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&request, "Host: %s\r\n", u.Host)
	request.WriteString("Upgrade: websocket\r\n")
	request.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&request, "Sec-WebSocket-Key: %s\r\n", key)
	request.WriteString("Sec-WebSocket-Version: 13\r\n")
	if bearer != "" {
		fmt.Fprintf(&request, "Authorization: Bearer %s\r\n", bearer)
	}
	request.WriteString("\r\n")

	if err := dialCtx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if deadline, ok := dialCtx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("set websocket handshake deadline: %w", err)
		}
	}
	if _, err := io.WriteString(conn, request.String()); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write websocket handshake: %w", err)
	}
	br := bufio.NewReaderSize(conn, 32<<10)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read websocket handshake: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		_ = conn.Close()
		message := strings.TrimSpace(string(detail))
		if message == "" {
			return nil, fmt.Errorf("websocket upgrade refused: %s", resp.Status)
		}
		return nil, fmt.Errorf("websocket upgrade refused: %s: %s", resp.Status, message)
	}
	// A 101 response has no body; the buffered reader now holds frame bytes.
	_ = resp.Body.Close()
	if err := verifyWebSocketAccept(resp.Header.Get("Sec-WebSocket-Accept"), key); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// The handshake deadline covered dial and upgrade; callers bound the
	// exchange with their own context and deadlines from here on. A failure to
	// clear it would leave every later read on an expired deadline, so it drops
	// the connection rather than handing back one that cannot be used.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clear websocket handshake deadline: %w", err)
	}
	return &wsConn{conn: conn, br: br}, nil
}

// webSocketAddress returns the host:port to dial for one WebSocket URL. A URL
// that names no port is valid (an operator endpoint can be a bare host), so the
// scheme's default port fills in rather than reaching the dialer as an address
// it cannot resolve.
func webSocketAddress(u *url.URL) (string, error) {
	if u.Port() != "" {
		return u.Host, nil
	}
	switch u.Scheme {
	case "ws":
		return net.JoinHostPort(u.Hostname(), "80"), nil
	case "wss":
		return net.JoinHostPort(u.Hostname(), "443"), nil
	default:
		return "", fmt.Errorf("websocket URL must use ws or wss, got %q", u.Scheme)
	}
}

// verifyWebSocketAccept checks the server's Sec-WebSocket-Accept value.
func verifyWebSocketAccept(got, key string) error {
	sum := sha1.Sum([]byte(key + webSocketGUID))
	want := base64.StdEncoding.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("%w: Sec-WebSocket-Accept does not match the key", errWebSocketProtocol)
	}
	return nil
}

// readMessage returns one complete data message. Control frames are handled
// internally: a ping is answered with a pong, a close is acknowledged and
// reported as io.EOF. Only text messages are accepted because CDP is JSON.
func (c *wsConn) readMessage() ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var assembled []byte
	inProgress := false
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch opcode {
		case opPing:
			if err := c.writeFrame(opPong, payload); err != nil {
				return nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			// RFC 6455 §5.5.1: a close frame carries no payload or at least two
			// bytes, so a one-byte payload is a protocol error rather than an
			// empty reason to echo back.
			if len(payload) == 1 {
				return nil, fmt.Errorf("%w: close frame payload is one byte", errWebSocketProtocol)
			}
			_ = c.writeFrame(opClose, payload)
			c.closeSocket()
			return nil, io.EOF
		case opContinuation:
			if !inProgress {
				return nil, fmt.Errorf("%w: continuation without a start frame", errWebSocketProtocol)
			}
			if len(assembled)+len(payload) > maxWebSocketMessage {
				return nil, fmt.Errorf("%w: message exceeds %d bytes", errWebSocketProtocol, maxWebSocketMessage)
			}
			assembled = append(assembled, payload...)
			inProgress = !fin
			if fin {
				if !utf8.Valid(assembled) {
					return nil, fmt.Errorf("%w: text message is not valid UTF-8", errWebSocketProtocol)
				}
				return assembled, nil
			}
		case opText:
			if inProgress {
				return nil, fmt.Errorf("%w: new data frame while a message is in progress", errWebSocketProtocol)
			}
			if len(payload) > maxWebSocketMessage {
				return nil, fmt.Errorf("%w: message exceeds %d bytes", errWebSocketProtocol, maxWebSocketMessage)
			}
			assembled = append(assembled[:0], payload...)
			inProgress = !fin
			if fin {
				if !utf8.Valid(assembled) {
					return nil, fmt.Errorf("%w: text message is not valid UTF-8", errWebSocketProtocol)
				}
				return assembled, nil
			}
		case opBinary:
			return nil, fmt.Errorf("%w: binary messages are not supported", errWebSocketProtocol)
		default:
			return nil, fmt.Errorf("%w: reserved opcode %#x", errWebSocketProtocol, opcode)
		}
	}
}

// readFrame reads one frame header and payload. A server frame must be
// unmasked, and a control frame must be final and at most 125 bytes.
func (c *wsConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var header [2]byte
	if _, err := io.ReadFull(c.br, header[:]); err != nil {
		return false, 0, nil, err
	}
	fin = header[0]&0x80 != 0
	if header[0]&0x70 != 0 {
		return false, 0, nil, fmt.Errorf("%w: reserved bits are set", errWebSocketProtocol)
	}
	opcode = header[0] & 0x0F
	masked := header[1]&0x80 != 0
	length := int64(header[1] & 0x7F)
	switch length {
	case 126:
		var extended [2]byte
		if _, err := io.ReadFull(c.br, extended[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(extended[:]))
	case 127:
		var extended [8]byte
		if _, err := io.ReadFull(c.br, extended[:]); err != nil {
			return false, 0, nil, err
		}
		unsigned := binary.BigEndian.Uint64(extended[:])
		if unsigned > 1<<62 {
			return false, 0, nil, fmt.Errorf("%w: frame length is out of range", errWebSocketProtocol)
		}
		length = int64(unsigned)
	}
	if masked {
		return false, 0, nil, fmt.Errorf("%w: server frames must not be masked", errWebSocketProtocol)
	}
	if opcode >= opClose {
		if !fin {
			return false, 0, nil, fmt.Errorf("%w: fragmented control frame", errWebSocketProtocol)
		}
		if length > 125 {
			return false, 0, nil, fmt.Errorf("%w: control frame exceeds 125 bytes", errWebSocketProtocol)
		}
	}
	if length > maxWebSocketMessage {
		return false, 0, nil, fmt.Errorf("%w: frame exceeds %d bytes", errWebSocketProtocol, maxWebSocketMessage)
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	return fin, opcode, payload, nil
}

// writeText sends one unfragmented text message.
func (c *wsConn) writeText(payload []byte) error {
	if !utf8.Valid(payload) {
		return errors.New("websocket text payload is not valid UTF-8")
	}
	if len(payload) > maxWebSocketWrite {
		return fmt.Errorf("websocket message exceeds %d bytes", maxWebSocketWrite)
	}
	return c.writeFrame(opText, payload)
}

// writeFrame sends one final frame. Client frames are always masked.
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return net.ErrClosed
	}
	if opcode >= opClose {
		// RFC 6455 §5.5: a control frame carries at most 125 bytes.
		if len(payload) > 125 {
			return fmt.Errorf("%w: control frame exceeds 125 bytes", errWebSocketProtocol)
		}
	} else if len(payload) > maxWebSocketWrite {
		return fmt.Errorf("websocket message exceeds %d bytes", maxWebSocketWrite)
	}

	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case length <= 0xFFFF:
		header = append(header, 0x80|126, 0, 0)
		binary.BigEndian.PutUint16(header[len(header)-2:], uint16(length))
	default:
		header = append(header, 0x80|127, 0, 0, 0, 0, 0, 0, 0, 0)
		binary.BigEndian.PutUint64(header[len(header)-8:], uint64(length))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return fmt.Errorf("websocket mask: %w", err)
	}
	header = append(header, mask[:]...)

	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	// One write keeps the header and masked payload together when the kernel
	// accepts it; net.Conn does not guarantee atomicity across writes anyway,
	// but a single buffer avoids a partial header reaching the wire.
	buf := make([]byte, 0, len(header)+len(masked))
	buf = append(buf, header...)
	buf = append(buf, masked...)
	_, err := c.conn.Write(buf)
	return err
}

// Close sends a close frame and closes the underlying socket, so a peer sees a
// clean shutdown rather than a dropped connection. It is best-effort and safe to
// call more than once.
func (c *wsConn) Close() error {
	c.closeOnce.Do(func() {
		// A peer that stopped reading must not block the caller, and a frame on
		// an already-closed socket is expected to fail, so both steps are
		// best-effort: the socket is closed unconditionally below.
		_ = c.conn.SetDeadline(time.Now().Add(closeFrameTimeout))
		_ = c.writeFrame(opClose, nil)
		c.closeSocket()
	})
	return nil
}

// closeSocket marks the connection closed and closes the socket.
func (c *wsConn) closeSocket() {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	_ = c.conn.Close()
}

// isClosed reports whether closeSocket has run.
func (c *wsConn) isClosed() bool {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	return c.closed
}
