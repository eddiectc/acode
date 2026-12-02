package render

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"image"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eddiectc/aharness/tools"
)

// realSidecarEnv names a running CDP sidecar. The test is skipped otherwise:
// CI carries no browser, and the fake-CDP tests are the ones that must always
// run.
const realSidecarEnv = "ACODE_RENDER_SMOKE_URL"

const smokePage = `<!doctype html><html><head><title>Smoke</title><style>
body{margin:8px;font-family:monospace;background:#fff;color:#000}
@media (prefers-color-scheme: dark){body{background:#111;color:#eee}}
.card{display:flex;padding:12px;margin:6px;border:2px solid #333;width:300px;height:40px;background:#eee}
#spacer{height:1200px}
</style></head><body>
<h1 id="title">Smoke page</h1>
<div class="card" id="a">one</div>
<div class="card" id="b">two</div>
<input id="q" type="text">
<button id="set" onclick="document.getElementById('out').textContent=document.getElementById('q').value">set</button>
<div id="out">idle</div>
<a id="next" href="/next">next</a>
<div id="spacer"></div>
<div class="card" id="low">low</div>
</body></html>`

// smokeNormalizer stands in for the registry image path.
func smokeNormalizer(label string, src []byte) (tools.Image, error) {
	cfg, _, err := image.DecodeConfig(strings.NewReader(string(src)))
	if err != nil {
		return tools.Image{}, err
	}
	sum := sha256.Sum256(src)
	return tools.Image{
		MediaType: "image/png",
		Data:      src,
		Width:     cfg.Width,
		Height:    cfg.Height,
		SHA256:    hex.EncodeToString(sum[:]),
	}, nil
}

func smokeTool(t *testing.T, endpoint, origin string) *Tool {
	t.Helper()
	tool, err := New(Config{
		URL:            endpoint,
		Timeout:        30 * time.Second,
		AllowedOrigins: []string{origin},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tool.SetImageNormalizer(smokeNormalizer)
	return tool
}

func smokeRun(t *testing.T, tool *Tool, args string) tools.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return tool.Run(ctx, tools.Call{}, jsontext.Value(args))
}

func TestRealSidecarSnapshot(t *testing.T) {
	endpoint := os.Getenv(realSidecarEnv)
	if endpoint == "" {
		t.Skipf("%s is not set; a running CDP sidecar is required", realSidecarEnv)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/next":
			_, _ = fmt.Fprint(w, `<html><head><title>Next</title></head><body><h1>Next page</h1></body></html>`)
		default:
			_, _ = fmt.Fprint(w, smokePage)
		}
	}))
	t.Cleanup(server.Close)
	tool := smokeTool(t, endpoint, server.URL)

	result := smokeRun(t, tool, fmt.Sprintf(`{
		"intent":"measure the card",
		"url":%q,
		"viewport":{"width":800,"height":600},
		"selectors":[".card","#title"],
		"styles":["padding-top","margin-top","font-size","display"],
		"ax":true
	}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("snapshot failed: code=%s error=%s", result.Code, result.Error)
	}
	t.Logf("snapshot:\n%s", result.Output)
	for _, want := range []string{
		"url: " + server.URL + "/",
		"title: Smoke",
		"viewport: 800x600",
		`selector ".card": 3 matches`,
		"padding-top=12px",
		"rect=",
		`heading name="Smoke page" level=1`,
		`button name="set"`,
	} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("snapshot missing %q", want)
		}
	}
}

func TestRealSidecarActionsAndScreenshot(t *testing.T) {
	endpoint := os.Getenv(realSidecarEnv)
	if endpoint == "" {
		t.Skipf("%s is not set; a running CDP sidecar is required", realSidecarEnv)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/next":
			_, _ = fmt.Fprint(w, `<html><head><title>Next</title></head><body><h1>Next page</h1></body></html>`)
		default:
			_, _ = fmt.Fprint(w, smokePage)
		}
	}))
	t.Cleanup(server.Close)
	tool := smokeTool(t, endpoint, server.URL)

	result := smokeRun(t, tool, fmt.Sprintf(`{
		"intent":"fill and submit",
		"url":%q,
		"actions":[
			{"type":"type","selector":"#q","text":"hello"},
			{"type":"click","selector":"#set"}
		],
		"selectors":["#out"]
	}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("actions failed: code=%s error=%s", result.Code, result.Error)
	}
	t.Logf("actions:\n%s", result.Output)
	if !strings.Contains(result.Output, `text="hello"`) {
		t.Errorf("typed text did not reach #out:\n%s", result.Output)
	}

	result = smokeRun(t, tool, fmt.Sprintf(`{
		"intent":"follow the link",
		"url":%q,
		"actions":[{"type":"click","selector":"#next"}]
	}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("navigation failed: code=%s error=%s", result.Code, result.Error)
	}
	t.Logf("navigation:\n%s", result.Output)
	if !strings.Contains(result.Output, "url: "+server.URL+"/next") || !strings.Contains(result.Output, "title: Next") {
		t.Errorf("click did not wait for the new document:\n%s", result.Output)
	}

	result = smokeRun(t, tool, fmt.Sprintf(`{"intent":"capture","url":%q,"mode":"screenshot"}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("screenshot failed: code=%s error=%s", result.Code, result.Error)
	}
	if len(result.Images) != 1 || result.Images[0].Width != 1440 || result.Images[0].Height != 900 {
		t.Fatalf("screenshot image = %+v", result.Images)
	}
	t.Logf("screenshot caption:\n%s", result.Output)

	result = smokeRun(t, tool, fmt.Sprintf(`{"intent":"clip","url":%q,"mode":"screenshot","clip":"#a"}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("clip screenshot failed: code=%s error=%s", result.Code, result.Error)
	}
	t.Logf("clip caption:\n%s", result.Output)
	if len(result.Images) != 1 || result.Images[0].Width != 328 {
		t.Fatalf("clip image = %+v", result.Images)
	}

	result = smokeRun(t, tool, fmt.Sprintf(`{"intent":"dark","url":%q,"media":{"scheme":"dark"},"selectors":["body"],"styles":["background-color"]}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("media failed: code=%s error=%s", result.Code, result.Error)
	}
	t.Logf("dark:\n%s", result.Output)
	if !strings.Contains(result.Output, "background-color=rgb(17, 17, 17)") {
		t.Errorf("dark scheme did not apply:\n%s", result.Output)
	}

	result = smokeRun(t, tool, fmt.Sprintf(`{"intent":"full","url":%q,"mode":"screenshot","viewport":{"width":800,"height":600},"full_page":true}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("full-page screenshot failed: code=%s error=%s", result.Code, result.Error)
	}
	if len(result.Images) != 1 || result.Images[0].Width != 800 || result.Images[0].Height != 1567 {
		t.Fatalf("full-page image = %+v", result.Images)
	}

	result = smokeRun(t, tool, fmt.Sprintf(`{"intent":"low clip","url":%q,"mode":"screenshot","clip":"#low"}`, server.URL+"/"))
	if !result.OK {
		t.Fatalf("below-fold clip failed: code=%s error=%s", result.Code, result.Error)
	}
	if len(result.Images) != 1 || result.Images[0].Width != 328 || result.Images[0].Height != 68 {
		t.Fatalf("below-fold clip image = %+v", result.Images)
	}
}
