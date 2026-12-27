package render

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// fakeCDP is a minimal CDP server over the WebSocket transport the tool uses.
// It is deliberately not a browser: every measurement answer is scripted, and
// the tests assert the protocol sequence the tool produced.
type fakeCDP struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	commands []fakeCommand
	state    fakeState
	conns    []*fakeConn
}

// fakeCommand is one recorded command.
type fakeCommand struct {
	Method  string
	Params  jsontext.Value
	Session string
}

// fakeState is the scripted browser state one test controls.
type fakeState struct {
	url      string
	title    string
	measure  string
	center   string
	clipRect string
	focus    string
	wait     bool

	contentWidth  float64
	contentHeight float64
	viewWidth     float64
	viewHeight    float64

	ax         []axNode
	screenshot []byte
	targets    []targetInfo
	// axRaw replaces the accessibility answer with verbatim JSON, so a test can
	// send a value a Go string cannot hold: an unpaired surrogate escape.
	axRaw string
	// urlRaw does the same for the location.href answer, which travels inside
	// the evaluate envelope rather than as a scripted measurement.
	urlRaw string
	// frameRaw does the same for Page.getFrameTree, whose frame object carries
	// the document URL the page influences.
	frameRaw string

	navigateOnClick  string
	popupOnClick     *targetInfo
	silentNavigation bool
	// silentClickNavigation models a click handler that moves the document
	// without the engine reporting a load for it.
	silentClickNavigation bool
	// navigateOnMeasure moves the document to this URL after the measurement
	// script answers, which is the window a post-capture check must close.
	navigateOnMeasure string
	// ignoreNavigateURL keeps the scripted document URL, so a test can model an
	// engine that reports a document other than the one requested.
	ignoreNavigateURL bool
	// rotateSessionOnClick models an engine that attaches a new CDP session to
	// the page after a navigation and delivers the new document's events there.
	rotateSessionOnClick bool
	// announceAttach names a session the engine announces for the page target in
	// reply to Target.attachToTarget. Engines that auto-attach do this, and the
	// announcement races the tool binding the target unless both are guarded.
	announceAttach string
	// announceAttachFirst sends the announcement before the attach reply, which
	// is the order that reaches the read loop while the target is still unbound.
	announceAttachFirst bool
	// failLayoutMetrics reports a command error for Page.getLayoutMetrics, which
	// is how an engine without the command answers.
	failLayoutMetrics bool
	// failFrameTree reports a command error for Page.getFrameTree, so a test can
	// drive the failure path of preparing a freshly created page target.
	failFrameTree bool
	// failAttach reports a command error for Target.attachToTarget, which leaves
	// a created target bound to nothing.
	failAttach bool
}

// newFakeCDP starts a fake browser.
func newFakeCDP(t *testing.T) *fakeCDP {
	t.Helper()
	f := &fakeCDP{
		t: t,
		state: fakeState{
			title:         "Fake page",
			contentWidth:  1440,
			contentHeight: 2000,
			viewWidth:     1440,
			viewHeight:    900,
			targets:       []targetInfo{{TargetID: "target-1", Type: "page", URL: "about:blank"}},
		},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handleHTTP))
	t.Cleanup(func() {
		f.server.Close()
		f.closeConns()
	})
	return f
}

// endpoint returns the http discovery endpoint.
func (f *fakeCDP) endpoint() string { return f.server.URL }

// wsEndpoint returns the direct browser WebSocket URL.
func (f *fakeCDP) wsEndpoint() string {
	return "ws" + strings.TrimPrefix(f.server.URL, "http") + "/devtools/browser"
}

// setState mutates the scripted browser state under the lock.
func (f *fakeCDP) setState(mutate func(*fakeState)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mutate(&f.state)
}

// recorded returns a copy of every command so far.
func (f *fakeCDP) recorded() []fakeCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCommand(nil), f.commands...)
}

// count returns how many commands of a method were recorded.
func (f *fakeCDP) count(method string) int {
	count := 0
	for _, command := range f.recorded() {
		if command.Method == method {
			count++
		}
	}
	return count
}

// documentURL returns the scripted document URL under the lock.
func (f *fakeCDP) documentURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.url
}

