package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eddiectc/acode/internal/render"
	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/session"
	"github.com/eddiectc/aharness/tools"
)

const (
	providerName      = "opencode-go"
	providerUnorouter = "unorouter"

	// Run budgets default to unlimited. A zero value disables the
	// corresponding check; each flag accepts an explicit positive budget.
	defaultMaxTurns       = 0
	defaultMaxTotalTokens = 0
	defaultSessionTimeout = time.Duration(0)
	defaultModelTimeout   = time.Duration(0)
	// defaultMaxSubagents bounds one run's fresh delegated children. It is a
	// fan-out guard, not a spend budget; 0 means unlimited.
	defaultMaxSubagents = 8

	defaultUISizeWidth  = 100
	defaultUISizeHeight = 30
)

// Mode selects the front end for one process invocation.
type Mode int

const (
	// ModeTUI is the default interactive terminal UI.
	ModeTUI Mode = iota
	// ModeBatch is the one-shot CLI.
	ModeBatch
	// ModeUIJSON is the headless JSONL TUI driver.
	ModeUIJSON
)

// config is the effective command-line and environment configuration. Session
// mode fields are resolved before session-dependent values are inherited.
type config struct {
	Task       string
	TaskSource string
	TaskSet    bool

	Workspace string
	StateDir  string
	Model     string
	Provider  string
	Dialect   model.Dialect
	// ProviderBaseURL is the explicit provider prefix that catalog model
	// routes are rewritten under: the override's scheme, host, and path prefix
	// replace the catalog route's while the model path is preserved. Empty
	// uses each model's catalog URL directly.
	ProviderBaseURL string
	// BaseURL is the effective model route sent to the provider: the catalog
	// model base URL rewritten under ProviderBaseURL when that is set.
	BaseURL string
	Token   string
	// SearXNGURL is the validated web_search base URL. Empty disables search.
	SearXNGURL string
	// WebTimeout bounds one web_fetch request, covering connect, redirects,
	// and body reads.
	WebTimeout time.Duration
	// WebFetchProvider selects the compiled-in web_fetch adapter.
	WebFetchProvider string
	// WebFetchURL is the validated Crawl4AI endpoint and WebFetchKey its
	// bearer token. The key is never logged.
	WebFetchURL string
	WebFetchKey string
	// WebAllowedOrigins holds the normalized exact scheme://host:port origins
	// that may resolve to loopback, private, or shared address space. It is
	// empty by default, so the refusal is the default, and only host
	// configuration can widen it; model input and fetched content cannot. The
	// same list bounds every web_render target.
	WebAllowedOrigins []string
	// WebAllowedOriginsFlagged reports that -web-allowed-origins supplied the
	// effective list on this invocation. An unattended run (-batch or -ui-json)
	// requires it before web_render may run: there is nobody present to approve
	// a per-call reach into a local origin, so the operator naming origins on
	// the command line is the approval. A list from the environment or the
	// config file is not.
	WebAllowedOriginsFlagged bool
	// WebRenderURL is the validated CDP endpoint for web_render. Empty keeps
	// the tool registered and makes it return unavailable.
	WebRenderURL string
	// WebRenderKey is the CDP bearer token. It is never logged.
	WebRenderKey string
	// WebRenderTimeout bounds one web_render call.
	WebRenderTimeout time.Duration
	// ImageGenerationURL is the validated OpenAI-compatible image provider base
	// URL for generate_image. Empty keeps the tool registered and makes it
	// return unavailable.
	ImageGenerationURL string
	// ImageGenerationModel is the provider image model identifier.
	ImageGenerationModel string
	// ImageGenerationKey is the optional provider bearer token. It is never
	// logged.
	ImageGenerationKey string
	// ImageGenerationTimeout bounds one generate_image provider request.
	ImageGenerationTimeout time.Duration
	// ModelGenerationURL is the validated OpenAI-compatible 3D model provider
	// base URL for generate_model. Empty keeps the tool registered and makes it
	// return unavailable.
	ModelGenerationURL string
	// ModelGenerationModel is the provider 3D model identifier.
	ModelGenerationModel string
	// ModelGenerationKey is the optional provider bearer token. It is never
	// logged.
	ModelGenerationKey string
	// ModelGenerationTimeout bounds one generate_model provider request.
	ModelGenerationTimeout time.Duration

	MaxTurns         int
	MaxTotalTokens   int
	MaxSubagents     int
	MaxContextTokens int
	MaxOutputTokens  int
	// ThinkingEffort is the effective effort after clearing "default". Empty
	// means the provider/model default.
	ThinkingEffort string
	// InputLimit is the catalog's optional input ceiling for the selected
	// model. Zero means the context window minus the safety margin applies.
	InputLimit int
	// ImageInput is the selected model's catalog image capability. Nil means
	// unknown, which is what a resume or fork without an explicit model
	// inherits: read_image then runs and the provider decides.
	ImageInput     *bool
	Limits         agent.Limits
	SessionTimeout time.Duration
	ModelTimeout   time.Duration
	// HTTPTimeout is the total bound for one buffered provider request,
	// including body reads. For streamed requests it bounds only waiting
	// for response headers; the SDK fails a streamed body after its idle
	// timeout without data instead. Resolved positive before the adapter
	// is built.
	HTTPTimeout time.Duration
	// CatalogTimeout bounds one catalog request, including body reads.
	CatalogTimeout time.Duration
	LogRequests    bool
	RequireUsage   bool
	// UIRich, UIExpandAll, and UITheme are the TUI's initial assistant
	// rendering mode, fold mode, and palette. They are display-only preferences
	// from the config file; no session event records them.
	UIRich      bool
	UIExpandAll bool
	UITheme     string
	// Pricing is the effective model's catalog price snapshot. It is
	// observational and may be unavailable when no catalog was loaded.
	Pricing model.Pricing

	ResumeID string
	ForkID   string

	Mode         Mode
	Batch        bool
	UIJSON       bool
	UISizeWidth  int
	UISizeHeight int

	Stream    bool
	StreamSet bool

	// The recorded session contract. Agent is replayed on resume and fork.
	// The observed prompt text is the engine host's; this process never
	// records or touches it.
	Agent string
	// Agents is the discovered definition catalog rendered into the current
	// parent prompt.
	Agents []agent.AgentInfo

	ShowVersion       bool
	ListModels        bool
	RefreshModels     bool
	ModelsDevURL      string
	ProviderModelsURL string
	// ProviderModelsFile is the optional operator-supplied model seed file for
	// provider_models_url discovery. Its entries replace the models.dev seed.
	ProviderModelsFile string
	HarnessVersion     string
	PromptVersion      string
	ToolsetVersion     string
	// ConfigPath is the resolved config file path, empty when no file is
	// consulted. It is reported at startup for operator visibility.
	ConfigPath string
	// AgentOverrides is the agent_overrides object from the config file. It is
	// applied to the discovered catalog when the TUI host opens; batch mode has
	// no delegate grant and therefore never resolves it.
	AgentOverrides map[string]agent.AgentOverride
	// SettingSources maps each config-file key to the layer that supplied its
	// effective value at startup: "flag <name>", "environment <NAME>",
	// "config file", or "default". The TUI settings browser uses it to explain
	// which value wins and why a saved key does not change this process.
	SettingSources map[string]string

	modelSet          bool
	providerSet       bool
	workspaceSet      bool
	maxTurnsSet       bool
	maxTotalTokensSet bool
	maxSubagentsSet   bool
	maxContextSet     bool
	maxContextValue   int
	maxOutputSet      bool
	sessionTimeoutSet bool
	modelTimeoutSet   bool
	httpTimeoutSet    bool
	catalogTimeoutSet bool
	thinkingEffortSet bool
}

// envSettings is the environment layer. It is parsed before flags so defaults
// are environment-aware and environment errors remain config errors. Each
// value carries a "set" bit because an empty variable means unset, which lets
// the config-file layer below it apply.
type envSettings struct {
	model                     string
	provider                  string
	providerSet               bool
	workspace                 string
	workspaceSet              bool
	stateDir                  string
	token                     string
	baseURL                   string
	baseURLSet                bool
	searxngURL                string
	searxngURLSet             bool
	webTimeout                time.Duration
	webTimeoutSet             bool
	webFetchProvider          string
	webFetchProviderSet       bool
	webFetchURL               string
	webFetchURLSet            bool
	webFetchKey               string
	webFetchKeySet            bool
	webAllowedOrigins         []string
	webAllowedOriginsSet      bool
	webRenderURL              string
	webRenderURLSet           bool
	webRenderKey              string
	webRenderKeySet           bool
	webRenderTimeout          time.Duration
	webRenderTimeoutSet       bool
	imageGenerationURL        string
	imageGenerationURLSet     bool
	imageGenerationModel      string
	imageGenerationModelSet   bool
	imageGenerationKey        string
	imageGenerationKeySet     bool
	imageGenerationTimeout    time.Duration
	imageGenerationTimeoutSet bool
	modelGenerationURL        string
	modelGenerationURLSet     bool
	modelGenerationModel      string
	modelGenerationModelSet   bool
	modelGenerationKey        string
	modelGenerationKeySet     bool
	modelGenerationTimeout    time.Duration
	modelGenerationTimeoutSet bool
	modelsDevURL              string
	providerModelsURL         string
	providerModelsURLSet      bool
	providerModelsFile        string
	thinkingEffort            string
	thinkingEffortSet         bool
	maxTurns                  int
	maxTurnsSet               bool
	maxTotalTokens            int
	maxTotalTokensSet         bool
	maxSubagents              int
	maxSubagentsSet           bool
	maxContext                int
	maxContextSet             bool
	maxOutput                 int
	maxOutputSet              bool
	sessionTimeout            time.Duration
	sessionTimeoutSet         bool
	modelTimeout              time.Duration
	modelTimeoutSet           bool
	httpTimeout               time.Duration
	httpTimeoutSet            bool
	catalogTimeout            time.Duration
	catalogTimeoutSet         bool
	requireUsage              bool
	requireUsageSet           bool
	logRequests               bool
	logRequestsSet            bool
	config                    string
}

