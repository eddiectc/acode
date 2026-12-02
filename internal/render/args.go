package render

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Tool limits. The selector, action, and viewport caps are recorded in the
// schema and enforced here; the output caps keep one snapshot inside a tool
// result that is cheap to read.
const (
	DefaultTimeout = 30 * time.Second
	MaxTimeout     = 120 * time.Second

	defaultViewportWidth  = 1440
	defaultViewportHeight = 900
	minViewportEdge       = 320
	maxViewportEdge       = 3840

	maxSelectors    = 32
	maxStyles       = 32
	maxActions      = 8
	maxURLBytes     = 4096
	maxKeyBytes     = 4096
	maxSelectorLen  = 512
	maxStyleNameLen = 64
	maxTextBytes    = 2048
	maxActionOffset = 100_000

	// MaxSnapshotBytes bounds one snapshot result. The result is text the
	// model reads, so it is capped well below the SDK's tool-output limit.
	MaxSnapshotBytes = 32 << 10

	maxMatchesPerSelector = 20
	maxMatchesTotal       = 200
	// The accessibility tree is bounded three ways: the printed nodes, the walk
	// itself (a chain of skipped wrappers prints nothing), and the indent depth.
	maxAXNodes   = 200
	maxAXVisited = 2_000
	maxAXDepth   = 16

	maxLabelBytes       = 120
	maxElementTextBytes = 120
	maxStyleValueBytes  = 200
	maxAXNameBytes      = 120
	maxAXPropertyBytes  = 40
	maxReadyBytes       = 32
	maxErrorBytes       = 512
	maxIntentChars      = 200
)

// Mode is the capture mode.
type Mode string

const (
	ModeSnapshot   Mode = "snapshot"
	ModeScreenshot Mode = "screenshot"
)

// args is the decoded web_render input. It must agree with toolParameters.
type args struct {
	Intent    string        `json:"intent"`
	URL       string        `json:"url"`
	Mode      Mode          `json:"mode"`
	Viewport  *viewportArgs `json:"viewport"`
	WaitFor   string        `json:"wait_for"`
	Media     *mediaArgs    `json:"media"`
	Selectors []string      `json:"selectors"`
	Styles    []string      `json:"styles"`
	AX        bool          `json:"ax"`
	Actions   []actionArgs  `json:"actions"`
	FullPage  bool          `json:"full_page"`
	Clip      string        `json:"clip"`
}

// viewportArgs is the optional viewport object.
type viewportArgs struct {
	Width  *int `json:"width"`
	Height *int `json:"height"`
}

// mediaArgs is the optional media emulation object.
type mediaArgs struct {
	Scheme        string `json:"scheme"`
	ReducedMotion *bool  `json:"reduced_motion"`
}

// actionArgs is one action object.
type actionArgs struct {
	Type     string   `json:"type"`
	URL      string   `json:"url"`
	Selector string   `json:"selector"`
	Text     *string  `json:"text"`
	DX       *float64 `json:"dx"`
	DY       *float64 `json:"dy"`
}

// actionType is the closed action vocabulary. There is no JavaScript action.
type actionType string

const (
	actionNavigate actionType = "navigate"
	actionClick    actionType = "click"
	actionHover    actionType = "hover"
	actionFocus    actionType = "focus"
	actionScroll   actionType = "scroll"
	actionTypeText actionType = "type"
)

// mediaOptions is the resolved media emulation.
type mediaOptions struct {
	scheme        string
	reducedMotion *bool
}

// preparedArgs is the validated call input.
type preparedArgs struct {
	intent    string
	url       string
	mode      Mode
	viewport  viewport
	waitFor   string
	media     mediaOptions
	selectors []string
	styles    []string
	ax        bool
	actions   []actionArgs
	fullPage  bool
	clip      string
}

// invalidArgsError marks a model input error.
type invalidArgsError struct {
	message string
}

func (e *invalidArgsError) Error() string { return e.message }

func invalidArgs(format string, args ...any) error {
	return &invalidArgsError{message: fmt.Sprintf(format, args...)}
}

// originDeniedError marks a target outside the operator allowlist.
type originDeniedError struct {
	origin string
}

