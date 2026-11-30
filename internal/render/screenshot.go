package render

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"

	"github.com/eddiectc/aharness/tools"
)

const (
	// maxCaptureBase64 bounds one base64 screenshot payload before decoding.
	// The delivered image is far smaller; this only stops a runaway capture
	// from exhausting memory.
	maxCaptureBase64 = 48 << 20

	// maxCaptureEdge and maxCapturePixels bound the surface one capture asks the
	// engine to rasterize. Both are checked before the command, because
	// maxCaptureBase64 only sees the payload after the engine has produced it
	// and the page supplies both the document size and the clip rect.
	maxCaptureEdge   = 16_384
	maxCapturePixels = 40_000_000
)

// errImageTooLarge marks a capture that exceeded the pre-decode cap.
var errImageTooLarge = errors.New("screenshot is too large to deliver")

// errCaptureTooLarge marks a capture request whose surface exceeds the caps.
var errCaptureTooLarge = errors.New("screenshot area is too large to request")

// screenshotClip is one page-coordinate capture area.
type screenshotClip struct {
	x      float64
	y      float64
	width  float64
	height float64
}

// decodeBase64 decodes one standard base64 CDP payload.
func decodeBase64(value string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(value)
}

// screenshot captures the page, normalizes the image through the registry,
// and returns it with a one-line caption.
func (t *Tool) screenshot(ctx context.Context, client *cdpClient, prepared preparedArgs, finalURL string, popup popupReport) (tools.Result, error) {
	var clip *screenshotClip
	var modeLine string
	switch {
	case prepared.clip != "":
		rect, err := client.elementPageRect(ctx, prepared.clip)
		if err != nil {
			return tools.Result{}, err
		}
		clip = rect
		modeLine = fmt.Sprintf("clip %q", prepared.clip)
	case prepared.fullPage:
		modeLine = "full page"
	default:
		modeLine = "viewport"
	}

	// The caption reports the measured layout viewport, not the requested one:
	// an engine that clamps the override must not read as measured. An engine
	// without layout metrics still captures unless the whole document was
	// requested, which needs its size.
	content, layout, metricsErr := client.layoutMetrics(ctx)
	if metricsErr != nil && prepared.fullPage {
		return tools.Result{}, metricsErr
	}
	if layout.Width <= 0 || layout.Height <= 0 {
		layout = prepared.viewport
	}
	var page *contentSize
	if prepared.fullPage {
		page = &content
	}
	data, err := client.captureScreenshot(ctx, clip, page)
	if err != nil {
		return tools.Result{}, err
	}
	if t.normalize == nil {
		return tools.Result{}, errors.New("web_render has no image normalizer")
	}
	image, err := t.normalize("web_render screenshot", data)
	if err != nil {
		return tools.Result{}, err
	}

	var builder lineBuilder
	builder.add("url: " + truncateBytes(sanitizeInline(finalURL), maxURLBytes))
	if title, err := client.evalString(ctx, "document.title"); err == nil && title != "" {
		builder.add("title: " + truncateBytes(sanitizeInline(title), maxElementTextBytes))
	}
	_, _ = fmt.Fprintf(&builder, "viewport: %dx%d\n", layout.Width, layout.Height)
	_, _ = fmt.Fprintf(&builder, "image: %dx%d %s, %d bytes\n", image.Width, image.Height, image.MediaType, len(image.Data))
	builder.add("mode: screenshot (" + modeLine + ")")
	if line := popupLine(popup); line != "" {
		builder.add(line)
	}

	result := tools.Result{
		OK:      true,
		Code:    tools.CodeOK,
		Output:  builder.String(),
		Images:  []tools.Image{image},
		Details: resultDetails(finalURL, popup, "screenshot"),
	}
	return result, nil
}