// envInt reads an optional integer environment variable.
func envInt(getenv func(string) string, name string) (int, bool, error) {
	raw := getenv(name)
	if raw == "" {
		return 0, false, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false, fmt.Errorf("parse %s %q: %w", name, raw, err)
	}
	return n, true, nil
}

// envDuration reads an optional duration environment variable. Durations use
// the same "90s"/"2h" spelling as the flags.
func envDuration(getenv func(string) string, name string) (time.Duration, bool, error) {
	raw := getenv(name)
	if raw == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, false, fmt.Errorf("parse %s %q: %w", name, raw, err)
	}
	return d, true, nil
}

// envBool reads an optional boolean environment variable.
func envBool(getenv func(string) string, name string) (bool, bool, error) {
	raw := getenv(name)
	if raw == "" {
		return false, false, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false, fmt.Errorf("parse %s %q: %w", name, raw, err)
	}
	return b, true, nil
}

// parseWebOriginList parses a comma-separated origin allowlist from a flag or
// environment variable. An empty value is the empty list, which is how a flag
// clears a lower layer. Entries are trimmed, normalized, deduplicated, and
// capped by tools.ParseWebAllowedOrigins; an origin contains no comma, so the
// separator is unambiguous.
func parseWebOriginList(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	entries := strings.Split(raw, ",")
	for i := range entries {
		entries[i] = strings.TrimSpace(entries[i])
	}
	return tools.ParseWebAllowedOrigins(entries)
}

// validateWebAllowedOrigins normalizes an origin list and checks it against the
// selected web fetch provider. The builtin provider enforces the list on every
// hop; Crawl4AI cannot, so a non-empty list with that provider is rejected here
// instead of failing every web_fetch call later.
func validateWebAllowedOrigins(provider string, raw []string) ([]string, error) {
	origins, err := tools.ParseWebAllowedOrigins(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateWebFetchAllowedOrigins(provider, origins); err != nil {
		return nil, err
	}
	if len(origins) == 0 {
		return nil, nil
	}
	return origins, nil
}

// durationOr returns value when it was set, otherwise fallback. It keeps the
// help text honest for a timeout whose flag default is the built-in value
// rather than the zero sentinel: an unset variable must not print 0s when the
// effective default is positive.
func durationOr(value time.Duration, set bool, fallback time.Duration) time.Duration {
	if !set {
		return fallback
	}
	return value
}

func loadEnv(getenv func(string) string) (envSettings, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	env := envSettings{
		model:                getenv("ACODE_MODEL"),
		provider:             getenv("ACODE_PROVIDER"),
		workspace:            getenv("ACODE_WORKSPACE"),
		stateDir:             getenv("ACODE_STATE_DIR"),
		token:                getenv("ACODE_PROVIDER_TOKEN"),
		baseURL:              getenv("ACODE_PROVIDER_BASE_URL"),
		searxngURL:           getenv("ACODE_SEARXNG_URL"),
		webFetchProvider:     getenv("ACODE_WEB_FETCH_PROVIDER"),
		webFetchURL:          getenv("ACODE_WEB_FETCH_URL"),
		webFetchKey:          getenv("ACODE_WEB_FETCH_KEY"),
		webRenderURL:         getenv("ACODE_WEB_RENDER_URL"),
		webRenderKey:         getenv("ACODE_WEB_RENDER_KEY"),
		imageGenerationURL:   getenv("ACODE_IMAGE_GENERATION_URL"),
		imageGenerationModel: getenv("ACODE_IMAGE_GENERATION_MODEL"),
		imageGenerationKey:   getenv("ACODE_IMAGE_GENERATION_KEY"),
		modelGenerationURL:   getenv("ACODE_MODEL_GENERATION_URL"),
		modelGenerationModel: getenv("ACODE_MODEL_GENERATION_MODEL"),
		modelGenerationKey:   getenv("ACODE_MODEL_GENERATION_KEY"),
		modelsDevURL:         getenv("ACODE_MODELS_DEV_URL"),
		providerModelsURL:    getenv("ACODE_PROVIDER_MODELS_URL"),
		providerModelsFile:   getenv("ACODE_PROVIDER_MODELS_FILE"),
		thinkingEffort:       getenv("ACODE_THINKING_EFFORT"),
		config:               getenv("ACODE_CONFIG"),
	}
	env.providerSet = env.provider != ""
	env.workspaceSet = env.workspace != ""
	env.baseURLSet = env.baseURL != ""
	env.searxngURLSet = env.searxngURL != ""
	env.webFetchProviderSet = env.webFetchProvider != ""
	env.webFetchURLSet = env.webFetchURL != ""
	env.webFetchKeySet = env.webFetchKey != ""
	env.webRenderURLSet = env.webRenderURL != ""
	env.webRenderKeySet = env.webRenderKey != ""
	env.imageGenerationURLSet = env.imageGenerationURL != ""
	env.imageGenerationModelSet = env.imageGenerationModel != ""
	env.imageGenerationKeySet = env.imageGenerationKey != ""
	env.modelGenerationURLSet = env.modelGenerationURL != ""
	env.modelGenerationModelSet = env.modelGenerationModel != ""
	env.modelGenerationKeySet = env.modelGenerationKey != ""
	env.thinkingEffortSet = env.thinkingEffort != ""

	var err error
	if env.baseURLSet {
		if err := validateBaseURL(env.baseURL); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_PROVIDER_BASE_URL: %w", err)
		}
	}
	if env.searxngURLSet {
		env.searxngURL, err = tools.ParseSearXNGURL(env.searxngURL)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_SEARXNG_URL: %w", err)
		}
	}
	if env.webFetchProviderSet {
		env.webFetchProvider, err = tools.ParseWebFetchProvider(env.webFetchProvider)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_FETCH_PROVIDER: %w", err)
		}
	}
	if env.webFetchURLSet {
		env.webFetchURL, err = tools.ParseWebFetchURL(env.webFetchURL)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_FETCH_URL: %w", err)
		}
	}
	if env.webFetchKeySet {
		if err := tools.ValidateWebFetchKey(env.webFetchKey); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_FETCH_KEY: %w", err)
		}
	}
	if env.webRenderURLSet {
		normalized, err := render.ValidateEndpointURL(env.webRenderURL)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_RENDER_URL: %w", err)
		}
		env.webRenderURL = normalized
	}
	if env.webRenderKeySet {
		if err := render.ValidateKey(env.webRenderKey); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_RENDER_KEY: %w", err)
		}
	}
	if env.webRenderTimeout, env.webRenderTimeoutSet, err = envDuration(getenv, "ACODE_WEB_RENDER_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.webRenderTimeoutSet {
		if err := validateWebRenderTimeout(env.webRenderTimeout); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_RENDER_TIMEOUT: %w", err)
		}
	}
	if env.imageGenerationURLSet {
		normalized, err := tools.ParseImageGenerationEndpoint(env.imageGenerationURL)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_IMAGE_GENERATION_URL: %w", err)
		}
		env.imageGenerationURL = normalized
	}
	if env.imageGenerationTimeout, env.imageGenerationTimeoutSet, err = envDuration(getenv, "ACODE_IMAGE_GENERATION_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.imageGenerationTimeoutSet {
		if err := validateImageGenerationTimeout(env.imageGenerationTimeout); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_IMAGE_GENERATION_TIMEOUT: %w", err)
		}
	}
	if env.modelGenerationURLSet {
		normalized, err := tools.ParseModelGenerationEndpoint(env.modelGenerationURL)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_MODEL_GENERATION_URL: %w", err)
		}
		env.modelGenerationURL = normalized
	}
	if env.modelGenerationTimeout, env.modelGenerationTimeoutSet, err = envDuration(getenv, "ACODE_MODEL_GENERATION_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.modelGenerationTimeoutSet {
		if err := validateModelGenerationTimeout(env.modelGenerationTimeout); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_MODEL_GENERATION_TIMEOUT: %w", err)
		}
	}
	// An empty value means unset so the file layer applies. A whitespace-only
	// value is a padded empty, not an operator naming no origin, so it is
	// unset too; an explicit -web-allowed-origins "" still clears the list.
	if raw := getenv("ACODE_WEB_ALLOWED_ORIGINS"); strings.TrimSpace(raw) != "" {
		env.webAllowedOrigins, err = parseWebOriginList(raw)
		if err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_ALLOWED_ORIGINS: %w", err)
		}
		env.webAllowedOriginsSet = true
	}
	if env.webTimeout, env.webTimeoutSet, err = envDuration(getenv, "ACODE_WEB_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.webTimeoutSet {
		if err := validateWebTimeout(env.webTimeout); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_WEB_TIMEOUT: %w", err)
		}
	}
	if env.maxTurns, env.maxTurnsSet, err = envInt(getenv, "ACODE_MAX_TURNS"); err != nil {
		return envSettings{}, err
	}
	if env.maxTotalTokens, env.maxTotalTokensSet, err = envInt(getenv, "ACODE_MAX_TOTAL_TOKENS"); err != nil {
		return envSettings{}, err
	}
	if env.maxSubagents, env.maxSubagentsSet, err = envInt(getenv, "ACODE_MAX_SUBAGENTS"); err != nil {
		return envSettings{}, err
	}
	if env.maxContext, env.maxContextSet, err = envInt(getenv, "ACODE_MAX_CONTEXT_TOKENS"); err != nil {
		return envSettings{}, err
	}
	if env.maxOutput, env.maxOutputSet, err = envInt(getenv, "ACODE_MAX_OUTPUT_TOKENS"); err != nil {
		return envSettings{}, err
	}
	if env.sessionTimeout, env.sessionTimeoutSet, err = envDuration(getenv, "ACODE_SESSION_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.modelTimeout, env.modelTimeoutSet, err = envDuration(getenv, "ACODE_MODEL_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.httpTimeout, env.httpTimeoutSet, err = envDuration(getenv, "ACODE_HTTP_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if env.catalogTimeout, env.catalogTimeoutSet, err = envDuration(getenv, "ACODE_CATALOG_TIMEOUT"); err != nil {
		return envSettings{}, err
	}
	if raw := strings.TrimSpace(env.providerModelsURL); raw != "" {
		if err := validateBaseURL(raw); err != nil {
			return envSettings{}, fmt.Errorf("ACODE_PROVIDER_MODELS_URL: %w", err)
		}
		env.providerModelsURL = raw
		env.providerModelsURLSet = true
	} else if env.providerModelsURL != "" {
		// Explicit empty means unset.
		env.providerModelsURL = ""
	}
	if raw := strings.TrimSpace(env.providerModelsFile); raw != "" {
		if strings.ContainsAny(raw, "\x00\r\n") {
			return envSettings{}, errors.New("ACODE_PROVIDER_MODELS_FILE must be a single path")
		}
		env.providerModelsFile = raw
	} else {
		env.providerModelsFile = ""
	}
	if env.requireUsage, env.requireUsageSet, err = envBool(getenv, "ACODE_REQUIRE_USAGE"); err != nil {
		return envSettings{}, err
	}
	if env.logRequests, env.logRequestsSet, err = envBool(getenv, "ACODE_LOG_REQUESTS"); err != nil {
		return envSettings{}, err
	}
	return env, nil
}

