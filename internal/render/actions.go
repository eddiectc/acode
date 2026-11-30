package render

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
	"time"
)

const (
	// clickNavigationGrace is how long a click waits for a document load to
	// start. A navigation starts immediately in the click handler, so this
	// catches the engine's loading event without making every non-navigating
	// click wait for the call deadline.
	clickNavigationGrace = 500 * time.Millisecond
)

// point is a CSS-pixel coordinate in the viewport.
type point struct {
	X float64
	Y float64
}

// elementBox is the viewport rect of one element center.
type elementBox struct {
	Error   string  `json:"error"`
	Missing bool    `json:"missing"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
}

// elementCenter scrolls selector into view and returns its center.
func (c *cdpClient) elementCenter(ctx context.Context, selector string) (point, error) {
	expression := `/*web_render:center*/(()=>{let el;try{el=document.querySelector(` + jsonString(selector) + `)}catch(e){return JSON.stringify({error:String(e&&e.message||e)})}
if(!el)return JSON.stringify({missing:true});
el.scrollIntoView({block:"center",inline:"nearest"});
const r=el.getBoundingClientRect();
return JSON.stringify({x:r.x+r.width/2,y:r.y+r.height/2,width:r.width,height:r.height});})()`
	raw, err := c.evalString(ctx, expression)
	if err != nil {
		return point{}, err
	}
	var box elementBox
	if err := jsonv2.Unmarshal([]byte(raw), &box); err != nil {
		return point{}, fmt.Errorf("decode element rect: %w", err)
	}
	return checkedCenter(box, selector)
}

// checkedCenter converts a box into a point or a model-visible argument error.
func checkedCenter(box elementBox, selector string) (point, error) {
	if box.Error != "" {
		return point{}, invalidArgs("selector %q is invalid: %s", selector, sanitizeInline(box.Error))
	}
	if box.Missing {
		return point{}, invalidArgs("selector %q matched no element", selector)
	}
	if box.Width <= 0 || box.Height <= 0 {
		return point{}, invalidArgs("selector %q has no visible box", selector)
	}
	return point{X: box.X, Y: box.Y}, nil
}

// click dispatches a left click and waits for any document load it starts. A
// popup target is reported and closed, never attached. The returned bool
// reports that a document load was awaited.
func (c *cdpClient) click(ctx context.Context, at point) (string, bool, error) {
	// Target events are browser-level and carry the popup's identity; page
	// events belong to the one attached target whatever session they arrive on.
	sub, cancel := c.subscribe(func(method, _ string) bool {
		switch method {
		case "Target.targetCreated", "Target.targetInfoChanged":
			return true
		}
		return strings.HasPrefix(method, "Page.")
	})
	defer cancel()

	before, beforeErr := c.evalString(ctx, "location.href")
	if err := c.dispatchMouse(ctx, "mouseMoved", at, "none", 0); err != nil {
		return "", false, err
	}
	if err := c.dispatchMouse(ctx, "mousePressed", at, "left", 1); err != nil {
		return "", false, err
	}
	if err := c.dispatchMouse(ctx, "mouseReleased", at, "left", 0); err != nil {
		return "", false, err
	}

	popup := popupState{}
	navigating := false
	target := c.pageTarget()
	timer := time.NewTimer(clickNavigationGrace)
	defer timer.Stop()
	for {
		select {
		case event := <-sub.ch:
			popup.observe(target, event)
			done, started, err := c.classifyClickEvent(event)
			if err != nil {
				return popup.url, false, err
			}
			if done {
				url, err := c.finishClick(ctx, &popup)
				return url, true, err
			}
			if started {
				navigating = true
			}
		case <-timer.C:
			if navigating {
				// The document load started; wait for the main frame to
				// reach its load event before the next action or capture.
				if err := c.awaitDocument(ctx, sub); err != nil {
					return popup.url, false, err
				}
				url, err := c.finishClick(ctx, &popup)
				return url, true, err
			}
			// A handler can change the document without the engine reporting a
			// load start in this window. A location that already moved is
			// awaited before the next action or capture.
			awaited := false
			if beforeErr == nil {
				after, afterErr := c.evalString(ctx, "location.href")
				if afterErr == nil && after != before {
					if err := c.awaitDocument(ctx, sub); err != nil {
						return popup.url, false, err
					}
					awaited = true
				}
			}
			url, err := c.finishClick(ctx, &popup)
			return url, awaited, err
		case <-ctx.Done():
			return popup.url, false, ctx.Err()
		case <-c.done:
			return popup.url, false, c.connectionError()
		}
	}
}

// classifyClickEvent reports whether a click's load completed, or whether a
// document load started.
func (c *cdpClient) classifyClickEvent(event cdpEvent) (done, started bool, err error) {
	switch event.Method {
	case "Page.frameStartedLoading":
		var payload struct {
			FrameID string `json:"frameId"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, false, nil
		}
		return false, payload.FrameID == c.mainFrameID || payload.FrameID == "", nil
	case "Page.frameNavigated":
		var payload struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, false, nil
		}
		if payload.Frame.ID == c.mainFrameID || payload.Frame.ParentID == "" {
			return false, true, nil
		}
		return false, false, nil
	case "Page.lifecycleEvent":
		var payload struct {
			Name    string `json:"name"`
			FrameID string `json:"frameId"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, false, nil
		}
		return payload.Name == "load" && (payload.FrameID == c.mainFrameID || payload.FrameID == ""), false, nil
	case "Page.loadEventFired":
		return !c.lifecycle, false, nil
	case "Page.navigatedWithinDocument":
		var payload struct {
			FrameID string `json:"frameId"`
		}
		if err := jsonv2.Unmarshal(event.Params, &payload); err != nil {
			return false, false, nil
		}
		return payload.FrameID == c.mainFrameID || payload.FrameID == "", false, nil
	default:
		return false, false, nil
	}
}

// finishClick queries for a target the click opened, closes it, and returns
// its URL.
func (c *cdpClient) finishClick(ctx context.Context, popup *popupState) (string, error) {
	if popup.url == "" {
		popup.findInTargets(ctx, c)
	}
	if popup.id != "" {
		_, _ = c.call(ctx, "Target.closeTarget", map[string]any{"targetId": popup.id}, "")
	}
	return popup.url, nil
}

// popupState records a popup target without attaching to it.
type popupState struct {
	id  string
	url string
}

// observe records a targetCreated or targetInfoChanged event.
func (p *popupState) observe(openerTarget string, event cdpEvent) {
	if event.Method != "Target.targetCreated" && event.Method != "Target.targetInfoChanged" {
		return
	}
	info, ok := decodeTargetInfo(event.Params)
	if !ok || info.OpenerID != openerTarget || info.TargetID == openerTarget {
		return
	}
	if info.Type != "" && info.Type != "page" {
		return
	}
	if p.id == "" {
		p.id = info.TargetID
	}
	if info.URL != "" {
		p.url = info.URL
	}
}

// findInTargets asks the engine for the current target list when no event
// reported the popup.
func (p *popupState) findInTargets(ctx context.Context, c *cdpClient) {
	raw, err := c.call(ctx, "Target.getTargets", nil, "")
	if err != nil {
		return
	}
	var targets struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	if err := jsonv2.Unmarshal(raw, &targets); err != nil {
		return
	}
	target := c.pageTarget()
	for _, info := range targets.TargetInfos {
		if info.OpenerID != target || info.TargetID == target {
			continue
		}
		if info.Type != "" && info.Type != "page" {
			continue
		}
		if p.id == "" {
			p.id = info.TargetID
		}
		if info.URL != "" {
			p.url = info.URL
		}
		return
	}
}

// targetInfo is the CDP description of one page target.
type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	OpenerID string `json:"openerId"`
}

// decodeTargetInfo unwraps the targetInfo member of an event.
func decodeTargetInfo(params jsontext.Value) (targetInfo, bool) {
	var payload struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if err := jsonv2.Unmarshal(params, &payload); err != nil {
		return targetInfo{}, false
	}
	return payload.TargetInfo, payload.TargetInfo.TargetID != ""
}

// hover moves the pointer over one element.
func (c *cdpClient) hover(ctx context.Context, at point) error {
	return c.dispatchMouse(ctx, "mouseMoved", at, "none", 0)
}

// focus focuses one element.
func (c *cdpClient) focus(ctx context.Context, selector string) error {
	_, err := c.focusScript(ctx, selector, false)
	return err
}

// insertText focuses selector, puts the caret at the end, and inserts text.
func (c *cdpClient) insertText(ctx context.Context, selector, text string) error {
	if _, err := c.focusScript(ctx, selector, true); err != nil {
		return err
	}
	_, err := c.call(ctx, "Input.insertText", map[string]any{"text": text}, c.pageSession())
	return err
}

// focusScript focuses one element and optionally moves the caret to the end.
func (c *cdpClient) focusScript(ctx context.Context, selector string, caretAtEnd bool) (string, error) {
	caret := "false"
	if caretAtEnd {
		caret = "true"
	}
	expression := `/*web_render:focus*/(()=>{let el;try{el=document.querySelector(` + jsonString(selector) + `)}catch(e){return "error:"+String(e&&e.message||e)}
if(!el)return "missing";
el.focus();
if(` + caret + `&&typeof el.value==="string"&&typeof el.setSelectionRange==="function"){el.setSelectionRange(el.value.length,el.value.length);}
return "ok";})()`
	value, err := c.evalString(ctx, expression)
	if err != nil {
		return "", err
	}
	switch {
	case value == "missing":
		return "", invalidArgs("selector %q matched no element", selector)
	case len(value) > 6 && value[:6] == "error:":
		return "", invalidArgs("selector %q is invalid: %s", selector, sanitizeInline(value[6:]))
	default:
		return value, nil
	}
}

// scrollTo brings one element into view.
func (c *cdpClient) scrollTo(ctx context.Context, selector string) error {
	expression := `/*web_render:scrollto*/(()=>{let el;try{el=document.querySelector(` + jsonString(selector) + `)}catch(e){return "error:"+String(e&&e.message||e)}
if(!el)return "missing";el.scrollIntoView({block:"center",inline:"nearest"});return "ok";})()`
	value, err := c.evalString(ctx, expression)
	if err != nil {
		return err
	}
	switch {
	case value == "missing":
		return invalidArgs("selector %q matched no element", selector)
	case len(value) > 6 && value[:6] == "error:":
		return invalidArgs("selector %q is invalid: %s", selector, sanitizeInline(value[6:]))
	}
	return nil
}

// scrollBy scrolls the window by pixels.
func (c *cdpClient) scrollBy(ctx context.Context, dx, dy float64) error {
	expression := `/*web_render:scrollby*/(()=>{window.scrollBy(` + fmt.Sprintf("%g,%g", dx, dy) + `);return "ok";})()`
	_, err := c.evalString(ctx, expression)
	return err
}

// dispatchMouse sends one mouse event.
func (c *cdpClient) dispatchMouse(ctx context.Context, kind string, at point, button string, buttons int) error {
	params := map[string]any{
		"type":   kind,
		"x":      at.X,
		"y":      at.Y,
		"button": button,
	}
	if kind != "mouseMoved" {
		params["clickCount"] = 1
	}
	if buttons != 0 {
		params["buttons"] = buttons
	}
	_, err := c.call(ctx, "Input.dispatchMouseEvent", params, c.pageSession())
	return err
}