// captureScreenshot captures the page or one clip as PNG bytes. A non-nil page
// size captures the whole document.
func (c *cdpClient) captureScreenshot(ctx context.Context, clip *screenshotClip, page *contentSize) ([]byte, error) {
	if err := c.ensurePage(ctx); err != nil {
		return nil, err
	}
	params := map[string]any{"format": "png", "fromSurface": true}
	switch {
	case clip != nil:
		if err := checkCaptureArea("the clip", clip.width, clip.height); err != nil {
			return nil, err
		}
		params["clip"] = map[string]any{
			"x": clip.x, "y": clip.y, "width": clip.width, "height": clip.height, "scale": 1,
		}
		params["captureBeyondViewport"] = true
	case page != nil:
		width, height := page.Width, page.Height
		if width <= 0 || height <= 0 {
			return nil, errors.New("document has no content size")
		}
		if err := checkCaptureArea("the document", width, height); err != nil {
			return nil, err
		}
		params["clip"] = map[string]any{"x": 0, "y": 0, "width": width, "height": height, "scale": 1}
		params["captureBeyondViewport"] = true
	default:
		params["captureBeyondViewport"] = false
	}
	raw, err := c.call(ctx, "Page.captureScreenshot", params, c.pageSession())
	if err != nil {
		return nil, err
	}
	var captured struct {
		Data string `json:"data"`
	}
	if err := jsonv2.Unmarshal(raw, &captured); err != nil {
		return nil, fmt.Errorf("decode screenshot: %w", err)
	}
	if captured.Data == "" {
		return nil, errors.New("sidecar returned an empty screenshot")
	}
	if len(captured.Data) > maxCaptureBase64 {
		return nil, errImageTooLarge
	}
	data, err := decodeBase64(captured.Data)
	if err != nil {
		return nil, fmt.Errorf("decode screenshot bytes: %w", err)
	}
	return data, nil
}

// checkCaptureArea bounds one requested capture surface before the command is
// sent. The page supplies both the document size and an element's rect, so an
// unbounded request can ask the engine for a surface far larger than anything
// the delivered image keeps. The validity check is part of the bound so a
// non-finite or negative size cannot slip past a comparison with NaN.
func checkCaptureArea(what string, width, height float64) error {
	if !(width > 0 && height > 0) || width > maxCaptureEdge || height > maxCaptureEdge ||
		width*height > maxCapturePixels {
		return fmt.Errorf("%w: %s is %.0fx%.0f CSS pixels, limit %d per axis and %d pixels",
			errCaptureTooLarge, what, width, height, maxCaptureEdge, maxCapturePixels)
	}
	return nil
}

// elementPageRect returns one element's rect in page coordinates.
func (c *cdpClient) elementPageRect(ctx context.Context, selector string) (*screenshotClip, error) {
	expression := `/*web_render:cliprect*/(()=>{let el;try{el=document.querySelector(` + jsonString(selector) + `)}catch(e){return JSON.stringify({error:String(e&&e.message||e)})}
if(!el)return JSON.stringify({missing:true});
const r=el.getBoundingClientRect();
return JSON.stringify({x:r.x+window.scrollX,y:r.y+window.scrollY,width:r.width,height:r.height});})()`
	raw, err := c.evalString(ctx, expression)
	if err != nil {
		return nil, err
	}
	var box elementBox
	if err := jsonv2.Unmarshal([]byte(raw), &box); err != nil {
		return nil, fmt.Errorf("decode clip rect: %w", err)
	}
	if box.Error != "" {
		return nil, invalidArgs("clip selector %q is invalid: %s", selector, sanitizeInline(box.Error))
	}
	if box.Missing {
		return nil, invalidArgs("clip selector %q matched no element", selector)
	}
	if box.Width <= 0 || box.Height <= 0 {
		return nil, invalidArgs("clip selector %q has no visible box", selector)
	}
	return &screenshotClip{
		x:      box.X,
		y:      box.Y,
		width:  math.Ceil(box.Width),
		height: math.Ceil(box.Height),
	}, nil
}

// popupLine renders one popup for the caption, or "" when none opened. A popup
// on an unlisted origin is named as such without carrying its URL.
func popupLine(popup popupReport) string {
	switch {
	case popup.denied:
		return "popup: opened at an origin outside web_allowed_origins (not followed)"
	case popup.url != "":
		return "popup: " + truncateBytes(sanitizeInline(popup.url), maxURLBytes) + " (opened, not followed)"
	default:
		return ""
	}
}

// resultDetails is the small structured summary recorded with a result. Both
// URLs are page-controlled, so they are sanitized and capped like the caption
// fields.
func resultDetails(finalURL string, popup popupReport, mode string) jsontext.Value {
	details := struct {
		FinalURL    string `json:"final_url"`
		PopupURL    string `json:"popup_url,omitzero"`
		PopupOpened bool   `json:"popup_opened,omitzero"`
		PopupDenied bool   `json:"popup_denied,omitzero"`
		Mode        string `json:"mode"`
	}{
		FinalURL:    truncateBytes(sanitizeInline(finalURL), maxURLBytes),
		PopupURL:    truncateBytes(sanitizeInline(popup.url), maxURLBytes),
		PopupOpened: popup.url != "" || popup.denied,
		PopupDenied: popup.denied,
		Mode:        mode,
	}
	encoded, err := jsonv2.Marshal(details)
	if err != nil {
		return nil
	}
	return encoded
}