// parseConfig resolves flags, environment, the optional config file, and
// defaults in that order (first match wins) and validates what can be
// validated before a session log is opened. Resume and fork defer
// model/workspace/limit inheritance to applySessionDefaults.
func parseConfig(args []string, getenv func(string) string, out io.Writer) (config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if out == nil {
		out = io.Discard
	}
	if versionRequested(args) {
		return config{ShowVersion: true}, nil
	}

	env, err := loadEnv(getenv)
	if err != nil {
		return config{}, err
	}

	fs := flag.NewFlagSet("acode", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		configFile             string
		task                   string
		taskFile               string
		workspace              string
		stateDir               string
		modelName              string
		providerNameFlag       string
		listModels             bool
		refreshModels          bool
		resumeID               string
		forkID                 string
		batch                  bool
		uiJSON                 bool
		uiSize                 string
		stream                 bool
		maxTurns               int
		maxTotalTokens         int
		maxSubagents           int
		maxContextTokens       int
		maxOutputTokens        int
		thinkingEffort         string
		sessionTimeout         time.Duration
		modelTimeout           time.Duration
		httpTimeout            time.Duration
		catalogTimeout         time.Duration
		providerBaseURL        string
		providerModelsURL      string
		providerModelsFile     string
		searxngURL             string
		webTimeout             time.Duration
		webFetchProvider       string
		webFetchURL            string
		webFetchKey            string
		webOrigins             string
		webRenderURL           string
		webRenderKey           string
		webRenderTimeout       time.Duration
		imageGenerationURL     string
		imageGenerationModel   string
		imageGenerationKey     string
		imageGenerationTimeout time.Duration
		modelGenerationURL     string
		modelGenerationModel   string
		modelGenerationKey     string
		modelGenerationTimeout time.Duration
		requireUsage           bool
		logRequests            bool
		showVersion            bool
	)
	fs.StringVar(&configFile, "config", env.config, "JSON config file (default: ACODE_CONFIG, then "+configFileHint+"; \"\" disables it)")
	fs.StringVar(&task, "task", "", "task text; seeds the first message in TUI modes")
	fs.StringVar(&taskFile, "task-file", "", "file containing the task; seeds the first message in TUI modes")
	fs.StringVar(&workspace, "workspace", env.workspace, "workspace directory (default: ACODE_WORKSPACE, then the current directory; inherited on resume/fork)")
	fs.StringVar(&stateDir, "state-dir", env.stateDir, "state directory (default: ACODE_STATE_DIR, then ~/.acode)")
	fs.StringVar(&modelName, "model", env.model, "model ID from the provider catalog (required for a new session)")
	providerDefault := env.provider
	if providerDefault == "" {
		providerDefault = providerName
	}
	fs.StringVar(&providerNameFlag, "provider", providerDefault, "provider catalog key (supported: "+strings.Join(supportedProviders, ", ")+")")
	fs.BoolVar(&listModels, "list-models", false, "print the usable provider catalog and exit")
	fs.BoolVar(&refreshModels, "refresh-models", false, "unconditionally refresh the model catalog cache and exit")
	fs.StringVar(&resumeID, "resume", "", "continue an existing v2 session under the state directory")
	fs.StringVar(&forkID, "fork", "", "create a new v2 session from an existing v2 session")
	fs.BoolVar(&batch, "batch", false, "force the one-shot CLI instead of the interactive TUI")
	fs.BoolVar(&uiJSON, "ui-json", false, "run the TUI headlessly with the versioned JSONL protocol")
	fs.StringVar(&uiSize, "ui-size", fmt.Sprintf("%dx%d", defaultUISizeWidth, defaultUISizeHeight),
		fmt.Sprintf("initial -ui-json frame size (WxH, %dx%d-%dx%d)",
			tui.MinUISizeWidth, tui.MinUISizeHeight, tui.MaxUISizeWidth, tui.MaxUISizeHeight))
	fs.BoolVar(&stream, "stream", false, "stream assistant text in batch mode (implied in TUI modes)")
	fs.IntVar(&maxTurns, "max-turns", env.maxTurns, "maximum cumulative model turns (0: unlimited; negative is invalid)")
	fs.IntVar(&maxTotalTokens, "max-total-tokens", env.maxTotalTokens, "cumulative token budget (0: unlimited; negative is invalid)")
	maxSubagentsDefault := env.maxSubagents
	if !env.maxSubagentsSet {
		maxSubagentsDefault = defaultMaxSubagents
	}
	fs.IntVar(&maxSubagents, "max-subagents", maxSubagentsDefault, "fresh delegated children per run (0: unlimited; negative is invalid)")
	fs.IntVar(&maxContextTokens, "max-context-tokens", env.maxContext, "per-call context window (0: use the model catalog)")
	fs.DurationVar(&sessionTimeout, "session-timeout", env.sessionTimeout, "per-run wall-clock timeout (0: no deadline; negative is invalid)")
	fs.DurationVar(&modelTimeout, "model-timeout", env.modelTimeout, "per-model-call harness timeout (0: no deadline; negative is invalid)")
	fs.DurationVar(&httpTimeout, "http-timeout", durationOr(env.httpTimeout, env.httpTimeoutSet, model.DefaultHTTPTimeout), "provider HTTP timeout: buffered requests are bounded in total including body reads; streamed requests bound the wait for response headers, and streamed bodies fail after the SDK idle timeout without data (default: ACODE_HTTP_TIMEOUT, then "+model.DefaultHTTPTimeout.String()+"; must be positive)")
	fs.DurationVar(&catalogTimeout, "catalog-timeout", durationOr(env.catalogTimeout, env.catalogTimeoutSet, model.CatalogRequestTimeout), "catalog HTTP request timeout, including body reads (default: ACODE_CATALOG_TIMEOUT, then "+model.CatalogRequestTimeout.String()+"; must be positive)")
	fs.IntVar(&maxOutputTokens, "max-output-tokens", env.maxOutput, "maximum output tokens per model call (0: no harness cap; negative is invalid)")
	fs.StringVar(&thinkingEffort, "thinking-effort", env.thinkingEffort, "model-advertised reasoning effort for model calls, or \"default\" to clear (default: ACODE_THINKING_EFFORT)")
	fs.StringVar(&providerBaseURL, "provider-base-url", env.baseURL, "provider base URL prefix; catalog model routes are rewritten under it keeping each model path (default: ACODE_PROVIDER_BASE_URL, then the config file; empty uses the catalog routes)")
	fs.StringVar(&searxngURL, "searxng-url", env.searxngURL, "SearXNG base URL for web_search (default: ACODE_SEARXNG_URL, then the config file; empty disables search)")
	fs.DurationVar(&webTimeout, "web-timeout", durationOr(env.webTimeout, env.webTimeoutSet, tools.WebTimeoutDefault), "web_fetch request timeout, including body reads (default: ACODE_WEB_TIMEOUT, then "+tools.WebTimeoutDefault.String()+"; maximum "+tools.WebTimeoutMax.String()+")")
	webFetchProviderDefault := env.webFetchProvider
	if webFetchProviderDefault == "" {
		webFetchProviderDefault = tools.WebFetchProviderBuiltin
	}
	fs.StringVar(&webFetchProvider, "web-fetch-provider", webFetchProviderDefault, "web_fetch provider: builtin or crawl4ai (default: ACODE_WEB_FETCH_PROVIDER, then the config file, then builtin)")
	fs.StringVar(&webFetchURL, "web-fetch-url", env.webFetchURL, "Crawl4AI endpoint for web_fetch (default: ACODE_WEB_FETCH_URL, then the config file; required for crawl4ai)")
	// The key default stays empty so -h and flag-error text never echo the
	// environment secret; resolution below still prefers an explicit flag.
	fs.StringVar(&webFetchKey, "web-fetch-key", "", "Crawl4AI bearer token (default: ACODE_WEB_FETCH_KEY, then the config file; never logged)")
	fs.Func("web-allowed-origins", "comma-separated `origins` (scheme://host:port) that may resolve to loopback, private, or shared addresses (default: ACODE_WEB_ALLOWED_ORIGINS, then the config file; empty keeps the refusal)",
		func(value string) error {
			webOrigins = value
			return nil
		})
	fs.StringVar(&webRenderURL, "web-render-url", env.webRenderURL, "CDP endpoint for web_render: ws, wss, http, or https (default: ACODE_WEB_RENDER_URL, then the config file; empty keeps the tool registered and it answers unavailable)")
	// The key default stays empty so -h and flag-error text never echo the
	// environment secret; resolution below still prefers an explicit flag.
	fs.StringVar(&webRenderKey, "web-render-key", "", "CDP bearer token for web_render (default: ACODE_WEB_RENDER_KEY, then the config file; never logged)")
	fs.DurationVar(&webRenderTimeout, "web-render-timeout", durationOr(env.webRenderTimeout, env.webRenderTimeoutSet, render.DefaultTimeout), "web_render call timeout (default: ACODE_WEB_RENDER_TIMEOUT, then "+render.DefaultTimeout.String()+"; maximum "+render.MaxTimeout.String()+")")
	fs.StringVar(&imageGenerationURL, "image-generation-url", env.imageGenerationURL, "OpenAI-compatible base URL for generate_image (default: ACODE_IMAGE_GENERATION_URL, then the config file; empty keeps the tool registered and it answers unavailable)")
	fs.StringVar(&imageGenerationModel, "image-generation-model", env.imageGenerationModel, "image model for generate_image (default: ACODE_IMAGE_GENERATION_MODEL, then the config file; required with the URL)")
	// The key default stays empty so -h and flag-error text never echo the
	// environment secret; resolution below still prefers an explicit flag.
	fs.StringVar(&imageGenerationKey, "image-generation-key", "", "image provider bearer token (default: ACODE_IMAGE_GENERATION_KEY, then the config file; never logged)")
	fs.DurationVar(&imageGenerationTimeout, "image-generation-timeout", durationOr(env.imageGenerationTimeout, env.imageGenerationTimeoutSet, tools.ImageTimeoutDefault), "generate_image provider request timeout (default: ACODE_IMAGE_GENERATION_TIMEOUT, then "+tools.ImageTimeoutDefault.String()+"; maximum "+tools.ImageTimeoutMax.String()+")")
	fs.StringVar(&modelGenerationURL, "model-generation-url", env.modelGenerationURL, "OpenAI-compatible base URL for generate_model (default: ACODE_MODEL_GENERATION_URL, then the config file; empty keeps the tool registered and it answers unavailable)")
	fs.StringVar(&modelGenerationModel, "model-generation-model", env.modelGenerationModel, "3D model for generate_model (default: ACODE_MODEL_GENERATION_MODEL, then the config file; required with the URL)")
	// The key default stays empty so -h and flag-error text never echo the
	// environment secret; resolution below still prefers an explicit flag.
	fs.StringVar(&modelGenerationKey, "model-generation-key", "", "3D model provider bearer token (default: ACODE_MODEL_GENERATION_KEY, then the config file; never logged)")
	fs.DurationVar(&modelGenerationTimeout, "model-generation-timeout", durationOr(env.modelGenerationTimeout, env.modelGenerationTimeoutSet, tools.ModelGenerationTimeoutDefault), "generate_model provider request timeout (default: ACODE_MODEL_GENERATION_TIMEOUT, then "+tools.ModelGenerationTimeoutDefault.String()+"; maximum "+tools.ModelGenerationTimeoutMax.String()+")")
	fs.BoolVar(&requireUsage, "require-usage", false, "fail with protocol_error when a completed model response omits provider usage")
	fs.BoolVar(&logRequests, "log-requests", false, "record each projected model request as a debug event (default: ACODE_LOG_REQUESTS)")
	fs.BoolVar(&showVersion, "version", false, "print build information and exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeUsage(out, fs)
		}
		return config{}, err
	}
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	if visited["searxng-url"] {
		normalized, err := tools.ParseSearXNGURL(searxngURL)
		if err != nil {
			return config{}, fmt.Errorf("-searxng-url: %w", err)
		}
		searxngURL = normalized
	}
	if visited["web-timeout"] {
		if err := validateWebTimeout(webTimeout); err != nil {
			return config{}, fmt.Errorf("-web-timeout: %w", err)
		}
	}
	if visited["web-fetch-provider"] {
		normalized, err := tools.ParseWebFetchProvider(webFetchProvider)
		if err != nil {
			return config{}, fmt.Errorf("-web-fetch-provider: %w", err)
		}
		webFetchProvider = normalized
	}
	if visited["web-fetch-url"] {
		normalized, err := tools.ParseWebFetchURL(webFetchURL)
		if err != nil {
			return config{}, fmt.Errorf("-web-fetch-url: %w", err)
		}
		webFetchURL = normalized
	}
	if visited["web-fetch-key"] {
		if err := tools.ValidateWebFetchKey(webFetchKey); err != nil {
			return config{}, fmt.Errorf("-web-fetch-key: %w", err)
		}
	}
	// An explicit empty -web-render-url clears the endpoint rather than naming a
	// bad one, so no flag would otherwise be able to clear a lower layer. The
	// resolution below and the file layer skip the same empty value, and
	// -web-render-key "" clears the key the same way.
	if visited["web-render-url"] && webRenderURL != "" {
		normalized, err := render.ValidateEndpointURL(webRenderURL)
		if err != nil {
			return config{}, fmt.Errorf("-web-render-url: %w", err)
		}
		webRenderURL = normalized
	}
	if visited["web-render-key"] {
		if err := render.ValidateKey(webRenderKey); err != nil {
			return config{}, fmt.Errorf("-web-render-key: %w", err)
		}
	}
	if visited["web-render-timeout"] {
		if err := validateWebRenderTimeout(webRenderTimeout); err != nil {
			return config{}, fmt.Errorf("-web-render-timeout: %w", err)
		}
	}
	// An explicit empty -image-generation-url, -image-generation-model, or
	// -image-generation-key clears that lower layer, so only a non-empty URL is
	// parsed here.
	if visited["image-generation-url"] && imageGenerationURL != "" {
		normalized, err := tools.ParseImageGenerationEndpoint(imageGenerationURL)
		if err != nil {
			return config{}, fmt.Errorf("-image-generation-url: %w", err)
		}
		imageGenerationURL = normalized
	}
	if visited["image-generation-timeout"] {
		if err := validateImageGenerationTimeout(imageGenerationTimeout); err != nil {
			return config{}, fmt.Errorf("-image-generation-timeout: %w", err)
		}
	}
	// An explicit empty -model-generation-url, -model-generation-model, or
	// -model-generation-key clears that lower layer, so only a non-empty URL is
	// parsed here.
	if visited["model-generation-url"] && modelGenerationURL != "" {
		normalized, err := tools.ParseModelGenerationEndpoint(modelGenerationURL)
		if err != nil {
			return config{}, fmt.Errorf("-model-generation-url: %w", err)
		}
		modelGenerationURL = normalized
	}
	if visited["model-generation-timeout"] {
		if err := validateModelGenerationTimeout(modelGenerationTimeout); err != nil {
			return config{}, fmt.Errorf("-model-generation-timeout: %w", err)
		}
	}
	var webOriginsFlag []string
	if visited["web-allowed-origins"] {
		parsed, err := parseWebOriginList(webOrigins)
		if err != nil {
			return config{}, fmt.Errorf("-web-allowed-origins: %w", err)
		}
		webOriginsFlag = parsed
	}

	if showVersion {
		return config{ShowVersion: true}, nil
	}

	// Resolve every layered setting. The config file sits below flags and
	// environment; the state directory is resolved first because the implicit
	// config path depends on it, and the file's own keys never move it.
	state, err := resolveStateDir(stateDir, getenv)
	if err != nil {
		return config{}, err
	}

	// Load the config file below flags and environment. An explicit -config or
	// ACODE_CONFIG must exist; the implicit default may be absent. An
	// explicit empty -config disables the file entirely.
	var configPath string
	var configExplicit bool
	switch {
	case visited["config"]:
		configPath, configExplicit = configFile, configFile != ""
	case env.config != "":
		configPath, configExplicit = env.config, true
	default:
		configPath = filepath.Join(state, "config.json")
	}
	file, err := loadFileConfig(configPath, configExplicit)
	if err != nil {
		return config{}, err
	}

	modelName = layered(modelName, visited["model"], env.model, env.model != "", file.Model, "").value()
	modelSet := visited["model"] || env.model != "" || file.Model != nil
	provider := layered(providerNameFlag, visited["provider"], env.provider, env.providerSet,
		file.Provider, providerName).value()
	providerSet := visited["provider"] || env.providerSet || file.Provider != nil
	if err := validateProvider(provider); err != nil {
		return config{}, err
	}
	workspace = layered(workspace, visited["workspace"], env.workspace, env.workspaceSet, file.Workspace, "").value()
	workspaceSet := visited["workspace"] || env.workspaceSet || file.Workspace != nil
	providerBaseURL = layered(providerBaseURL, visited["provider-base-url"], env.baseURL, env.baseURLSet,
		file.ProviderBaseURL, "").value()
	if providerBaseURL != "" {
		if err := validateBaseURL(providerBaseURL); err != nil {
			return config{}, fmt.Errorf("-provider-base-url: %w", err)
		}
	}
	modelsDevURL := layered("", false, env.modelsDevURL, env.modelsDevURL != "", file.ModelsDevURL, "").value()
	providerModelsURL = layered("", false, env.providerModelsURL, env.providerModelsURLSet, file.ProviderModelsURL, "").value()
	providerModelsFile = env.providerModelsFile
	if providerModelsFile != "" && providerModelsURL == "" {
		return config{}, errors.New("ACODE_PROVIDER_MODELS_FILE requires provider_models_url (ACODE_PROVIDER_MODELS_URL)")
	}
	catalogTimeoutLayer := durationLayer(catalogTimeout, visited["catalog-timeout"], env.catalogTimeout, env.catalogTimeoutSet,
		file.CatalogTimeout, model.CatalogRequestTimeout)

	// Terminal catalog actions ignore task, session, and mode flags. They
	// still honor the provider, state directory, catalog URL, and timeouts.
	if listModels || refreshModels {
		catalogTimeout := catalogTimeoutLayer.value()
		if catalogTimeout <= 0 {
			return config{}, fmt.Errorf("catalog timeout must be positive, got %s", catalogTimeout)
		}
		return config{
			Provider:           provider,
			providerSet:        providerSet,
			StateDir:           state,
			Token:              env.token,
			ModelsDevURL:       modelsDevURL,
			ProviderModelsURL:  providerModelsURL,
			ProviderModelsFile: providerModelsFile,
			CatalogTimeout:     catalogTimeout,
			ListModels:         listModels,
			RefreshModels:      refreshModels,
			ConfigPath:         configPath,
		}, nil
	}

	thinkingEffort = layered(thinkingEffort, visited["thinking-effort"], env.thinkingEffort, env.thinkingEffortSet,
		file.ThinkingEffort, "").value()
	thinkingEffortSet := visited["thinking-effort"] || env.thinkingEffortSet || file.ThinkingEffort != nil
	if visited["thinking-effort"] && thinkingEffort == "" {
		return config{}, errors.New("thinking effort must not be empty; use \"default\" to clear")
	}
	if thinkingEffort != "" && thinkingEffort != "default" && !model.ValidReasoningEffort(thinkingEffort) {
		return config{}, fmt.Errorf("invalid thinking effort %q: must match [a-z][a-z0-9_-]* and be at most %d bytes",
			thinkingEffort, model.MaxThinkingEffortBytes)
	}
	if thinkingEffort == "default" {
		thinkingEffort = ""
	}

	maxTurnsLayer := layered(maxTurns, visited["max-turns"], env.maxTurns, env.maxTurnsSet,
		file.MaxTurns, defaultMaxTurns)
	maxTotalTokensLayer := layered(maxTotalTokens, visited["max-total-tokens"], env.maxTotalTokens, env.maxTotalTokensSet,
		file.MaxTotalTokens, defaultMaxTotalTokens)
	maxSubagentsLayer := layered(maxSubagents, visited["max-subagents"], env.maxSubagents, env.maxSubagentsSet,
		file.MaxSubagents, defaultMaxSubagents)
	maxContextLayer := layered(maxContextTokens, visited["max-context-tokens"], env.maxContext, env.maxContextSet,
		file.MaxContextTokens, 0)
	maxOutputLayer := layered(maxOutputTokens, visited["max-output-tokens"], env.maxOutput, env.maxOutputSet,
		file.MaxOutputTokens, 0)
	sessionTimeoutLayer := durationLayer(sessionTimeout, visited["session-timeout"], env.sessionTimeout, env.sessionTimeoutSet,
		file.SessionTimeout, defaultSessionTimeout)
	modelTimeoutLayer := durationLayer(modelTimeout, visited["model-timeout"], env.modelTimeout, env.modelTimeoutSet,
		file.ModelTimeout, defaultModelTimeout)
	httpTimeoutLayer := durationLayer(httpTimeout, visited["http-timeout"], env.httpTimeout, env.httpTimeoutSet,
		file.HTTPTimeout, model.DefaultHTTPTimeout)
	requireUsageLayer := layered(requireUsage, visited["require-usage"], env.requireUsage, env.requireUsageSet,
		file.RequireUsage, false)
	logRequestsLayer := layered(logRequests, visited["log-requests"], env.logRequests, env.logRequestsSet,
		file.LogRequests, false)
	// TUI display preferences have no flag or environment layer: they are
	// operator defaults for the front end and live only in the config file.
	uiRich := true
	if file.UIRich != nil {
		uiRich = *file.UIRich
	}
	uiExpandAll := false
	if file.UIExpandAll != nil {
		uiExpandAll = *file.UIExpandAll
	}
	uiTheme := string(tui.ThemeDefault)
	if file.UITheme != nil {
		theme, themeErr := tui.ParseTheme(*file.UITheme)
		if themeErr != nil {
			return config{}, fmt.Errorf("ui_theme: %w", themeErr)
		}
		uiTheme = string(theme)
	}

	searxngURL = layered(searxngURL, visited["searxng-url"], env.searxngURL, env.searxngURLSet,
		file.SearXNGURL, "").value()
	if searxngURL != "" {
		normalized, parseErr := tools.ParseSearXNGURL(searxngURL)
		if parseErr != nil {
			return config{}, fmt.Errorf("searxng_url: %w", parseErr)
		}
		searxngURL = normalized
	}

	webTimeoutLayer := durationLayer(webTimeout, visited["web-timeout"], env.webTimeout, env.webTimeoutSet,
		file.WebTimeout, tools.WebTimeoutDefault)
	if err := validateWebTimeout(webTimeoutLayer.value()); err != nil {
		return config{}, fmt.Errorf("web_timeout: %w", err)
	}
	webFetchProvider = layered(webFetchProvider, visited["web-fetch-provider"], env.webFetchProvider,
		env.webFetchProviderSet, file.WebFetchProvider, tools.WebFetchProviderBuiltin).value()
	normalizedProvider, providerErr := tools.ParseWebFetchProvider(webFetchProvider)
	if providerErr != nil {
		return config{}, fmt.Errorf("web_fetch_provider: %w", providerErr)
	}
	webFetchProvider = normalizedProvider
	webFetchURL = layered(webFetchURL, visited["web-fetch-url"], env.webFetchURL, env.webFetchURLSet,
		file.WebFetchURL, "").value()
	if webFetchURL != "" {
		normalized, parseErr := tools.ParseWebFetchURL(webFetchURL)
		if parseErr != nil {
			return config{}, fmt.Errorf("web_fetch_url: %w", parseErr)
		}
		webFetchURL = normalized
	}
	webFetchKey = layered(webFetchKey, visited["web-fetch-key"], env.webFetchKey, env.webFetchKeySet,
		file.WebFetchKey, "").value()
	if err := tools.ValidateWebFetchConfig(webFetchProvider, webFetchURL, webFetchKey); err != nil {
		return config{}, fmt.Errorf("web fetch config: %w", err)
	}
	webOriginsLayer := layered(webOriginsFlag, visited["web-allowed-origins"], env.webAllowedOrigins,
		env.webAllowedOriginsSet, file.WebAllowedOrigins, nil)
	webAllowedOrigins, err := validateWebAllowedOrigins(webFetchProvider, webOriginsLayer.value())
	if err != nil {
		return config{}, fmt.Errorf("web_allowed_origins: %w", err)
	}
	webRenderTimeoutLayer := durationLayer(webRenderTimeout, visited["web-render-timeout"], env.webRenderTimeout,
		env.webRenderTimeoutSet, file.WebRenderTimeout, render.DefaultTimeout)
	if err := validateWebRenderTimeout(webRenderTimeoutLayer.value()); err != nil {
		return config{}, fmt.Errorf("web_render_timeout: %w", err)
	}
	webRenderURL = layered(webRenderURL, visited["web-render-url"], env.webRenderURL, env.webRenderURLSet,
		file.WebRenderURL, "").value()
	if webRenderURL != "" {
		normalized, parseErr := render.ValidateEndpointURL(webRenderURL)
		if parseErr != nil {
			return config{}, fmt.Errorf("web_render_url: %w", parseErr)
		}
		webRenderURL = normalized
	}
	webRenderKey = layered(webRenderKey, visited["web-render-key"], env.webRenderKey, env.webRenderKeySet,
		file.WebRenderKey, "").value()
	if err := render.ValidateKey(webRenderKey); err != nil {
		return config{}, fmt.Errorf("web_render_key: %w", err)
	}
	if webRenderKey != "" && webRenderURL == "" {
		return config{}, errors.New("web_render_key requires web_render_url")
	}
	// An endpoint with no origin is allowed rather than fatal: web_allowed_origins
	// is shared with web_fetch, so an operator switching to crawl4ai must clear
	// the list, and a startup error would make that switch take two variables.
	// web_render then denies every target, naming the origin and the key.

	imageGenerationTimeoutLayer := durationLayer(imageGenerationTimeout, visited["image-generation-timeout"],
		env.imageGenerationTimeout, env.imageGenerationTimeoutSet, file.ImageGenerationTimeout, tools.ImageTimeoutDefault)
	if err := validateImageGenerationTimeout(imageGenerationTimeoutLayer.value()); err != nil {
		return config{}, fmt.Errorf("image_generation_timeout: %w", err)
	}
	imageGenerationURL = layered(imageGenerationURL, visited["image-generation-url"], env.imageGenerationURL,
		env.imageGenerationURLSet, file.ImageGenerationURL, "").value()
	if imageGenerationURL != "" {
		normalized, parseErr := tools.ParseImageGenerationEndpoint(imageGenerationURL)
		if parseErr != nil {
			return config{}, fmt.Errorf("image_generation_url: %w", parseErr)
		}
		imageGenerationURL = normalized
	}
	imageGenerationModel = layered(imageGenerationModel, visited["image-generation-model"], env.imageGenerationModel,
		env.imageGenerationModelSet, file.ImageGenerationModel, "").value()
	imageGenerationKey = layered(imageGenerationKey, visited["image-generation-key"], env.imageGenerationKey,
		env.imageGenerationKeySet, file.ImageGenerationKey, "").value()
	// Any configured provider field requires the endpoint and the model. An
	// incomplete or invalid provider is a startup config error, not a per-call
	// unavailable result.
	if imageGenerationURL != "" || imageGenerationModel != "" || imageGenerationKey != "" {
		if err := tools.ValidateImageGenerationConfig(imageGenerationURL, imageGenerationKey, imageGenerationModel); err != nil {
			return config{}, fmt.Errorf("image generation config: %w", err)
		}
	}
	modelGenerationTimeoutLayer := durationLayer(modelGenerationTimeout, visited["model-generation-timeout"],
		env.modelGenerationTimeout, env.modelGenerationTimeoutSet, file.ModelGenerationTimeout, tools.ModelGenerationTimeoutDefault)
	if err := validateModelGenerationTimeout(modelGenerationTimeoutLayer.value()); err != nil {
		return config{}, fmt.Errorf("model_generation_timeout: %w", err)
	}
	modelGenerationURL = layered(modelGenerationURL, visited["model-generation-url"], env.modelGenerationURL,
		env.modelGenerationURLSet, file.ModelGenerationURL, "").value()
	if modelGenerationURL != "" {
		normalized, parseErr := tools.ParseModelGenerationEndpoint(modelGenerationURL)
		if parseErr != nil {
			return config{}, fmt.Errorf("model_generation_url: %w", parseErr)
		}
		modelGenerationURL = normalized
	}
	modelGenerationModel = layered(modelGenerationModel, visited["model-generation-model"], env.modelGenerationModel,
		env.modelGenerationModelSet, file.ModelGenerationModel, "").value()
	modelGenerationKey = layered(modelGenerationKey, visited["model-generation-key"], env.modelGenerationKey,
		env.modelGenerationKeySet, file.ModelGenerationKey, "").value()
	// Any configured provider field requires the endpoint and the model. An
	// incomplete or invalid provider is a startup config error, not a per-call
	// unavailable result.
	if modelGenerationURL != "" || modelGenerationModel != "" || modelGenerationKey != "" {
		if err := tools.ValidateModelGenerationConfig(modelGenerationURL, modelGenerationKey, modelGenerationModel); err != nil {
			return config{}, fmt.Errorf("model generation config: %w", err)
		}
	}

	taskText, taskSource, taskSet, err := resolveTask(task, taskFile)
	if err != nil {
		return config{}, err
	}
	if resumeID != "" && forkID != "" {
		return config{}, errors.New("-resume and -fork are mutually exclusive")
	}
	if resumeID != "" {
		resumeID, err = session.CanonicalID(resumeID)
		if err != nil {
			return config{}, err
		}
	}
	if forkID != "" {
		forkID, err = session.CanonicalID(forkID)
		if err != nil {
			return config{}, err
		}
	}
	if batch && uiJSON {
		return config{}, errors.New("-batch and -ui-json are mutually exclusive")
	}
	mode := ModeTUI
	switch {
	case uiJSON:
		mode = ModeUIJSON
	case batch:
		mode = ModeBatch
	}
	if visited["ui-size"] && !uiJSON {
		return config{}, errors.New("-ui-size is only valid with -ui-json")
	}
	sizeWidth, sizeHeight := defaultUISizeWidth, defaultUISizeHeight
	if uiJSON {
		sizeWidth, sizeHeight, err = parseUISize(uiSize)
		if err != nil {
			return config{}, err
		}
	}

	cfg := config{
		Task:                     taskText,
		TaskSource:               taskSource,
		TaskSet:                  taskSet,
		StateDir:                 state,
		Model:                    modelName,
		Provider:                 provider,
		ProviderBaseURL:          providerBaseURL,
		Token:                    env.token,
		SearXNGURL:               searxngURL,
		WebTimeout:               webTimeoutLayer.value(),
		WebFetchProvider:         webFetchProvider,
		WebFetchURL:              webFetchURL,
		WebFetchKey:              webFetchKey,
		WebAllowedOrigins:        webAllowedOrigins,
		WebAllowedOriginsFlagged: visited["web-allowed-origins"] && len(webAllowedOrigins) > 0,
		WebRenderURL:             webRenderURL,
		WebRenderKey:             webRenderKey,
		WebRenderTimeout:         webRenderTimeoutLayer.value(),
		ImageGenerationURL:       imageGenerationURL,
		ImageGenerationModel:     imageGenerationModel,
		ImageGenerationKey:       imageGenerationKey,
		ImageGenerationTimeout:   imageGenerationTimeoutLayer.value(),
		ModelGenerationURL:       modelGenerationURL,
		ModelGenerationModel:     modelGenerationModel,
		ModelGenerationKey:       modelGenerationKey,
		ModelGenerationTimeout:   modelGenerationTimeoutLayer.value(),
		MaxTurns:                 maxTurnsLayer.value(),
		MaxTotalTokens:           maxTotalTokensLayer.value(),
		MaxSubagents:             maxSubagentsLayer.value(),
		MaxContextTokens:         maxContextLayer.value(),
		MaxOutputTokens:          maxOutputLayer.value(),
		ThinkingEffort:           thinkingEffort,
		ModelsDevURL:             modelsDevURL,
		ProviderModelsURL:        providerModelsURL,
		ProviderModelsFile:       providerModelsFile,
		HTTPTimeout:              httpTimeoutLayer.value(),
		CatalogTimeout:           catalogTimeoutLayer.value(),
		SessionTimeout:           sessionTimeoutLayer.value(),
		ModelTimeout:             modelTimeoutLayer.value(),
		LogRequests:              logRequestsLayer.value(),
		RequireUsage:             requireUsageLayer.value(),
		UIRich:                   uiRich,
		UIExpandAll:              uiExpandAll,
		UITheme:                  uiTheme,
		ResumeID:                 resumeID,
		ForkID:                   forkID,
		Mode:                     mode,
		Batch:                    batch,
		UIJSON:                   uiJSON,
		UISizeWidth:              sizeWidth,
		UISizeHeight:             sizeHeight,
		Stream:                   stream,
		StreamSet:                visited["stream"],
		ConfigPath:               configPath,
		AgentOverrides:           file.agentOverrides(),
		PromptVersion:            agent.PromptVersion,
		ToolsetVersion:           tools.Version,
		modelSet:                 modelSet,
		providerSet:              providerSet,
		workspaceSet:             workspaceSet,
		maxTurnsSet:              maxTurnsLayer.set(),
		maxTotalTokensSet:        maxTotalTokensLayer.set(),
		maxSubagentsSet:          maxSubagentsLayer.set(),
		maxContextSet:            maxContextLayer.set(),
		maxOutputSet:             maxOutputLayer.set(),
		sessionTimeoutSet:        sessionTimeoutLayer.set(),
		modelTimeoutSet:          modelTimeoutLayer.set(),
		httpTimeoutSet:           httpTimeoutLayer.set(),
		catalogTimeoutSet:        catalogTimeoutLayer.set(),
		thinkingEffortSet:        thinkingEffortSet,
		SettingSources:           configSettingSources(visited, env, file),
	}
	if cfg.maxContextSet {
		cfg.maxContextValue = cfg.MaxContextTokens
	}
	if cfg.workspaceSet {
		dir, err := resolveWorkspace(workspace)
		if err != nil {
			return config{}, err
		}
		cfg.Workspace = dir
	}

	if cfg.ResumeID == "" && cfg.ForkID == "" {
		if !cfg.modelSet || cfg.Model == "" {
			return config{}, errors.New("model is required; set -model, ACODE_MODEL, or \"model\" in the config file")
		}
		if cfg.Workspace == "" {
			dir, err := resolveWorkspace(workspace)
			if err != nil {
				return config{}, err
			}
			cfg.Workspace = dir
		}
	}
	if err := validateExplicitValues(&cfg); err != nil {
		return config{}, err
	}
	if cfg.ResumeID == "" && cfg.ForkID == "" {
		if err := validateCumulative(&cfg); err != nil {
			return config{}, err
		}
	}
	if err := validateModeRules(&cfg); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// configSettingSources records which layer supplied each config-file key at
