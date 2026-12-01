package render

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
)

// anyPageMatch matches any of the named page events. The client attaches
// exactly one page target and never attaches a popup, so a page event belongs
// to that target even when the engine delivers it on a session it created for
// the new document; filtering on the session would miss the load.
func (c *cdpClient) anyPageMatch(methods ...string) func(string, string) bool {
	return func(got, _ string) bool {
		for _, method := range methods {
			if got == method {
				return true
			}
		}
		return false
	}
}

// ensurePage creates, attaches, and enables one page target. The target lives
// for the connection, so a later call in the same run keeps its cookies and
// storage.
func (c *cdpClient) ensurePage(ctx context.Context) error {
	if c.pageReady {
		return c.adoptSession(ctx)
	}
	target, err := c.createPage(ctx)
	if err != nil {
		return err
	}
	// A created target is browser-side state and outlives this socket, so every
	// later failure closes it instead of leaving it behind; the next call
	// creates its own.
	if err := c.attachPage(ctx, target); err != nil {
		c.closeTarget(ctx, target)
		return err
	}
	if err := c.enablePage(ctx); err != nil {
		c.closeTarget(ctx, target)
		c.bindPage("", "")
		return err
	}
	c.pageReady = true
	return nil
}

// createPage creates one page target.
func (c *cdpClient) createPage(ctx context.Context) (string, error) {
	var created struct {
		TargetID string `json:"targetId"`
	}
	raw, err := c.call(ctx, "Target.createTarget", map[string]any{"url": "about:blank"}, "")
	if err != nil {
		return "", err
	}
	if err := jsonv2.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
		return "", errors.New("sidecar did not return a page target")
	}
	return created.TargetID, nil
}

