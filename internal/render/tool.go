package render

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eddiectc/aharness/tools"
)

const (
	// defaultIdleTimeout closes an unused sidecar connection. State lives for
	// the connection on engines that isolate CDP storage per connection, so a
	// short idle window still covers the login-then-audit flow inside one run
	// without holding a socket open for the whole session.
	defaultIdleTimeout = 60 * time.Second

	// pageCloseTimeout bounds the best-effort Target.closeTarget sent while a
	// connection is dropped. It runs under the tool lock, so it is short enough
	// not to delay the next call.
	pageCloseTimeout = 2 * time.Second
)

// Config is the operator configuration for one web_render tool.
type Config struct {
	// URL is the CDP endpoint: ws, wss, http, or https. Empty disables
	// rendering; the tool stays registered and returns unavailable.
	URL string
	// Key is the bearer token sent in the CDP discovery and WebSocket upgrade
	// requests. It is never logged or returned.
	Key string
	// Timeout bounds one call. Zero selects DefaultTimeout.
	Timeout time.Duration
	// AllowedOrigins is the normalized origin allowlist shared with web_fetch.
	// A target outside it is denied.
	AllowedOrigins []string
}

// Normalized validates the operator configuration and fills defaults.
func (c Config) Normalized() (Config, error) {
	if c.URL != "" {
		normalized, err := ValidateEndpointURL(c.URL)
		if err != nil {
			return Config{}, err
		}
		c.URL = normalized
	}
	if c.Key != "" {
		if err := ValidateKey(c.Key); err != nil {
			return Config{}, err
		}
	}
	if c.Timeout == 0 {
		c.Timeout = DefaultTimeout
	}
	if c.Timeout < 0 {
		return Config{}, errors.New("web_render timeout must be positive")
	}
	if c.Timeout > MaxTimeout {
		return Config{}, fmt.Errorf("web_render timeout must be at most %s, got %s", MaxTimeout, c.Timeout)
	}
	origins, err := tools.ParseWebAllowedOrigins(c.AllowedOrigins)
	if err != nil {
		return Config{}, err
	}
	if len(origins) == 0 {
		origins = nil
	}
	c.AllowedOrigins = origins
	return c, nil
}

