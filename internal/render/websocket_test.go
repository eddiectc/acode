package render

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rawServer starts a WebSocket server whose connection is driven by handler.
func rawServer(t *testing.T, handler func(conn net.Conn, reader *bufio.Reader, request *http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("response writer cannot hijack")
			return
		}
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + webSocketGUID))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		if r.URL.Path == "/bad-accept" {
			accept = "wrong"
		}
		if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n"); err != nil {
			t.Errorf("write handshake: %v", err)
			return
		}
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Errorf("set connection deadline: %v", err)
			return
		}
		handler(conn, rw.Reader, r)
	}))
	t.Cleanup(server.Close)
	return server
}

// serverWebSocketURL converts a test server URL to a ws URL.
func serverWebSocketURL(server *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + path
}

// writeServerFrame writes one unmasked frame.
func writeServerFrame(t *testing.T, conn net.Conn, fin bool, opcode byte, payload []byte, masked bool) {
	t.Helper()
	header := rawFrameHeader(fin, opcode, len(payload))
	if masked {
		header[1] |= 0x80
		mask := []byte{1, 2, 3, 4}
		header = append(header, mask...)
		encoded := make([]byte, len(payload))
		for i, b := range payload {
			encoded[i] = b ^ mask[i%4]
		}
		payload = encoded
	}
	if _, err := conn.Write(append(header, payload...)); err != nil {
		t.Errorf("write server frame: %v", err)
	}
}

// rawFrameHeader returns one unmasked frame header for a payload of length
// bytes.
func rawFrameHeader(fin bool, opcode byte, length int) []byte {
	first := opcode
	if fin {
		first |= 0x80
	}
	header := []byte{first}
	switch {
	case length < 126:
		header = append(header, byte(length))
	case length <= 0xFFFF:
		header = append(header, 126, 0, 0)
		binary.BigEndian.PutUint16(header[len(header)-2:], uint16(length))
	default:
		header = append(header, 127, 0, 0, 0, 0, 0, 0, 0, 0)
		binary.BigEndian.PutUint64(header[len(header)-8:], uint64(length))
	}
	return header
}

