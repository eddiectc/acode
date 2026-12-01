package render

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"sync"
)

const (
	// maxDiscoveryBytes caps the /json/version response used to resolve a
	// browser WebSocket endpoint.
	maxDiscoveryBytes = 64 << 10
)

// rpcError is a CDP command error.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcMessage is one CDP message in either direction.
type rpcMessage struct {
	ID        int64          `json:"id,omitempty"`
	Method    string         `json:"method,omitempty"`
	Params    jsontext.Value `json:"params,omitempty"`
	Result    jsontext.Value `json:"result,omitempty"`
	Error     *rpcError      `json:"error,omitempty"`
	SessionID string         `json:"sessionId,omitempty"`
}

// cdpEvent is one protocol event.
type cdpEvent struct {
	Method  string
	Session string
	Params  jsontext.Value
}

// cdpReply is one command response.
type cdpReply struct {
	result jsontext.Value
	err    error
}

// cdpClient is a browser-level CDP connection with one attached page target.
// It is not safe for concurrent calls; the tool serializes use.
type cdpClient struct {
	ws *wsConn

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan cdpReply
	subs    map[*cdpSub]struct{}
	closed  error
	done    chan struct{}

	// targetID and sessionID bind the client to the page target and are read by
	// the read loop, which matches an announced attach against them, so both go
	// through mu (TestInitialAttachAnnouncementIsNotAdopted).
	targetID    string
	sessionID   string
	mainFrameID string
	pageReady   bool
	// nextSession is a session the engine attached to our page target after a
	// navigation. Some engines re-attach instead of reusing the session, so the
	// client adopts it before the next command rather than staying bound to a
	// session that no longer receives events.
	nextSession string
	// lifecycle reports whether the engine accepted lifecycle events. When it
	// did, only a main-frame lifecycle load completes a navigation, because
	// loadEventFired carries no frame.
	lifecycle bool
}

// cdpSub is one event subscription. Delivery never blocks the read loop: a
// full buffer drops the event, which is safe because every waiter also has a
// deadline and only needs the first matching transition.
type cdpSub struct {
	match func(method, session string) bool
	ch    chan cdpEvent
}

// newCDPClient connects to the browser endpoint and starts its reader.
func newCDPClient(ws *wsConn) *cdpClient {
	c := &cdpClient{
		ws:      ws,
		pending: make(map[int64]chan cdpReply),
		subs:    make(map[*cdpSub]struct{}),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// decodeEngineJSON decodes one JSON value the engine sent, mangling an unpaired
// surrogate or invalid UTF-8 to U+FFFD. Strict decoding refuses the whole value
// for one character a page can hold (TestDecodeEngineJSONManglesWhatAStringCannotCarry).
func decodeEngineJSON(data []byte, out any) error {
	return jsonv2.Unmarshal(data, out, jsontext.AllowInvalidUTF8(true))
}

// readLoop dispatches responses and events until the connection fails.
func (c *cdpClient) readLoop() {
	for {
		data, err := c.ws.readMessage()
		if err != nil {
			c.fail(err)
			return
		}
		// The whole message, not one payload: capture validates the strings it
		// keeps, and a page's accessibility name is enough to fail it
		// (TestSnapshotManglesASurrogateInTheAccessibilityTree).
		var message rpcMessage
		if err := decodeEngineJSON(data, &message); err != nil {
			c.fail(fmt.Errorf("decode CDP message: %w", err))
			return
		}
		if message.ID != 0 {
			c.mu.Lock()
			reply := c.pending[message.ID]
			delete(c.pending, message.ID)
			c.mu.Unlock()
			if reply == nil {
				continue
			}
			if message.Error != nil {
				reply <- cdpReply{err: &cdpCommandError{code: message.Error.Code, message: message.Error.Message}}
			} else {
				reply <- cdpReply{result: message.Result}
			}
			continue
		}
		if message.Method == "" {
			continue
		}
		if message.Method == "Target.attachedToTarget" {
			c.noteAttachedSession(message.Params)
		}
		event := cdpEvent{Method: message.Method, Session: message.SessionID, Params: message.Params}
		c.mu.Lock()
		for sub := range c.subs {
			if sub.match != nil && !sub.match(event.Method, event.Session) {
				continue
			}
			select {
			case sub.ch <- event:
			default:
			}
		}
		c.mu.Unlock()
	}
}

// noteAttachedSession records a session the engine attached to the page target.
// It runs on the read loop, so it never issues a command.
func (c *cdpClient) noteAttachedSession(params jsontext.Value) {
	var payload struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfo"`
	}
	if err := decodeEngineJSON(params, &payload); err != nil {
		return
	}
	if payload.SessionID == "" || payload.TargetInfo.TargetID == "" {
		return
	}
	// The tool goroutine binds the target and session while this goroutine reads
	// them, so both go under mu. An unbound client keeps an announcement: it
	// attaches one target and has issued no other attach for it to belong to.
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.targetID != "" && payload.TargetInfo.TargetID != c.targetID {
		return
	}
	if payload.SessionID == c.sessionID {
		return
	}
	c.nextSession = payload.SessionID
}

// pageTarget returns the attached page target.
func (c *cdpClient) pageTarget() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.targetID
}