// validateEndpointURL accepts an absolute ws, wss, http, or https URL with no
// userinfo, query, or fragment. http(s) endpoints name the CDP server root and
// are resolved through /json/version; ws(s) endpoints may carry the
// /devtools/browser path directly.
func ValidateEndpointURL(raw string) (string, error) {
	if len(raw) > maxURLBytes {
		return "", fmt.Errorf("web render URL is %d bytes, limit %d", len(raw), maxURLBytes)
	}
	if !utf8.ValidString(raw) {
		return "", errors.New("web render URL is not valid UTF-8")
	}
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("web render URL must not contain control characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid web render URL: %w", err)
	}
	switch u.Scheme {
	case "ws", "wss", "http", "https":
	default:
		return "", fmt.Errorf("web render URL must use ws, wss, http, or https, got %q", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("web render URL must have a host")
	}
	if u.User != nil {
		return "", errors.New("web render URL must not contain userinfo")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("web render URL must not contain a query or fragment")
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Path != "" && u.Path != "/" {
		return "", errors.New("http web render URL must not contain a path; use a ws URL for a direct CDP endpoint")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u.String(), nil
}

// ValidateKey enforces the bearer-token shape without ever echoing the token.
func ValidateKey(key string) error {
	if len(key) > maxKeyBytes {
		return fmt.Errorf("web render key is %d bytes, limit %d", len(key), maxKeyBytes)
	}
	if !utf8.ValidString(key) {
		return errors.New("web render key is not valid UTF-8")
	}
	if strings.ContainsFunc(key, unicode.IsControl) {
		return errors.New("web render key must not contain control characters")
	}
	return nil
}

// CheckRequest is the host policy gate. It permits a call through when no
// endpoint is configured so the tool can answer unavailable, and otherwise
// denies any explicitly named target outside the allowlist before the tool
// connects. A malformed call is left to the tool, which reports invalid_args.
func (c Config) CheckRequest(raw jsontext.Value) error {
	if c.URL == "" {
		return nil
	}
	var decoded struct {
		URL     string       `json:"url"`
		Actions []actionArgs `json:"actions"`
	}
	// A malformed call or target is left to the tool, which reports invalid_args;
	// the gate exists to deny a well-formed target outside the allowlist.
	if err := jsonv2.Unmarshal(raw, &decoded); err == nil {
		if decoded.URL != "" {
			if err := c.checkOrigin(decoded.URL); err != nil && !isInvalidArgs(err) {
				return err
			}
		}
		for _, action := range decoded.Actions {
			if actionType(action.Type) != actionNavigate || action.URL == "" {
				continue
			}
			if err := c.checkOrigin(action.URL); err != nil && !isInvalidArgs(err) {
				return err
			}
		}
	}
	return nil
}

// isInvalidArgs reports a malformed-input error.
func isInvalidArgs(err error) bool {
	var invalid *invalidArgsError
	return errors.As(err, &invalid)
}

// checkOrigin reports whether rawURL's normalized origin is allowed.
func (c Config) checkOrigin(rawURL string) error {
	normalized, err := validateTargetURL(rawURL)
	if err != nil {
		return &invalidArgsError{message: err.Error()}
	}
	origin, err := normalizedOrigin(normalized)
	if err != nil {
		return &invalidArgsError{message: err.Error()}
	}
	if !slices.Contains(c.AllowedOrigins, origin) {
		return &originDeniedError{origin: origin}
	}
	return nil
}

// normalizedOrigin returns the allowlist form of rawURL's origin. It delegates
// normalization to the SDK allowlist parser so the tool cannot drift from the
// configuration it is checked against.
func normalizedOrigin(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid url: %w", err)
	}
	candidate := &url.URL{Scheme: strings.ToLower(u.Scheme), Host: u.Host}
	normalized, err := tools.ParseWebAllowedOrigins([]string{candidate.String()})
	if err != nil {
		return "", err
	}
	return normalized[0], nil
}

// ImageNormalizer prepares one captured image for the model. The registry
// supplies it, so a screenshot is normalized exactly as read_image is.
type ImageNormalizer func(label string, src []byte) (tools.Image, error)

// Tool is one web_render implementation. Calls are serialized because the
// connection owns one page target.
type Tool struct {
	cfg        Config
	idle       time.Duration
	clickGrace time.Duration
	waitPoll   time.Duration
	normalize  ImageNormalizer

	mu       sync.Mutex
	client   *cdpClient
	lastUsed time.Time
	timer    *time.Timer
}

// New validates cfg and returns a tool. It connects lazily on the first call.
func New(cfg Config) (*Tool, error) {
	normalized, err := cfg.Normalized()
	if err != nil {
		return nil, err
	}
	return &Tool{cfg: normalized, idle: defaultIdleTimeout, clickGrace: clickNavigationGrace, waitPoll: waitPollInterval}, nil
}

// SetImageNormalizer attaches the registry's image path. It must be called
// before the first screenshot call.
func (t *Tool) SetImageNormalizer(normalize ImageNormalizer) {
	t.normalize = normalize
}

// Run executes one web_render call.
func (t *Tool) Run(ctx context.Context, _ tools.Call, raw jsontext.Value) tools.Result {
	prepared, err := parseArgs(raw)
	if err != nil {
		return failureFrom(err, 0)
	}
	if t.cfg.URL == "" {
		return tools.Failure(tools.CodeUnavailable,
			"web_render is not configured; set web_render_url (-web-render-url or ACODE_WEB_RENDER_URL) to a CDP endpoint")
	}
	if err := t.checkTargets(prepared); err != nil {
		return failureFrom(err, 0)
	}

	callCtx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()

	t.mu.Lock()
	defer t.mu.Unlock()
	client, err := t.ensureClient(callCtx)
	if err != nil {
		return failureFrom(err, t.cfg.Timeout)
	}
	t.touchLocked()
	result, err := t.execute(callCtx, client, prepared)
	if err != nil {
		if fatalForConnection(err) {
			t.dropClientLocked()
		}
		return failureFrom(err, t.cfg.Timeout)
	}
	return result
}

// checkTargets denies any explicitly named target outside the allowlist.
func (t *Tool) checkTargets(prepared preparedArgs) error {
	if prepared.url != "" {
		if err := t.cfg.checkOrigin(prepared.url); err != nil {
			return err
		}
	}
	for _, action := range prepared.actions {
		if actionType(action.Type) == actionNavigate && action.URL != "" {
			if err := t.cfg.checkOrigin(action.URL); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureClient returns the live connection, opening and preparing one when
// needed.
func (t *Tool) ensureClient(ctx context.Context) (*cdpClient, error) {
	if t.client != nil {
		return t.client, nil
	}
	endpoint, err := resolveEndpoint(ctx, t.cfg.URL, t.cfg.Key, t.cfg.Timeout)
	if err != nil {
		return nil, err
	}
	ws, err := dialWebSocket(ctx, endpoint, t.cfg.Key)
	if err != nil {
		return nil, err
	}
	client := newCDPClient(ws)
	if err := client.ensurePage(ctx); err != nil {
		client.Close(ctx)
		return nil, err
	}
	t.client = client
	return client, nil
}

// touchLocked records use and schedules the idle close. The caller holds mu.
func (t *Tool) touchLocked() {
	t.lastUsed = time.Now()
	if t.idle <= 0 {
		return
	}
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(t.idle, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.client == nil || time.Since(t.lastUsed) < t.idle {
			return
		}
		t.dropClientLocked()
	})
}

// dropClientLocked closes the connection and its page target and forgets both.
// The caller holds mu.
func (t *Tool) dropClientLocked() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if t.client != nil {
		// The socket may already be dead, and the close runs under the tool lock,
		// so it carries its own short deadline rather than whatever is left of the
		// call that failed.
		ctx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		defer cancel()
		t.client.Close(ctx)
		t.client = nil
	}
}

// execute performs one prepared call.
func (t *Tool) execute(ctx context.Context, client *cdpClient, prepared preparedArgs) (tools.Result, error) {
	if err := client.setViewport(ctx, prepared.viewport, prepared.media); err != nil {
		return tools.Result{}, err
	}
	if prepared.url != "" {
		if err := client.navigate(ctx, prepared.url); err != nil {
			return tools.Result{}, err
		}
		if err := t.enforceDocumentOrigin(ctx, client); err != nil {
			return tools.Result{}, err
		}
	}
	var popup popupReport
	for index, action := range prepared.actions {
		outcome, err := t.runAction(ctx, client, action)
		if err != nil {
			return tools.Result{}, fmt.Errorf("action %d (%s): %w", index+1, action.Type, err)
		}
		if outcome.popup != "" {
			popup = t.classifyPopup(outcome.popup)
		}
		if outcome.navigated {
			if err := t.enforceDocumentOrigin(ctx, client); err != nil {
				return tools.Result{}, err
			}
		}
	}
	// wait_for names the state the call is about to capture, including state
	// that only exists after an interaction.
	if prepared.waitFor != "" {
		if err := client.waitForSelector(ctx, prepared.waitFor, t.waitPoll); err != nil {
			return tools.Result{}, err
		}
	}

	finalURL, err := client.evalString(ctx, "location.href")
	if err != nil {
		return tools.Result{}, err
	}
	if err := t.checkFinalURL(finalURL); err != nil {
		return tools.Result{}, err
	}

	var result tools.Result
	if prepared.mode == ModeScreenshot {
		result, err = t.screenshot(ctx, client, prepared, finalURL, popup)
	} else {
		result, err = t.snapshot(ctx, client, prepared, finalURL, popup)
	}
	if err != nil {
		return tools.Result{}, err
	}
	// The page may navigate on its own while a measurement runs. The returned
	// bytes and text are refused unless the document is still allowed, so a
	// late navigation cannot smuggle an unlisted document out through a
	// capture that already happened.
	if err := t.enforceDocumentOrigin(ctx, client); err != nil {
		return tools.Result{}, err
	}
	return result, nil
}

// enforceDocumentOrigin checks the current document against the allowlist. A
// click may reach a URL the model did not name, so the check runs before any
// measurement is reported and again before a result is returned.
func (t *Tool) enforceDocumentOrigin(ctx context.Context, client *cdpClient) error {
	finalURL, err := client.evalString(ctx, "location.href")
	if err != nil {
		return err
	}
	return t.checkFinalURL(finalURL)
}

// checkFinalURL denies a document outside the allowlist. A document that is
// not http(s) is a transport outcome, not a policy denial: about:blank or a
// failed load is reported as fetch_failed so the model does not read it as an
// origin the operator refused.
func (t *Tool) checkFinalURL(finalURL string) error {
	origin, err := normalizedOrigin(finalURL)
	if err != nil {
		return fmt.Errorf("the rendered document is not an http(s) page: %s", truncateBytes(sanitizeInline(finalURL), maxURLBytes))
	}
	if !slices.Contains(t.cfg.AllowedOrigins, origin) {
		return &originDeniedError{origin: origin}
	}
	return nil
}

// popupReport is one popup a click opened. The document is never attached or
// measured; only its existence, and its URL when that origin is allowed, are
// reported.
type popupReport struct {
	url    string
	denied bool
}

// classifyPopup decides whether a popup URL may be reported. A popup on an
// origin outside the allowlist is recorded as opened but not named, because
// naming it would hand the model a URL the operator excluded.
func (t *Tool) classifyPopup(rawURL string) popupReport {
	origin, err := normalizedOrigin(rawURL)
	if err != nil || !slices.Contains(t.cfg.AllowedOrigins, origin) {
		return popupReport{denied: true}
	}
	return popupReport{url: truncateBytes(sanitizeInline(rawURL), maxURLBytes)}
}

// actionOutcome reports what one action did: a popup URL when a click opened
// one, and whether a document load was awaited.
type actionOutcome struct {
	popup     string
	navigated bool
}

// runAction executes one action.
func (t *Tool) runAction(ctx context.Context, client *cdpClient, action actionArgs) (actionOutcome, error) {
	switch actionType(action.Type) {
	case actionNavigate:
		if err := t.cfg.checkOrigin(action.URL); err != nil {
			return actionOutcome{}, err
		}
		return actionOutcome{navigated: true}, client.navigate(ctx, action.URL)
	case actionClick:
		center, err := client.elementCenter(ctx, action.Selector)
		if err != nil {
			return actionOutcome{}, err
		}
		popup, navigated, err := client.click(ctx, center, t.clickGrace)
		return actionOutcome{popup: popup, navigated: navigated}, err
	case actionHover:
		center, err := client.elementCenter(ctx, action.Selector)
		if err != nil {
			return actionOutcome{}, err
		}
		return actionOutcome{}, client.hover(ctx, center)
	case actionFocus:
		return actionOutcome{}, client.focus(ctx, action.Selector)
	case actionScroll:
		if action.Selector != "" {
			return actionOutcome{}, client.scrollTo(ctx, action.Selector)
		}
		return actionOutcome{}, client.scrollBy(ctx, valueOrZero(action.DX), valueOrZero(action.DY))
	case actionTypeText:
		return actionOutcome{}, client.insertText(ctx, action.Selector, *action.Text)
	default:
		return actionOutcome{}, invalidArgs("unknown action type %q", action.Type)
	}
}

// valueOrZero dereferences an optional offset.
func valueOrZero(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// fatalForConnection reports whether err leaves the page in an unknown state.
// Validation and policy errors do not, so the connection is reused.
func fatalForConnection(err error) bool {
	var invalid *invalidArgsError
	var denied *originDeniedError
	if errors.As(err, &invalid) || errors.As(err, &denied) {
		return false
	}
	if errors.Is(err, errSelectorTimeout) {
		return false
	}
	return true
}

// failureFrom maps one tool error onto the SDK result vocabulary. Every
// message is page- or engine-controlled, so each is sanitized and capped here
// rather than at each error site.
func failureFrom(err error, timeout time.Duration) tools.Result {
	message := func(text string) string {
		return truncateBytes(sanitizeInline(text), maxErrorBytes)
	}
	var invalid *invalidArgsError
	if errors.As(err, &invalid) {
		return tools.Failure(tools.CodeInvalidArgs, message(invalid.message))
	}
	var denied *originDeniedError
	if errors.As(err, &denied) {
		return tools.Failure(tools.CodePermissionDenied, message(denied.Error()))
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		text := "web_render timed out"
		if timeout > 0 {
			text = fmt.Sprintf("web_render timed out after %s", timeout)
		}
		return tools.Result{OK: false, Code: tools.CodeTimeout, Error: text, TimedOut: true}
	case errors.Is(err, context.Canceled):
		return tools.Failure(tools.CodeCanceled, "web_render was canceled")
	case errors.Is(err, errSelectorTimeout):
		return tools.Result{OK: false, Code: tools.CodeTimeout, Error: message(err.Error()), TimedOut: true}
	case errors.Is(err, tools.ErrTooLarge), errors.Is(err, errImageTooLarge), errors.Is(err, errCaptureTooLarge):
		return tools.Failure(tools.CodeTooLarge, message(err.Error()))
	case errors.Is(err, tools.ErrInvalidImage):
		return tools.Failure(tools.CodeInvalidImage, message(err.Error()))
	case errors.Is(err, tools.ErrNoImageSupport):
		return tools.Failure(tools.CodeUnavailable, message(err.Error()))
	default:
		return tools.Failure(tools.CodeFetchFailed, message(err.Error()))
	}
}

// sanitizeInline makes untrusted text safe for one result line: invalid UTF-8
// becomes U+FFFD and control characters other than a plain tab become spaces.
func sanitizeInline(text string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			builder.WriteByte(' ')
		case unicode.IsControl(r):
			builder.WriteByte(' ')
		default:
			builder.WriteRune(r)
		}
	}
	return strings.TrimSpace(builder.String())
}

// truncateBytes shortens text to at most limit bytes on a rune boundary.
func truncateBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