// startup. The config file sits below explicit flags and environment variables,
// so the label lets the settings browser warn that a saved key does not change
// this process while a higher layer is set. Keys with no flag or environment
// layer fall through to "config file" or "default".
func configSettingSources(visited map[string]bool, env envSettings, file fileConfig) map[string]string {
	source := func(flag, envName string, envSet, fileSet bool) string {
		switch {
		case flag != "" && visited[flag]:
			return "flag -" + flag
		case envSet:
			return "environment " + envName
		case fileSet:
			return "config file"
		default:
			return "default"
		}
	}
	return map[string]string{
		"model":                    source("model", "ACODE_MODEL", env.model != "", file.Model != nil),
		"provider":                 source("provider", "ACODE_PROVIDER", env.providerSet, file.Provider != nil),
		"workspace":                source("workspace", "ACODE_WORKSPACE", env.workspaceSet, file.Workspace != nil),
		"provider_base_url":        source("provider-base-url", "ACODE_PROVIDER_BASE_URL", env.baseURLSet, file.ProviderBaseURL != nil),
		"models_dev_url":           source("", "ACODE_MODELS_DEV_URL", env.modelsDevURL != "", file.ModelsDevURL != nil),
		"provider_models_url":      source("", "ACODE_PROVIDER_MODELS_URL", env.providerModelsURLSet, file.ProviderModelsURL != nil),
		"searxng_url":              source("searxng-url", "ACODE_SEARXNG_URL", env.searxngURLSet, file.SearXNGURL != nil),
		"web_timeout":              source("web-timeout", "ACODE_WEB_TIMEOUT", env.webTimeoutSet, file.WebTimeout != nil),
		"web_fetch_provider":       source("web-fetch-provider", "ACODE_WEB_FETCH_PROVIDER", env.webFetchProviderSet, file.WebFetchProvider != nil),
		"web_fetch_url":            source("web-fetch-url", "ACODE_WEB_FETCH_URL", env.webFetchURLSet, file.WebFetchURL != nil),
		"web_fetch_key":            source("web-fetch-key", "ACODE_WEB_FETCH_KEY", env.webFetchKeySet, file.WebFetchKey != nil),
		"web_allowed_origins":      source("web-allowed-origins", "ACODE_WEB_ALLOWED_ORIGINS", env.webAllowedOriginsSet, file.WebAllowedOrigins != nil),
		"web_render_url":           source("web-render-url", "ACODE_WEB_RENDER_URL", env.webRenderURLSet, file.WebRenderURL != nil),
		"web_render_key":           source("web-render-key", "ACODE_WEB_RENDER_KEY", env.webRenderKeySet, file.WebRenderKey != nil),
		"web_render_timeout":       source("web-render-timeout", "ACODE_WEB_RENDER_TIMEOUT", env.webRenderTimeoutSet, file.WebRenderTimeout != nil),
		"image_generation_url":     source("image-generation-url", "ACODE_IMAGE_GENERATION_URL", env.imageGenerationURLSet, file.ImageGenerationURL != nil),
		"image_generation_model":   source("image-generation-model", "ACODE_IMAGE_GENERATION_MODEL", env.imageGenerationModelSet, file.ImageGenerationModel != nil),
		"image_generation_key":     source("image-generation-key", "ACODE_IMAGE_GENERATION_KEY", env.imageGenerationKeySet, file.ImageGenerationKey != nil),
		"image_generation_timeout": source("image-generation-timeout", "ACODE_IMAGE_GENERATION_TIMEOUT", env.imageGenerationTimeoutSet, file.ImageGenerationTimeout != nil),
		"model_generation_url":     source("model-generation-url", "ACODE_MODEL_GENERATION_URL", env.modelGenerationURLSet, file.ModelGenerationURL != nil),
		"model_generation_model":   source("model-generation-model", "ACODE_MODEL_GENERATION_MODEL", env.modelGenerationModelSet, file.ModelGenerationModel != nil),
		"model_generation_key":     source("model-generation-key", "ACODE_MODEL_GENERATION_KEY", env.modelGenerationKeySet, file.ModelGenerationKey != nil),
		"model_generation_timeout": source("model-generation-timeout", "ACODE_MODEL_GENERATION_TIMEOUT", env.modelGenerationTimeoutSet, file.ModelGenerationTimeout != nil),
		"thinking_effort":          source("thinking-effort", "ACODE_THINKING_EFFORT", env.thinkingEffortSet, file.ThinkingEffort != nil),
		"max_turns":                source("max-turns", "ACODE_MAX_TURNS", env.maxTurnsSet, file.MaxTurns != nil),
		"max_total_tokens":         source("max-total-tokens", "ACODE_MAX_TOTAL_TOKENS", env.maxTotalTokensSet, file.MaxTotalTokens != nil),
		"max_subagents":            source("max-subagents", "ACODE_MAX_SUBAGENTS", env.maxSubagentsSet, file.MaxSubagents != nil),
		"max_context_tokens":       source("max-context-tokens", "ACODE_MAX_CONTEXT_TOKENS", env.maxContextSet, file.MaxContextTokens != nil),
		"max_output_tokens":        source("max-output-tokens", "ACODE_MAX_OUTPUT_TOKENS", env.maxOutputSet, file.MaxOutputTokens != nil),
		"session_timeout":          source("session-timeout", "ACODE_SESSION_TIMEOUT", env.sessionTimeoutSet, file.SessionTimeout != nil),
		"model_timeout":            source("model-timeout", "ACODE_MODEL_TIMEOUT", env.modelTimeoutSet, file.ModelTimeout != nil),
		"http_timeout":             source("http-timeout", "ACODE_HTTP_TIMEOUT", env.httpTimeoutSet, file.HTTPTimeout != nil),
		"catalog_timeout":          source("catalog-timeout", "ACODE_CATALOG_TIMEOUT", env.catalogTimeoutSet, file.CatalogTimeout != nil),
		"require_usage":            source("require-usage", "ACODE_REQUIRE_USAGE", env.requireUsageSet, file.RequireUsage != nil),
		"log_requests":             source("log-requests", "ACODE_LOG_REQUESTS", env.logRequestsSet, file.LogRequests != nil),
		"ui_rich":                  source("", "", false, file.UIRich != nil),
		"ui_expand_all":            source("", "", false, file.UIExpandAll != nil),
		"ui_theme":                 source("", "", false, file.UITheme != nil),
		"agent_overrides":          source("", "", false, len(file.AgentOverrides) > 0),
	}
}