// readServerMessage reads one client message.
func readServerMessage(t *testing.T, conn net.Conn, reader *bufio.Reader) (byte, []byte) {
	t.Helper()
	var first [2]byte
	if _, err := io.ReadFull(reader, first[:]); err != nil {
		t.Errorf("read frame: %v", err)
		return 0, nil
	}
	opcode := first[0] & 0x0F
	length := int(first[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Errorf("read extended length: %v", err)
			return 0, nil
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			t.Errorf("read extended length: %v", err)
			return 0, nil
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	if first[1]&0x80 == 0 {
		t.Errorf("client frame was not masked")
	}
	var mask [4]byte
	if _, err := io.ReadFull(reader, mask[:]); err != nil {
		t.Errorf("read mask: %v", err)
		return 0, nil
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Errorf("read payload: %v", err)
		return 0, nil
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return opcode, payload
}

func TestWebSocketAddressDefaultsThePort(t *testing.T) {
	// ValidateEndpointURL accepts a ws(s) URL with no port, so the dialer fills in
	// the scheme default instead of failing with "missing port in address".
	for raw, want := range map[string]string{
		"ws://sidecar/devtools/browser":        "sidecar:80",
		"wss://sidecar/devtools/browser":       "sidecar:443",
		"ws://127.0.0.1:9222/devtools/browser": "127.0.0.1:9222",
		"wss://[::1]/devtools/browser":         "[::1]:443",
	} {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		got, err := webSocketAddress(parsed)
		if err != nil {
			t.Fatalf("webSocketAddress(%q): %v", raw, err)
		}
		if got != want {
			t.Errorf("webSocketAddress(%q) = %q, want %q", raw, got, want)
		}
	}
	if _, err := webSocketAddress(&url.URL{Scheme: "http", Host: "sidecar"}); err == nil {
		t.Error("an http scheme was accepted as a dial address")
	}
}

func TestWebSocketRejectsAOneByteClose(t *testing.T) {
	// RFC 6455 §5.5.1 forbids a one-byte close payload; echoing it would report
	// a protocol violation as a clean end of stream.
	server := rawServer(t, func(conn net.Conn, _ *bufio.Reader, _ *http.Request) {
		writeServerFrame(t, conn, true, opClose, []byte{0x03}, false)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	if _, err := ws.readMessage(); !errors.Is(err, errWebSocketProtocol) {
		t.Fatalf("err = %v, want protocol error", err)
	}
}

func TestWebSocketFragmentedMessage(t *testing.T) {
	server := rawServer(t, func(conn net.Conn, _ *bufio.Reader, _ *http.Request) {
		writeServerFrame(t, conn, false, opText, []byte(`{"Result":`), false)
		writeServerFrame(t, conn, true, opContinuation, []byte(`true}`), false)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	message, err := ws.readMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(message) != `{"Result":true}` {
		t.Errorf("message = %q", message)
	}
}

func TestWebSocketAnswersPing(t *testing.T) {
	server := rawServer(t, func(conn net.Conn, reader *bufio.Reader, _ *http.Request) {
		writeServerFrame(t, conn, true, opPing, []byte("hi"), false)
		opcode, payload := readServerMessage(t, conn, reader)
		if opcode != opPong || string(payload) != "hi" {
			t.Errorf("pong = %#x %q", opcode, payload)
		}
		writeServerFrame(t, conn, true, opText, []byte("done"), false)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	message, err := ws.readMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(message) != "done" {
		t.Errorf("message = %q", message)
	}
}

func TestWebSocketRefusesAQueryOrFragment(t *testing.T) {
	server := rawServer(t, func(net.Conn, *bufio.Reader, *http.Request) {})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, path := range []string{"/x?a=1", "/x#f"} {
		if _, err := dialWebSocket(ctx, serverWebSocketURL(server, path), ""); err == nil {
			t.Errorf("dialWebSocket(%q) accepted a query or fragment", path)
		}
	}
}

func TestWebSocketRejectsMaskedServerFrame(t *testing.T) {
	server := rawServer(t, func(conn net.Conn, _ *bufio.Reader, _ *http.Request) {
		writeServerFrame(t, conn, true, opText, []byte(`{}`), true)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	if _, err := ws.readMessage(); !errors.Is(err, errWebSocketProtocol) {
		t.Fatalf("err = %v, want protocol error", err)
	}
}

func TestWebSocketRejectsBadAccept(t *testing.T) {
	server := rawServer(t, func(net.Conn, *bufio.Reader, *http.Request) {})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := dialWebSocket(ctx, serverWebSocketURL(server, "/bad-accept"), ""); !errors.Is(err, errWebSocketProtocol) {
		t.Fatalf("err = %v, want protocol error", err)
	}
}

func TestWebSocketSendsBearerAndHost(t *testing.T) {
	type upgrade struct{ auth, host string }
	seen := make(chan upgrade, 1)
	server := rawServer(t, func(_ net.Conn, _ *bufio.Reader, request *http.Request) {
		seen <- upgrade{auth: request.Header.Get("Authorization"), host: request.Host}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "secret-token")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	wantHost := strings.TrimPrefix(strings.TrimSuffix(server.URL, "/"), "http://")
	select {
	case got := <-seen:
		if got.auth != "Bearer secret-token" {
			t.Errorf("authorization = %q", got.auth)
		}
		if got.host != wantHost {
			t.Errorf("host = %q, want %q", got.host, wantHost)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not observe the upgrade")
	}
}

// observedFrame is one client frame a test server read back.
type observedFrame struct {
	opcode  byte
	payload []byte
}

func TestWebSocketRejectsInvalidFrames(t *testing.T) {
	// Each case is a frame the codec must refuse as a protocol error rather
	// than hand its payload to the CDP decoder.
	cases := map[string]struct {
		write func(t *testing.T, conn net.Conn)
		why   string
	}{
		"binary message": {
			write: func(t *testing.T, conn net.Conn) {
				writeServerFrame(t, conn, true, opBinary, []byte{0x01, 0x02}, false)
			},
			why: "CDP is JSON text",
		},
		"reserved bits": {
			write: func(t *testing.T, conn net.Conn) {
				_, _ = conn.Write([]byte{0x80 | 0x40 | opText, 0x00})
			},
			why: "no extension was negotiated",
		},
		"fragmented control frame": {
			write: func(t *testing.T, conn net.Conn) {
				writeServerFrame(t, conn, false, opPing, nil, false)
			},
			why: "control frames must be final",
		},
		"over-long control frame": {
			write: func(t *testing.T, conn net.Conn) {
				writeServerFrame(t, conn, true, opPing, make([]byte, 126), false)
			},
			why: "control payloads are at most 125 bytes",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			server := rawServer(t, func(conn net.Conn, _ *bufio.Reader, _ *http.Request) {
				test.write(t, conn)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			defer func() { _ = ws.Close() }()
			if _, err := ws.readMessage(); !errors.Is(err, errWebSocketProtocol) {
				t.Fatalf("%s: err = %v, want protocol error", test.why, err)
			}
		})
	}
}

func TestWebSocketEchoesAValidClose(t *testing.T) {
	// A peer's close is acknowledged with the same payload and reported as a
	// clean end of stream. The echo is read back, so a silent drop is caught.
	closePayload := []byte{0x03, 0xE8}
	seen := make(chan observedFrame, 1)
	server := rawServer(t, func(conn net.Conn, reader *bufio.Reader, _ *http.Request) {
		writeServerFrame(t, conn, true, opClose, closePayload, false)
		opcode, payload := readServerMessage(t, conn, reader)
		seen <- observedFrame{opcode: opcode, payload: payload}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	defer func() { _ = ws.Close() }()
	if _, err := ws.readMessage(); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF", err)
	}
	select {
	case got := <-seen:
		if got.opcode != opClose || !bytes.Equal(got.payload, closePayload) {
			t.Errorf("close echo = %#x %v, want opClose %v", got.opcode, got.payload, closePayload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not see the close echo")
	}
}

func TestWebSocketCloseSendsOneCloseFrame(t *testing.T) {
	// A strict peer logs a connection dropped without a close frame, so Close
	// sends one first; a second Close must not send another, which the EOF read
	// after the frame proves.
	type observation struct {
		opcode   byte
		payload  []byte
		trailing error
	}
	seen := make(chan observation, 1)
	server := rawServer(t, func(conn net.Conn, reader *bufio.Reader, _ *http.Request) {
		opcode, payload := readServerMessage(t, conn, reader)
		_, err := reader.ReadByte()
		seen <- observation{opcode: opcode, payload: payload, trailing: err}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, serverWebSocketURL(server, "/x"), "")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := ws.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	select {
	case got := <-seen:
		if got.opcode != opClose || len(got.payload) != 0 {
			t.Fatalf("close frame = %#x %v, want opClose with no payload", got.opcode, got.payload)
		}
		if !errors.Is(got.trailing, io.EOF) {
			t.Fatalf("another frame followed the close frame: %v", got.trailing)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not send a close frame")
	}
}

// zeroReader yields zeros without a buffer behind them, so the assembled-cap
// test streams its payload instead of allocating it twice.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestWebSocketCapsAnAssembledMessage(t *testing.T) {
	// A 64 MiB frame is legal on its own, so the assembled cap is reached by a
	// continuation that takes the message over it. The frames are generated on
	// the fly and only the reader is exercised, because the point is the size.
	stream := io.MultiReader(
		bytes.NewReader(rawFrameHeader(false, opText, maxWebSocketMessage)),
		io.LimitReader(zeroReader{}, maxWebSocketMessage),
		bytes.NewReader(rawFrameHeader(true, opContinuation, 1)),
		bytes.NewReader([]byte{'a'}),
	)
	ws := &wsConn{br: bufio.NewReaderSize(stream, 32<<10)}
	if _, err := ws.readMessage(); !errors.Is(err, errWebSocketProtocol) {
		t.Fatalf("err = %v, want protocol error", err)
	}
}