// pageSession returns the session the client commands.
func (c *cdpClient) pageSession() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID
}

// bindPage records the page target and the session the engine attached to it.
func (c *cdpClient) bindPage(targetID, sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targetID = targetID
	c.sessionID = sessionID
}

// adoptSession switches to a session the engine re-attached to the page target
// and re-enables the domains the tool needs on it.
func (c *cdpClient) adoptSession(ctx context.Context) error {
	c.mu.Lock()
	next := c.nextSession
	c.nextSession = ""
	if next == "" || next == c.sessionID {
		c.mu.Unlock()
		return nil
	}
	c.sessionID = next
	c.mu.Unlock()
	if _, err := c.call(ctx, "Page.enable", nil, next); err != nil {
		return err
	}
	_, lifecycleErr := c.call(ctx, "Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}, next)
	c.lifecycle = lifecycleErr == nil
	_, _ = c.call(ctx, "Accessibility.enable", nil, next)
	return nil
}

// cdpCommandError is a command error returned by the browser.
type cdpCommandError struct {
	code    int
	message string
}

func (e *cdpCommandError) Error() string {
	return fmt.Sprintf("CDP error %d: %s", e.code, e.message)
}

// fail records the first connection failure, wakes every waiter, and closes
// the socket.
func (c *cdpClient) fail(err error) {
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	c.mu.Lock()
	if c.closed != nil {
		c.mu.Unlock()
		return
	}
	c.closed = err
	for id, reply := range c.pending {
		delete(c.pending, id)
		reply <- cdpReply{err: err}
	}
	close(c.done)
	c.mu.Unlock()
	_ = c.ws.Close()
}

// Close closes the page target and the connection, failing pending commands.
// The context bounds the target close, which is best effort: a target is
// browser-side state that outlives the socket, so it is closed explicitly
// rather than left to an engine that may keep the tab open.
func (c *cdpClient) Close(ctx context.Context) {
	c.closePageTarget(ctx)
	c.fail(io.ErrClosedPipe)
}

// closeTarget asks the browser to close one page target. It is best effort and
// goes to the browser session, because a target is closed by the browser rather
// than by the session that attached it.
func (c *cdpClient) closeTarget(ctx context.Context, target string) {
	if target == "" {
		return
	}
	_, _ = c.call(ctx, "Target.closeTarget", map[string]any{"targetId": target}, "")
}

// closePageTarget closes the bound page target and forgets it.
func (c *cdpClient) closePageTarget(ctx context.Context) {
	target := c.pageTarget()
	if target == "" {
		return
	}
	c.closeTarget(ctx, target)
	c.bindPage("", "")
}

// call sends one command and waits for its response. On context expiry the
// whole connection is closed, because a late response can no longer be
// correlated with a caller.
func (c *cdpClient) call(ctx context.Context, method string, params any, session string) (jsontext.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request := struct {
		ID        int64  `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params,omitempty"`
		SessionID string `json:"sessionId,omitempty"`
	}{Method: method, Params: params, SessionID: session}

	c.mu.Lock()
	if c.closed != nil {
		err := c.closed
		c.mu.Unlock()
		return nil, err
	}
	c.nextID++
	request.ID = c.nextID
	reply := make(chan cdpReply, 1)
	c.pending[request.ID] = reply
	c.mu.Unlock()

	data, err := jsonv2.Marshal(request)
	if err != nil {
		c.removePending(request.ID)
		return nil, fmt.Errorf("encode %s: %w", method, err)
	}
	if err := c.ws.writeText(data); err != nil {
		c.removePending(request.ID)
		c.fail(err)
		return nil, err
	}

	select {
	case r := <-reply:
		return r.result, r.err
	case <-c.done:
		c.mu.Lock()
		err := c.closed
		c.mu.Unlock()
		if err == nil {
			err = io.ErrClosedPipe
		}
		return nil, err
	case <-ctx.Done():
		c.fail(ctx.Err())
		return nil, ctx.Err()
	}
}

// removePending forgets one unanswered command.
func (c *cdpClient) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// subscribe registers an event filter. The returned function removes it.
func (c *cdpClient) subscribe(match func(method, session string) bool) (*cdpSub, func()) {
	sub := &cdpSub{match: match, ch: make(chan cdpEvent, 256)}
	c.mu.Lock()
	c.subs[sub] = struct{}{}
	c.mu.Unlock()
	return sub, func() {
		c.mu.Lock()
		delete(c.subs, sub)
		c.mu.Unlock()
	}
}

// connectionError returns the first connection failure.
func (c *cdpClient) connectionError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed != nil {
		return c.closed
	}
	return io.ErrClosedPipe
}