// parseUISize parses and bounds the -ui-json initial frame size.
func parseUISize(raw string) (int, int, error) {
	w, h, ok := strings.Cut(raw, "x")
	if !ok {
		return 0, 0, fmt.Errorf("invalid -ui-size %q: want WxH", raw)
	}
	width, err := strconv.Atoi(w)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid -ui-size %q: %w", raw, err)
	}
	height, err := strconv.Atoi(h)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid -ui-size %q: %w", raw, err)
	}
	if width < tui.MinUISizeWidth || width > tui.MaxUISizeWidth ||
		height < tui.MinUISizeHeight || height > tui.MaxUISizeHeight {
		return 0, 0, fmt.Errorf("invalid -ui-size %dx%d: width must be %d-%d and height %d-%d",
			width, height, tui.MinUISizeWidth, tui.MaxUISizeWidth, tui.MinUISizeHeight, tui.MaxUISizeHeight)
	}
	return width, height, nil
}

// validateWebTimeout bounds the web_fetch request timeout.
func validateWebTimeout(value time.Duration) error {
	if value <= 0 {
		return fmt.Errorf("must be positive, got %s", value)
	}
	if value > tools.WebTimeoutMax {
		return fmt.Errorf("must be at most %s, got %s", tools.WebTimeoutMax, value)
	}
	return nil
}