// closeConns closes every served connection.
func (f *fakeCDP) closeConns() {
	f.mu.Lock()
	conns := append([]*fakeConn(nil), f.conns...)
	f.mu.Unlock()
	for _, conn := range conns {
		_ = conn.conn.Close()
	}
}

// handleHTTP serves discovery and the WebSocket upgrade.
func (f *fakeCDP) handleHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/json/version":
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"Browser":"Fake/1.0","webSocketDebuggerUrl":%q}`, f.wsEndpoint())
	case "/devtools/browser":
		f.serveWebSocket(w, r)
	default:
		http.NotFound(w, r)
	}
}

// serveWebSocket completes the upgrade and reads commands.
func (f *fakeCDP) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		f.t.Errorf("response writer cannot hijack")
		return
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		f.t.Errorf("hijack: %v", err)
		return
	}
	if r.Header.Get("Upgrade") != "websocket" {
		_, _ = fmt.Fprint(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
		_ = conn.Close()
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(key + webSocketGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
	client := &fakeConn{conn: conn, br: rw.Reader, browser: f}
	f.mu.Lock()
	f.conns = append(f.conns, client)
	f.mu.Unlock()
	client.serve()
}

// fakeConn is one server-side WebSocket connection.
type fakeConn struct {
	conn    net.Conn
	br      *bufio.Reader
	browser *fakeCDP
	writeMu sync.Mutex
}

// serve reads commands until the peer closes.
func (c *fakeConn) serve() {
	defer func() { _ = c.conn.Close() }()
	for {
		data, err := c.readMessage()
		if err != nil {
			return
		}
		var request rpcMessage
		if err := jsonv2.Unmarshal(data, &request); err != nil {
			return
		}
		c.browser.handleCommand(c, request)
	}
}

// reportWriteError reports unexpected fake-server write failures; a peer that
// has already closed its side is expected teardown, not a test failure.
func (c *fakeConn) reportWriteError(what string, err error) {
	if errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return
	}
	c.browser.t.Errorf("%s: %v", what, err)
}

// send writes one event.
func (c *fakeConn) send(method string, params any, session string) {
	message := map[string]any{"method": method}
	if params != nil {
		message["params"] = params
	}
	if session != "" {
		message["sessionId"] = session
	}
	encoded, err := jsonv2.Marshal(message)
	if err != nil {
		c.browser.t.Errorf("marshal event %s: %v", method, err)
		return
	}
	if err := c.writeFrame(opText, encoded); err != nil {
		c.reportWriteError("write event "+method, err)
	}
}

// respond writes one command result.
func (c *fakeConn) respond(id int64, result any) {
	message := map[string]any{"id": id, "result": result}
	if result == nil {
		message["result"] = map[string]any{}
	}
	encoded, err := jsonv2.Marshal(message)
	if err != nil {
		c.browser.t.Errorf("marshal response: %v", err)
		return
	}
	if err := c.writeFrame(opText, encoded); err != nil {
		c.reportWriteError("write response", err)
	}
}

// respondRaw writes one command result verbatim, for a result that carries JSON
// a Go value cannot represent.
func (c *fakeConn) respondRaw(id int64, result string) {
	encoded := []byte(fmt.Sprintf(`{"id":%d,"result":%s}`, id, result))
	if err := c.writeFrame(opText, encoded); err != nil {
		c.reportWriteError("write raw response", err)
	}
}

// respondError writes one command error.
func (c *fakeConn) respondError(id int64, message string) {
	encoded, err := jsonv2.Marshal(map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": message}})
	if err != nil {
		c.browser.t.Errorf("marshal error response: %v", err)
		return
	}
	if err := c.writeFrame(opText, encoded); err != nil {
		c.reportWriteError("write error response", err)
	}
}

// handleCommand routes one command and then sends any follow-up events.
func (f *fakeCDP) handleCommand(c *fakeConn, request rpcMessage) {
	f.mu.Lock()
	f.commands = append(f.commands, fakeCommand{Method: request.Method, Params: request.Params, Session: request.SessionID})
	state := f.state
	f.mu.Unlock()

	switch request.Method {
	case "Target.createTarget":
		c.respond(request.ID, map[string]any{"targetId": "target-1"})
	case "Target.attachToTarget":
		if state.failAttach {
			c.respondError(request.ID, "Target.attachToTarget is not available")
			return
		}
		if state.announceAttach != "" && state.announceAttachFirst {
			// An auto-attaching engine can announce the session before the attach
			// reply is written, so the tool learns of it while still unbound.
			c.announceAttach(state.announceAttach)
		}
		c.respond(request.ID, map[string]any{"sessionId": "session-1"})
		if state.announceAttach != "" && !state.announceAttachFirst {
			c.announceAttach(state.announceAttach)
		}
	case "Page.enable", "Page.setLifecycleEventsEnabled", "Target.setDiscoverTargets", "Accessibility.enable",
		"Emulation.setDeviceMetricsOverride", "Emulation.setEmulatedMedia":
		c.respond(request.ID, map[string]any{})
	case "Page.getFrameTree":
		if state.failFrameTree {
			c.respondError(request.ID, "Page.getFrameTree is not available")
			return
		}
		if state.frameRaw != "" {
			c.respondRaw(request.ID, state.frameRaw)
			return
		}
		c.respond(request.ID, map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "frame-1"}}})
	case "Page.navigate":
		var params struct {
			URL string `json:"url"`
		}
		_ = jsonv2.Unmarshal(request.Params, &params)
		if !state.ignoreNavigateURL {
			f.setState(func(s *fakeState) { s.url = params.URL })
		}
		c.respond(request.ID, map[string]any{"frameId": "frame-1", "loaderId": "loader-1"})
		if !state.silentNavigation {
			if strings.Contains(params.URL, "#") {
				c.send("Page.navigatedWithinDocument", map[string]any{"frameId": "frame-1"}, "session-1")
			} else {
				c.send("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "frame-1", "url": params.URL}}, "session-1")
				c.send("Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "name": "load"}, "session-1")
			}
		}
	case "Page.getLayoutMetrics":
		if state.failLayoutMetrics {
			c.respondError(request.ID, "Page.getLayoutMetrics is not available")
			return
		}
		c.respond(request.ID, map[string]any{
			"cssContentSize":    map[string]any{"width": state.contentWidth, "height": state.contentHeight},
			"cssLayoutViewport": map[string]any{"clientWidth": state.viewWidth, "clientHeight": state.viewHeight},
		})
	case "Runtime.evaluate":
		f.handleEvaluate(c, request, state)
	case "Accessibility.getFullAXTree":
		if state.axRaw != "" {
			c.respondRaw(request.ID, state.axRaw)
			return
		}
		c.respond(request.ID, map[string]any{"nodes": state.ax})
	case "Input.dispatchMouseEvent":
		var params struct {
			Type string `json:"type"`
		}
		_ = jsonv2.Unmarshal(request.Params, &params)
		c.respond(request.ID, map[string]any{})
		if params.Type == "mouseReleased" {
			f.handleClick(c, state)
		}
	case "Input.insertText", "Input.dispatchKeyEvent":
		c.respond(request.ID, map[string]any{})
	case "Target.getTargets":
		c.respond(request.ID, map[string]any{"targetInfos": state.targets})
	case "Target.closeTarget":
		var params struct {
			TargetID string `json:"targetId"`
		}
		_ = jsonv2.Unmarshal(request.Params, &params)
		f.setState(func(s *fakeState) {
			kept := s.targets[:0]
			for _, info := range s.targets {
				if info.TargetID != params.TargetID {
					kept = append(kept, info)
				}
			}
			s.targets = kept
		})
		c.respond(request.ID, map[string]any{"success": true})
	case "Page.captureScreenshot":
		c.respond(request.ID, map[string]any{"data": base64.StdEncoding.EncodeToString(state.screenshot)})
	default:
		c.respond(request.ID, map[string]any{})
	}
}

// handleEvaluate answers the fixed scripts the tool sends.
func (f *fakeCDP) handleEvaluate(c *fakeConn, request rpcMessage, state fakeState) {
	var params struct {
		Expression string `json:"expression"`
	}
	if err := jsonv2.Unmarshal(request.Params, &params); err != nil {
		c.respondError(request.ID, "bad evaluate params")
		return
	}
	expression := params.Expression
	var value any
	switch {
	case strings.Contains(expression, "/*web_render:measure*/"):
		value = state.measure
		if state.navigateOnMeasure != "" {
			next := state.navigateOnMeasure
			f.setState(func(s *fakeState) { s.url = next })
		}
	case strings.Contains(expression, "/*web_render:center*/"):
		value = state.center
		if value == "" {
			value = `{"x":10,"y":20,"width":40,"height":20}`
		}
	case strings.Contains(expression, "/*web_render:cliprect*/"):
		value = state.clipRect
		if value == "" {
			value = `{"x":5,"y":6,"width":30.4,"height":40.2}`
		}
	case strings.Contains(expression, "/*web_render:focus*/"), strings.Contains(expression, "/*web_render:scrollto*/"), strings.Contains(expression, "/*web_render:scrollby*/"):
		value = state.focus
		if value == "" {
			value = "ok"
		}
	case strings.Contains(expression, "/*web_render:wait*/"):
		value = state.wait
	case expression == "location.href" && state.urlRaw != "":
		c.respondRaw(request.ID, `{"result":{"type":"string","value":`+state.urlRaw+`}}`)
	case expression == "location.href":
		value = state.url
	case expression == "document.title":
		value = state.title
	default:
		value = "ok"
	}
	c.respond(request.ID, map[string]any{"result": map[string]any{"type": valueType(value), "value": value}})
}

// valueType names the CDP remote-object type of a scripted value.
func valueType(value any) string {
	switch value.(type) {
	case bool:
		return "boolean"
	case float64, int:
		return "number"
	default:
		return "string"
	}
}

// announceAttach reports a session the engine bound to the page target.
func (c *fakeConn) announceAttach(session string) {
	c.send("Target.attachedToTarget", map[string]any{
		"sessionId":  session,
		"targetInfo": map[string]any{"targetId": "target-1", "type": "page"},
	}, "")
}

// handleClick runs the scripted consequence of a click.
func (f *fakeCDP) handleClick(c *fakeConn, state fakeState) {
	if state.rotateSessionOnClick && state.navigateOnClick != "" {
		// The new session is announced first, exactly as a re-attaching engine
		// does, and every later event for the document arrives on it.
		c.announceAttach("session-2")
	}
	if state.popupOnClick != nil {
		popup := *state.popupOnClick
		f.setState(func(s *fakeState) {
			s.targets = append(s.targets, popup)
		})
		c.send("Target.targetCreated", map[string]any{"targetInfo": popup}, "")
	}
	if state.navigateOnClick != "" {
		next := state.navigateOnClick
		f.setState(func(s *fakeState) { s.url = next })
		if state.silentClickNavigation {
			return
		}
		session := "session-1"
		if state.rotateSessionOnClick {
			session = "session-2"
		}
		c.send("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "frame-1", "url": next}}, session)
		c.send("Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "name": "load"}, session)
	}
}

// readMessage reads one complete client message, answering pings.
func (c *fakeConn) readMessage() ([]byte, error) {
	var assembled []byte
	inProgress := false
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch opcode {
		case opPing:
			_ = c.writeFrame(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			_ = c.writeFrame(opClose, payload)
			return nil, io.EOF
		case opContinuation:
			if !inProgress {
				return nil, fmt.Errorf("unexpected continuation")
			}
			assembled = append(assembled, payload...)
			if fin {
				return assembled, nil
			}
		case opText:
			if inProgress {
				return nil, fmt.Errorf("nested text frame")
			}
			assembled = append(assembled[:0], payload...)
			inProgress = !fin
			if fin {
				return assembled, nil
			}
		default:
			return nil, fmt.Errorf("unsupported opcode %#x", opcode)
		}
	}
}

// readFrame reads one masked client frame.
func (c *fakeConn) readFrame() (bool, byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.br, header[:]); err != nil {
		return false, 0, nil, err
	}
	fin := header[0]&0x80 != 0
	opcode := header[0] & 0x0F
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
		length = int64(binary.BigEndian.Uint64(extended[:]))
	}
	if !masked {
		return false, 0, nil, fmt.Errorf("client frame is not masked")
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return false, 0, nil, err
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return fin, opcode, payload, nil
}

// writeFrame writes one unmasked server frame.
func (c *fakeConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	header := make([]byte, 0, 10)
	header = append(header, 0x80|opcode)
	length := len(payload)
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
	buf := append(header, payload...)
	_, err := c.conn.Write(buf)
	return err
}