// attachPage attaches one page target and binds the session it was given.
func (c *cdpClient) attachPage(ctx context.Context, target string) error {
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	raw, err := c.call(ctx, "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, "")
	if err != nil {
		return err
	}
	if err := jsonv2.Unmarshal(raw, &attached); err != nil || attached.SessionID == "" {
		return errors.New("sidecar did not attach the page target")
	}
	c.bindPage(target, attached.SessionID)
	return nil
}

// enablePage enables the domains the tool needs on the attached page and
// records its main frame.
func (c *cdpClient) enablePage(ctx context.Context) error {
	if _, err := c.call(ctx, "Page.enable", nil, c.pageSession()); err != nil {
		return err
	}
	// Discovery is best effort: an engine that does not implement target
	// discovery can still be driven, it just cannot report popups.
	_, _ = c.call(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, "")
	// Lifecycle events name the frame that loaded; loadEventFired alone is
	// ambiguous when a subframe finishes first. Not every engine implements
	// the enable switch, so a failure falls back to loadEventFired.
	_, lifecycleErr := c.call(ctx, "Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}, c.pageSession())
	c.lifecycle = lifecycleErr == nil

	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	raw, err := c.call(ctx, "Page.getFrameTree", nil, c.pageSession())
	if err != nil {
		return err
	}
	if err := jsonv2.Unmarshal(raw, &tree); err != nil {
		return fmt.Errorf("decode frame tree: %w", err)
	}
	c.mainFrameID = tree.FrameTree.Frame.ID
	return nil
}

// navigate loads url and waits until the main frame's document is complete.
func (c *cdpClient) navigate(ctx context.Context, rawURL string) error {
	if err := c.ensurePage(ctx); err != nil {
		return err
	}
	sub, cancel := c.subscribe(c.anyPageMatch(
		"Page.lifecycleEvent", "Page.loadEventFired", "Page.navigatedWithinDocument", "Page.frameNavigated"))
	defer cancel()

	var result struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	raw, err := c.call(ctx, "Page.navigate", map[string]any{"url": rawURL}, c.pageSession())
	if err != nil {
		return err
	}
	if len(raw) > 0 {
		if err := jsonv2.Unmarshal(raw, &result); err != nil {
			return fmt.Errorf("decode navigation result: %w", err)
		}
	}
	if result.ErrorText != "" {
		return fmt.Errorf("navigation failed: %s", sanitizeInline(result.ErrorText))
	}
	return c.awaitDocument(ctx, sub)
}

// awaitDocument waits for the main frame to finish loading or for a
// same-document transition. Events are delivered by a subscription created
// before the triggering command, so none can be missed.
func (c *cdpClient) awaitDocument(ctx context.Context, sub *cdpSub) error {
	for {
		select {
		case event := <-sub.ch:
			done, err := c.classifyDocumentEvent(event)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return c.connectionError()
		}
	}
}

// classifyDocumentEvent reports whether an event completes the current
// document load.
func (c *cdpClient) classifyDocumentEvent(event cdpEvent) (bool, error) {
	switch event.Method {
	case "Page.lifecycleEvent":
		var payload struct {
			Name    string `json:"name"`
			FrameID string `json:"frameId"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, nil
		}
		return payload.Name == "load" && (payload.FrameID == c.mainFrameID || payload.FrameID == ""), nil
	case "Page.navigatedWithinDocument":
		var payload struct {
			FrameID string `json:"frameId"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, nil
		}
		return payload.FrameID == c.mainFrameID || payload.FrameID == "", nil
	case "Page.loadEventFired":
		// A lifecycle event names the frame and is preferred. This event carries
		// none, so it completes a load only for an engine that does not emit
		// lifecycle events at all.
		return !c.lifecycle, nil
	case "Page.frameNavigated":
		var payload struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, nil
		}
		return false, nil
	default:
		return false, nil
	}
}

// waitForSelector polls until selector matches an element or the context ends.
func (c *cdpClient) waitForSelector(ctx context.Context, selector string) error {
	expression := "/*web_render:wait*/(()=>{try{return !!document.querySelector(" + jsonString(selector) + ")}catch(e){return 'error:'+String(e&&e.message||e)}})()"
	deadline := time.NewTicker(100 * time.Millisecond)
	defer deadline.Stop()
	for {
		value, err := c.evalValue(ctx, expression)
		if err != nil {
			return err
		}
		var matched bool
		if value != nil {
			if err := jsonv2.Unmarshal(value, &matched); err == nil && matched {
				return nil
			}
			var text string
			if err := jsonv2.Unmarshal(value, &text); err == nil && strings.HasPrefix(text, "error:") {
				return &invalidArgsError{message: "invalid wait_for selector: " + strings.TrimPrefix(text, "error:")}
			}
		}
		select {
		case <-ctx.Done():
			if err := ctx.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return errSelectorTimeout
		case <-c.done:
			return c.connectionError()
		case <-deadline.C:
		}
	}
}

// errSelectorTimeout reports a wait_for selector that never matched.
var errSelectorTimeout = errors.New("wait_for selector did not match before the timeout")

// decodePageJSON decodes JSON the page produced, mangling an unpaired surrogate
// or invalid UTF-8 to U+FFFD. Strict decoding refuses the whole value for that
// one character, and every field is sanitized and capped again before output.
func decodePageJSON(data []byte, out any) error {
	return jsonv2.Unmarshal(data, out, jsontext.AllowInvalidUTF8(true))
}

// evalString evaluates a fixed expression that returns a JSON string.
func (c *cdpClient) evalString(ctx context.Context, expression string) (string, error) {
	value, err := c.evalValue(ctx, expression)
	if err != nil {
		return "", err
	}
	var text string
	if err := decodePageJSON(value, &text); err != nil {
		return "", fmt.Errorf("evaluate result is not a string: %w", err)
	}
	return text, nil
}

// evalValue evaluates a fixed expression and returns its JSON value.
func (c *cdpClient) evalValue(ctx context.Context, expression string) (jsontext.Value, error) {
	if err := c.ensurePage(ctx); err != nil {
		return nil, err
	}
	request := map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	raw, err := c.call(ctx, "Runtime.evaluate", request, c.pageSession())
	if err != nil {
		return nil, err
	}
	var result struct {
		Result struct {
			Type        string         `json:"type"`
			Value       jsontext.Value `json:"value"`
			Description string         `json:"description"`
			Subtype     string         `json:"subtype"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := jsonv2.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("decode evaluate result: %w", err)
	}
	if result.ExceptionDetails != nil {
		detail := result.ExceptionDetails.Text
		if result.ExceptionDetails.Exception != nil && result.ExceptionDetails.Exception.Description != "" {
			detail = result.ExceptionDetails.Exception.Description
		}
		return nil, fmt.Errorf("page script failed: %s", sanitizeInline(detail))
	}
	return result.Result.Value, nil
}