func (e *originDeniedError) Error() string {
	return fmt.Sprintf("web_render target origin %s is not in web_allowed_origins", e.origin)
}

// parseArgs decodes and validates one call.
func parseArgs(raw jsontext.Value) (preparedArgs, error) {
	var decoded args
	if err := jsonv2.Unmarshal(raw, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return preparedArgs{}, invalidArgs("invalid arguments: %v", err)
	}
	if err := validateIntent(decoded.Intent); err != nil {
		return preparedArgs{}, err
	}

	mode := decoded.Mode
	if mode == "" {
		mode = ModeSnapshot
	}
	if mode != ModeSnapshot && mode != ModeScreenshot {
		return preparedArgs{}, invalidArgs("mode must be snapshot or screenshot, got %q", mode)
	}

	prepared := preparedArgs{
		intent: strings.TrimSpace(decoded.Intent),
		mode:   mode,
		ax:     decoded.AX,
	}
	prepared.viewport = viewport{Width: defaultViewportWidth, Height: defaultViewportHeight}
	if decoded.Viewport != nil {
		if decoded.Viewport.Width != nil {
			prepared.viewport.Width = *decoded.Viewport.Width
		}
		if decoded.Viewport.Height != nil {
			prepared.viewport.Height = *decoded.Viewport.Height
		}
		if prepared.viewport.Width < minViewportEdge || prepared.viewport.Width > maxViewportEdge {
			return preparedArgs{}, invalidArgs("viewport width must be %d-%d, got %d", minViewportEdge, maxViewportEdge, prepared.viewport.Width)
		}
		if prepared.viewport.Height < minViewportEdge || prepared.viewport.Height > maxViewportEdge {
			return preparedArgs{}, invalidArgs("viewport height must be %d-%d, got %d", minViewportEdge, maxViewportEdge, prepared.viewport.Height)
		}
	}

	if decoded.URL != "" {
		normalized, err := validateTargetURL(decoded.URL)
		if err != nil {
			return preparedArgs{}, err
		}
		prepared.url = normalized
	}
	if decoded.WaitFor != "" {
		selector, err := validateSelector("wait_for", decoded.WaitFor)
		if err != nil {
			return preparedArgs{}, err
		}
		prepared.waitFor = selector
	}
	if decoded.Media != nil {
		switch decoded.Media.Scheme {
		case "", "light", "dark":
			prepared.media.scheme = decoded.Media.Scheme
		default:
			return preparedArgs{}, invalidArgs("media.scheme must be light or dark, got %q", decoded.Media.Scheme)
		}
		prepared.media.reducedMotion = decoded.Media.ReducedMotion
	}

	if len(decoded.Actions) > maxActions {
		return preparedArgs{}, invalidArgs("actions has %d entries, limit %d", len(decoded.Actions), maxActions)
	}
	actions, err := validateActions(decoded.Actions)
	if err != nil {
		return preparedArgs{}, err
	}
	prepared.actions = actions
	if prepared.url == "" {
		if len(actions) == 0 || actionType(actions[0].Type) != actionNavigate {
			return preparedArgs{}, invalidArgs("url is required unless the first action is navigate")
		}
	}

	switch mode {
	case ModeScreenshot:
		if len(decoded.Selectors) > 0 || len(decoded.Styles) > 0 || decoded.AX {
			return preparedArgs{}, invalidArgs("selectors, styles, and ax are snapshot-only")
		}
		if decoded.FullPage && decoded.Clip != "" {
			return preparedArgs{}, invalidArgs("full_page and clip are mutually exclusive")
		}
		prepared.fullPage = decoded.FullPage
		if decoded.Clip != "" {
			selector, err := validateSelector("clip", decoded.Clip)
			if err != nil {
				return preparedArgs{}, err
			}
			prepared.clip = selector
		}
	default:
		if decoded.FullPage || decoded.Clip != "" {
			return preparedArgs{}, invalidArgs("full_page and clip are screenshot-only")
		}
		if len(decoded.Selectors) > maxSelectors {
			return preparedArgs{}, invalidArgs("selectors has %d entries, limit %d", len(decoded.Selectors), maxSelectors)
		}
		for index, raw := range decoded.Selectors {
			selector, err := validateSelector(fmt.Sprintf("selectors[%d]", index), raw)
			if err != nil {
				return preparedArgs{}, err
			}
			prepared.selectors = append(prepared.selectors, selector)
		}
		styles, err := validateStyles(decoded.Styles)
		if err != nil {
			return preparedArgs{}, err
		}
		prepared.styles = styles
	}
	return prepared, nil
}