// validateWebRenderTimeout bounds one web_render call.
func validateWebRenderTimeout(value time.Duration) error {
	if value <= 0 {
		return fmt.Errorf("must be positive, got %s", value)
	}
	if value > render.MaxTimeout {
		return fmt.Errorf("must be at most %s, got %s", render.MaxTimeout, value)
	}
	return nil
}

// validateImageGenerationTimeout bounds one generate_image provider request.
func validateImageGenerationTimeout(value time.Duration) error {
	if value <= 0 {
		return fmt.Errorf("must be positive, got %s", value)
	}
	if value > tools.ImageTimeoutMax {
		return fmt.Errorf("must be at most %s, got %s", tools.ImageTimeoutMax, value)
	}
	return nil
}

// validateModelGenerationTimeout bounds one generate_model provider request.
func validateModelGenerationTimeout(value time.Duration) error {
	if value <= 0 {
		return fmt.Errorf("must be positive, got %s", value)
	}
	if value > tools.ModelGenerationTimeoutMax {
		return fmt.Errorf("must be at most %s, got %s", tools.ModelGenerationTimeoutMax, value)
	}
	return nil
}

// endpointHost returns a provider endpoint host for startup visibility. It
// never includes the token or the request path.
func endpointHost(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "endpoint"
	}
	return u.Host
}

