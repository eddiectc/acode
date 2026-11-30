package render

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
)

// axNode is one accessibility node as the tool reports it.
type axNode struct {
	NodeID     string       `json:"nodeId"`
	Ignored    bool         `json:"ignored"`
	Role       axValue      `json:"role"`
	Name       axValue      `json:"name"`
	Properties []axProperty `json:"properties"`
	ChildIDs   []string     `json:"childIds"`
}

// axValue is a typed accessibility value.
type axValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// axProperty is one accessibility property.
type axProperty struct {
	Name  string  `json:"name"`
	Value axValue `json:"value"`
}

// accessibilityTree fetches the full accessibility tree.
func (c *cdpClient) accessibilityTree(ctx context.Context) ([]axNode, error) {
	if err := c.ensurePage(ctx); err != nil {
		return nil, err
	}
	// Enabling is required by Chromium and harmless when already enabled.
	if _, err := c.call(ctx, "Accessibility.enable", nil, c.pageSession()); err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, "Accessibility.getFullAXTree", nil, c.pageSession())
	if err != nil {
		return nil, err
	}
	var tree struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := jsonv2.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("decode accessibility tree: %w", err)
	}
	return tree.Nodes, nil
}

// viewport describes the emulated device metrics.
type viewport struct {
	Width  int
	Height int
}

// setViewport applies device metrics and media emulation for one call.
func (c *cdpClient) setViewport(ctx context.Context, vp viewport, media mediaOptions) error {
	if err := c.ensurePage(ctx); err != nil {
		return err
	}
	if _, err := c.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             vp.Width,
		"height":            vp.Height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	}, c.pageSession()); err != nil {
		return err
	}
	features := make([]map[string]string, 0, 2)
	if media.scheme != "" {
		features = append(features, map[string]string{"name": "prefers-color-scheme", "value": media.scheme})
	}
	if media.reducedMotion != nil {
		value := "no-preference"
		if *media.reducedMotion {
			value = "reduce"
		}
		features = append(features, map[string]string{"name": "prefers-reduced-motion", "value": value})
	}
	_, err := c.call(ctx, "Emulation.setEmulatedMedia", map[string]any{"media": "screen", "features": features}, c.pageSession())
	return err
}

// contentSize is the document size in CSS pixels.
type contentSize struct {
	Width  float64
	Height float64
}

// layoutMetrics returns the document content size and the layout viewport.
func (c *cdpClient) layoutMetrics(ctx context.Context) (contentSize, viewport, error) {
	if err := c.ensurePage(ctx); err != nil {
		return contentSize{}, viewport{}, err
	}
	raw, err := c.call(ctx, "Page.getLayoutMetrics", nil, c.pageSession())
	if err != nil {
		return contentSize{}, viewport{}, err
	}
	var metrics struct {
		CSSContentSize struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"cssContentSize"`
		ContentSize struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"contentSize"`
		CSSLayoutViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"cssLayoutViewport"`
		LayoutViewport struct {
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"layoutViewport"`
	}
	if err := jsonv2.Unmarshal(raw, &metrics); err != nil {
		return contentSize{}, viewport{}, fmt.Errorf("decode layout metrics: %w", err)
	}
	size := contentSize{Width: metrics.CSSContentSize.Width, Height: metrics.CSSContentSize.Height}
	if size.Width == 0 || size.Height == 0 {
		size = contentSize{Width: metrics.ContentSize.Width, Height: metrics.ContentSize.Height}
	}
	layout := viewport{
		Width:  int(metrics.CSSLayoutViewport.ClientWidth),
		Height: int(metrics.CSSLayoutViewport.ClientHeight),
	}
	if layout.Width == 0 || layout.Height == 0 {
		layout = viewport{
			Width:  int(metrics.LayoutViewport.ClientWidth),
			Height: int(metrics.LayoutViewport.ClientHeight),
		}
	}
	return size, layout, nil
}