// validateIntent enforces the built-in single-line intent rule. The cap counts
// characters, the unit the recorded schema's maxLength uses; counting bytes
// would reject a legal non-Latin intent.
func validateIntent(intent string) error {
	trimmed := strings.TrimSpace(intent)
	if trimmed == "" {
		return invalidArgs("intent is required")
	}
	if count := utf8.RuneCountInString(trimmed); count > maxIntentChars {
		return invalidArgs("intent is %d characters, limit %d", count, maxIntentChars)
	}
	if !utf8.ValidString(trimmed) {
		return invalidArgs("intent is not valid UTF-8")
	}
	if strings.ContainsFunc(trimmed, unicode.IsControl) {
		return invalidArgs("intent must be one line without control characters")
	}
	return nil
}

// validateTargetURL accepts an absolute http(s) URL with a host, no userinfo,
// and no control characters. Query strings and fragments are allowed because
// dashboard state lives in them.
func validateTargetURL(raw string) (string, error) {
	if len(raw) > maxURLBytes {
		return "", invalidArgs("url is %d bytes, limit %d", len(raw), maxURLBytes)
	}
	if !utf8.ValidString(raw) {
		return "", invalidArgs("url is not valid UTF-8")
	}
	if strings.ContainsFunc(raw, unicode.IsControl) || strings.ContainsAny(raw, " \t\r\n") {
		return "", invalidArgs("url must not contain whitespace or control characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", invalidArgs("invalid url: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", invalidArgs("url must use http or https, got %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", invalidArgs("url must have a host")
	}
	if u.User != nil {
		return "", invalidArgs("url must not contain userinfo")
	}
	return u.String(), nil
}

// validateSelector bounds one CSS selector.
func validateSelector(field, raw string) (string, error) {
	selector := strings.TrimSpace(raw)
	if selector == "" {
		return "", invalidArgs("%s must not be empty", field)
	}
	if len(selector) > maxSelectorLen {
		return "", invalidArgs("%s is %d bytes, limit %d", field, len(selector), maxSelectorLen)
	}
	if !utf8.ValidString(selector) {
		return "", invalidArgs("%s is not valid UTF-8", field)
	}
	if strings.ContainsFunc(selector, unicode.IsControl) {
		return "", invalidArgs("%s must not contain control characters", field)
	}
	return selector, nil
}

// validateStyles accepts computed-style property names. Names are data, never
// code: they are JSON-encoded into a fixed script.
func validateStyles(raw []string) ([]string, error) {
	if len(raw) > maxStyles {
		return nil, invalidArgs("styles has %d entries, limit %d", len(raw), maxStyles)
	}
	styles := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for index, entry := range raw {
		name := strings.TrimSpace(entry)
		if name == "" {
			return nil, invalidArgs("styles[%d] must not be empty", index)
		}
		if len(name) > maxStyleNameLen {
			return nil, invalidArgs("styles[%d] is %d bytes, limit %d", index, len(name), maxStyleNameLen)
		}
		if !validStyleName(name) {
			return nil, invalidArgs("styles[%d] %q is not a CSS property name", index, name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		styles = append(styles, name)
	}
	return styles, nil
}

// validStyleName matches a property name, including a --custom-property name.
func validStyleName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return name[0] != '-' || len(name) > 1
}

// validateActions checks the closed action enum and each action's shape.
func validateActions(raw []actionArgs) ([]actionArgs, error) {
	actions := make([]actionArgs, 0, len(raw))
	for index, action := range raw {
		field := fmt.Sprintf("actions[%d]", index)
		kind := actionType(action.Type)
		switch kind {
		case actionNavigate:
			if action.URL == "" {
				return nil, invalidArgs("%s: navigate requires url", field)
			}
			normalized, err := validateTargetURL(action.URL)
			if err != nil {
				return nil, invalidArgs("%s: %v", field, err)
			}
			action.URL = normalized
			if action.Selector != "" || action.Text != nil || action.DX != nil || action.DY != nil {
				return nil, invalidArgs("%s: navigate accepts only url", field)
			}
		case actionClick, actionHover, actionFocus:
			if action.Selector == "" {
				return nil, invalidArgs("%s: %s requires selector", field, kind)
			}
			selector, err := validateSelector(field+".selector", action.Selector)
			if err != nil {
				return nil, err
			}
			action.Selector = selector
			if action.URL != "" || action.Text != nil || action.DX != nil || action.DY != nil {
				return nil, invalidArgs("%s: %s accepts only selector", field, kind)
			}
		case actionTypeText:
			if action.Selector == "" {
				return nil, invalidArgs("%s: type requires selector", field)
			}
			selector, err := validateSelector(field+".selector", action.Selector)
			if err != nil {
				return nil, err
			}
			action.Selector = selector
			if action.Text == nil {
				return nil, invalidArgs("%s: type requires text", field)
			}
			if len(*action.Text) > maxTextBytes {
				return nil, invalidArgs("%s.text is %d bytes, limit %d", field, len(*action.Text), maxTextBytes)
			}
			if action.URL != "" || action.DX != nil || action.DY != nil {
				return nil, invalidArgs("%s: type accepts only selector and text", field)
			}
		case actionScroll:
			if action.URL != "" || action.Text != nil {
				return nil, invalidArgs("%s: scroll accepts a selector or dx/dy", field)
			}
			if action.Selector != "" {
				selector, err := validateSelector(field+".selector", action.Selector)
				if err != nil {
					return nil, err
				}
				action.Selector = selector
				if action.DX != nil || action.DY != nil {
					return nil, invalidArgs("%s: scroll accepts a selector or dx/dy, not both", field)
				}
			} else {
				if action.DX == nil && action.DY == nil {
					return nil, invalidArgs("%s: scroll requires a selector or dx/dy", field)
				}
				for _, offset := range []struct {
					name  string
					value *float64
				}{{"dx", action.DX}, {"dy", action.DY}} {
					if offset.value == nil {
						continue
					}
					if *offset.value != *offset.value || *offset.value > maxActionOffset || *offset.value < -maxActionOffset {
						return nil, invalidArgs("%s.%s must be between -%d and %d", field, offset.name, maxActionOffset, maxActionOffset)
					}
				}
			}
		default:
			return nil, invalidArgs("%s: type must be navigate, click, hover, focus, scroll, or type, got %q", field, action.Type)
		}
		actions = append(actions, action)
	}
	return actions, nil
}

// defaultStyles is the computed-style set reported when the model does not
// name one. Longhands are used because shorthands resolve inconsistently
// across engines.
var defaultStyles = []string{
	"display",
	"position",
	"color",
	"background-color",
	"font-family",
	"font-size",
	"font-weight",
	"line-height",
	"margin-top",
	"margin-right",
	"margin-bottom",
	"margin-left",
	"padding-top",
	"padding-right",
	"padding-bottom",
	"padding-left",
	"border-top-width",
	"border-right-width",
	"border-bottom-width",
	"border-left-width",
	"overflow-x",
	"overflow-y",
	"text-align",
	"opacity",
	"z-index",
}

// styleSet returns the requested styles, or a copy of the fixed default set.
// The copy keeps a caller's append from mutating the package value.
func styleSet(requested []string) []string {
	if len(requested) == 0 {
		return slices.Clone(defaultStyles)
	}
	return requested
}

// jsonString quotes one string as a JSON literal safe to embed in a script.
func jsonString(value string) string {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return `""`
	}
	return strings.NewReplacer("\u2028", `\u2028`, "\u2029", `\u2029`).Replace(string(encoded))
}

// jsData encodes one value as a JSON literal safe to embed in a script.
func jsData(value any) string {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return "null"
	}
	return strings.NewReplacer("\u2028", `\u2028`, "\u2029", `\u2029`).Replace(string(encoded))
}