// validateModeRules applies the task, stream, and presentation rules for the
// selected mode. It runs again after a TTY check downgrades the default TUI to
// batch.
func validateModeRules(cfg *config) error {
	switch cfg.Mode {
	case ModeBatch:
		if cfg.ResumeID == "" && cfg.ForkID == "" && !cfg.TaskSet {
			return errors.New("one of -task or -task-file is required")
		}
		if cfg.ForkID != "" && !cfg.TaskSet {
			return errors.New("-fork requires a task")
		}
		if cfg.Stream && !cfg.TaskSet && cfg.ResumeID == "" {
			return errors.New("-stream without a task is allowed only with -resume")
		}
	case ModeTUI, ModeUIJSON:
		if cfg.StreamSet && !cfg.Stream {
			return errors.New("-stream=false is not supported in TUI mode; use -batch for one-shot output")
		}
		cfg.Stream = true
	default:
		return errors.New("invalid runtime mode")
	}
	return nil
}

func writeUsage(w io.Writer, fs *flag.FlagSet) {
	_, _ = fmt.Fprintln(w, "usage: acode -model model-id [flags]              # interactive TUI in a terminal")
	_, _ = fmt.Fprintln(w, "       acode -batch (-task text | -task-file path) -model model-id [flags]")
	_, _ = fmt.Fprintln(w, "       acode -batch -resume session-id [options]")
	_, _ = fmt.Fprintln(w, "       acode -ui-json -model model-id [-ui-size WxH] [options]")
	_, _ = fmt.Fprintln(w, "       acode -list-models [-provider opencode-go|unorouter]")
	_, _ = fmt.Fprintln(w, "       acode -refresh-models [-list-models]")
	_, _ = fmt.Fprintln(w)
	fs.VisitAll(func(f *flag.Flag) {
		name, usage := flag.UnquoteUsage(f)
		if name != "" {
			_, _ = fmt.Fprintf(w, "  -%s %s\n", f.Name, name)
		} else {
			_, _ = fmt.Fprintf(w, "  -%s\n", f.Name)
		}
		_, _ = fmt.Fprintf(w, "        %s (default %s)\n", usage, f.DefValue)
	})
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "environment: ACODE_MODEL, ACODE_PROVIDER, ACODE_WORKSPACE,")
	_, _ = fmt.Fprintln(w, "ACODE_STATE_DIR, ACODE_CONFIG, ACODE_PROVIDER_TOKEN,")
	_, _ = fmt.Fprintln(w, "ACODE_MAX_CONTEXT_TOKENS, ACODE_MAX_TURNS, ACODE_MAX_TOTAL_TOKENS,")
	_, _ = fmt.Fprintln(w, "ACODE_MAX_OUTPUT_TOKENS, ACODE_MAX_SUBAGENTS, ACODE_SESSION_TIMEOUT,")
	_, _ = fmt.Fprintln(w, "ACODE_MODEL_TIMEOUT, ACODE_HTTP_TIMEOUT, ACODE_CATALOG_TIMEOUT,")
	_, _ = fmt.Fprintln(w, "ACODE_REQUIRE_USAGE, ACODE_LOG_REQUESTS, ACODE_SEARXNG_URL,")
	_, _ = fmt.Fprintln(w, "ACODE_PROVIDER_BASE_URL, ACODE_PROVIDER_MODELS_URL, ACODE_PROVIDER_MODELS_FILE,")
	_, _ = fmt.Fprintln(w, "ACODE_WEB_TIMEOUT, ACODE_WEB_FETCH_PROVIDER,")
	_, _ = fmt.Fprintln(w, "ACODE_WEB_FETCH_URL, ACODE_WEB_FETCH_KEY, ACODE_WEB_ALLOWED_ORIGINS,")
	_, _ = fmt.Fprintln(w, "ACODE_WEB_RENDER_URL, ACODE_WEB_RENDER_KEY, ACODE_WEB_RENDER_TIMEOUT,")
	_, _ = fmt.Fprintln(w, "ACODE_IMAGE_GENERATION_URL, ACODE_IMAGE_GENERATION_MODEL,")
	_, _ = fmt.Fprintln(w, "ACODE_IMAGE_GENERATION_KEY, ACODE_IMAGE_GENERATION_TIMEOUT,")
	_, _ = fmt.Fprintln(w, "ACODE_MODEL_GENERATION_URL, ACODE_MODEL_GENERATION_MODEL,")
	_, _ = fmt.Fprintln(w, "ACODE_MODEL_GENERATION_KEY, ACODE_MODEL_GENERATION_TIMEOUT,")
	_, _ = fmt.Fprintln(w, "ACODE_MODELS_DEV_URL, ACODE_THINKING_EFFORT")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "precedence: flag > environment > config file > default;")
	_, _ = fmt.Fprintf(w, "the config file is %s (JSON; see docs/configuration.md)\n", configFileHint)
}

// versionRequested reports whether args select -version, including the
// standard flag forms. It lets -version print build information even when the
// environment or the rest of the configuration is unusable.
func versionRequested(args []string) bool {
	skipValue := false
	for _, arg := range args {
		if skipValue {
			skipValue = false
			continue
		}
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			return false
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "" {
			continue
		}
		if name == "h" || name == "help" {
			return false
		}
		if name == "version" {
			if !hasValue {
				return true
			}
			if b, err := strconv.ParseBool(value); err == nil && b {
				return true
			}
			continue
		}
		if !hasValue {
			skipValue = true
		}
	}
	return false
}

func resolveTask(task, taskFile string) (string, string, bool, error) {
	switch {
	case task != "" && taskFile != "":
		return "", "", false, errors.New("exactly one of -task and -task-file may be set")
	case task == "" && taskFile == "":
		return "", "", false, nil
	case taskFile != "":
		data, err := os.ReadFile(taskFile)
		if err != nil {
			return "", "", false, fmt.Errorf("read task file %s: %w", taskFile, err)
		}
		return sanitizeText(string(data)), "-task-file", true, nil
	default:
		return sanitizeText(task), "-task", true, nil
	}
}

// supportedProviders is the allowlisted catalog provider key set. The default
// remains opencode-go to avoid behavior change; unorouter is accepted once the
// aharness catalog source allows its discovered host.
var supportedProviders = []string{providerName, providerUnorouter}

func isSupportedProvider(name string) bool {
	for _, p := range supportedProviders {
		if name == p {
			return true
		}
	}
	return false
}

// validateProvider rejects provider keys outside the supported catalog.
func validateProvider(name string) error {
	if isSupportedProvider(name) {
		return nil
	}
	return fmt.Errorf("unsupported provider %q; supported providers: %s", name, strings.Join(supportedProviders, ", "))
}

func resolveWorkspace(raw string) (string, error) {
	if raw == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve workspace: %w", err)
		}
		raw = cwd
	}
	dir, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve workspace %s: %w", raw, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("workspace %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace %s is not a directory", dir)
	}
	return filepath.Clean(dir), nil
}

func resolveStateDir(raw string, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw != "" {
		dir, err := filepath.Abs(raw)
		if err != nil {
			return "", fmt.Errorf("resolve state directory %s: %w", raw, err)
		}
		return filepath.Clean(dir), nil
	}
	home := getenv("HOME")
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
	}
	if home == "" {
		return "", errors.New("resolve home directory: empty path")
	}
	return filepath.Join(home, ".acode"), nil
}

// validateBaseURL rejects a provider base URL the CLI accepts. It is
// deliberately stricter than model.ValidateBaseURL: userinfo could carry a
// credential the log would then expose, and a query would be lost when the
// dialect path is appended.
func validateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid provider base URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("invalid provider base URL %q: scheme must be http or https", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("invalid provider base URL %q: missing host", raw)
	}
	if u.User != nil {
		return fmt.Errorf("invalid provider base URL %q: userinfo is not allowed", raw)
	}
	if u.RawQuery != "" || u.ForceQuery {
		return fmt.Errorf("invalid provider base URL %q: query is not allowed", raw)
	}
	if u.Fragment != "" {
		return fmt.Errorf("invalid provider base URL %q: fragment is not allowed", raw)
	}
	return nil
}

// validateExplicitValues rejects explicitly set values that are invalid even
// before session inheritance. Run budgets accept zero (unlimited) and reject
// negative values.
func validateExplicitValues(cfg *config) error {
	if cfg.maxTurnsSet && cfg.MaxTurns < 0 {
		return fmt.Errorf("max turns must not be negative, got %d", cfg.MaxTurns)
	}
	if cfg.maxTotalTokensSet && cfg.MaxTotalTokens < 0 {
		return fmt.Errorf("max total tokens must not be negative, got %d", cfg.MaxTotalTokens)
	}
	if cfg.maxSubagentsSet && cfg.MaxSubagents < 0 {
		return fmt.Errorf("max subagents must not be negative, got %d", cfg.MaxSubagents)
	}
	if cfg.maxContextSet && cfg.MaxContextTokens <= 0 {
		return fmt.Errorf("max context tokens must be positive, got %d", cfg.MaxContextTokens)
	}
	if cfg.maxOutputSet && cfg.MaxOutputTokens < 0 {
		return fmt.Errorf("max output tokens must not be negative, got %d", cfg.MaxOutputTokens)
	}
	if cfg.sessionTimeoutSet && cfg.SessionTimeout < 0 {
		return fmt.Errorf("session timeout must not be negative, got %s", cfg.SessionTimeout)
	}
	if cfg.modelTimeoutSet && cfg.ModelTimeout < 0 {
		return fmt.Errorf("model timeout must not be negative, got %s", cfg.ModelTimeout)
	}
	// The HTTP client timeout is always in effect, so it must be positive
	// whichever layer supplied it.
	if cfg.HTTPTimeout <= 0 {
		return fmt.Errorf("HTTP timeout must be positive, got %s", cfg.HTTPTimeout)
	}
	if cfg.CatalogTimeout <= 0 {
		return fmt.Errorf("catalog timeout must be positive, got %s", cfg.CatalogTimeout)
	}
	return nil
}

// validateCumulative rejects negative cumulative run budgets. Zero is the
// documented unlimited/sentinel value.
func validateCumulative(cfg *config) error {
	if cfg.MaxTurns < 0 {
		return fmt.Errorf("max turns must not be negative, got %d", cfg.MaxTurns)
	}
	if cfg.MaxTotalTokens < 0 {
		return fmt.Errorf("max total tokens must not be negative, got %d", cfg.MaxTotalTokens)
	}
	if cfg.MaxSubagents < 0 {
		return fmt.Errorf("max subagents must not be negative, got %d", cfg.MaxSubagents)
	}
	if cfg.SessionTimeout < 0 {
		return fmt.Errorf("session timeout must not be negative, got %s", cfg.SessionTimeout)
	}
	if cfg.ModelTimeout < 0 {
		return fmt.Errorf("model timeout must not be negative, got %s", cfg.ModelTimeout)
	}
	return nil
}

// validateEffective checks the resolved per-call and cumulative limits and
// recomputes the derived projection limits. The output budget may be zero,
// meaning the request omits the field and the provider/model ceiling applies.
func validateEffective(cfg *config) error {
	if err := validateCumulative(cfg); err != nil {
		return err
	}
	if cfg.MaxContextTokens <= 0 {
		return fmt.Errorf("max context tokens must be positive, got %d", cfg.MaxContextTokens)
	}
	if cfg.MaxOutputTokens < 0 {
		return fmt.Errorf("max output tokens must not be negative, got %d", cfg.MaxOutputTokens)
	}
	// A catalog input ceiling can exceed an explicitly clamped window; the
	// effective cap is the smaller of the two.
	inputLimit := min(cfg.InputLimit, cfg.MaxContextTokens)
	limits, err := agent.NewLimits(cfg.MaxContextTokens, cfg.MaxOutputTokens, inputLimit)
	if err != nil {
		return fmt.Errorf("max input tokens must be positive: %w (context %d)", err, cfg.MaxContextTokens)
	}
	cfg.Limits = limits
	return nil
}

// validateSessionRules enforces task rules and any explicit run budget after
// the session state is known. Recorded budgets are historical and do not
// participate; zero means unlimited.
func validateSessionRules(cfg *config, state agent.State) error {
	if cfg.Mode == ModeBatch {
		if cfg.ResumeID != "" {
			if state.LastRunEnded && state.LastRunStatus == agent.StopCompleted && !cfg.TaskSet {
				return errors.New("-resume requires a task because the last run completed")
			}
		}
		if cfg.ForkID != "" && !cfg.TaskSet {
			return errors.New("-fork requires a task")
		}
	}
	if cfg.MaxTurns > 0 && state.Turns >= cfg.MaxTurns {
		return fmt.Errorf("session is at its turn limit (%d >= %d); raise -max-turns", state.Turns, cfg.MaxTurns)
	}
	if used := state.TotalUsage().Total(); cfg.MaxTotalTokens > 0 && used >= cfg.MaxTotalTokens {
		return fmt.Errorf("session is at its token limit (%d >= %d); raise -max-total-tokens", used, cfg.MaxTotalTokens)
	}
	return nil
}

// sanitizeText replaces invalid UTF-8 so task text can be encoded in the
// session log.
func sanitizeText(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}
