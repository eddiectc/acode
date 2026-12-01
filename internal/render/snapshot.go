package render

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/eddiectc/aharness/tools"
)

// lineBuilder accumulates snapshot text one line at a time.
type lineBuilder struct {
	strings.Builder
}

// add appends one line.
func (b *lineBuilder) add(line string) {
	b.WriteString(line)
	b.WriteByte('\n')
}

// measuredDocument is the result of the fixed measurement script. The document
// URL is not part of it: the tool reads the location itself, so the value it
// reports and checks is the one it read, not a second copy the page controls.
type measuredDocument struct {
	Title    string          `json:"title"`
	Ready    string          `json:"ready"`
	Viewport measuredSize    `json:"viewport"`
	Document measuredSize    `json:"document"`
	Groups   []measuredGroup `json:"groups"`
	Errors   []measuredError `json:"errors"`
}

// measuredSize is one width/height pair.
type measuredSize struct {
	Width  float64 `json:"w"`
	Height float64 `json:"h"`
}

// measuredGroup is one selector's matches.
type measuredGroup struct {
	Selector string         `json:"selector"`
	Count    int            `json:"count"`
	Items    []measuredItem `json:"items"`
}

// measuredItem is one element match.
type measuredItem struct {
	Label   string            `json:"label"`
	Rect    measuredRect      `json:"rect"`
	Visible bool              `json:"visible"`
	Styles  map[string]string `json:"styles"`
	Text    string            `json:"text"`
}

// measuredRect is a viewport rect.
type measuredRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"w"`
	Height float64 `json:"h"`
}

// measuredError is one selector that the document rejected.
type measuredError struct {
	Index    int    `json:"index"`
	Selector string `json:"selector"`
	Message  string `json:"message"`
}

// snapshot measures the loaded document and formats it as text.
func (t *Tool) snapshot(ctx context.Context, client *cdpClient, prepared preparedArgs, finalURL string, popup popupReport) (tools.Result, error) {
	measured, err := measure(ctx, client, prepared)
	if err != nil {
		return tools.Result{}, err
	}
	if len(measured.Errors) > 0 {
		first := measured.Errors[0]
		return tools.Result{}, invalidArgs("selectors[%d] %q is invalid: %s", first.Index, first.Selector, sanitizeInline(first.Message))
	}

	var builder lineBuilder
	builder.add("url: " + truncateBytes(sanitizeInline(finalURL), maxURLBytes))
	builder.add("title: " + truncateBytes(sanitizeInline(measured.Title), maxElementTextBytes))
	builder.add("ready: " + truncateBytes(sanitizeInline(measured.Ready), maxReadyBytes))
	_, _ = fmt.Fprintf(&builder, "viewport: %dx%d\n", round(measured.Viewport.Width), round(measured.Viewport.Height))
	_, _ = fmt.Fprintf(&builder, "document: %dx%d\n", round(measured.Document.Width), round(measured.Document.Height))
	if line := popupLine(popup); line != "" {
		builder.add(line)
	}
	styles := styleSet(prepared.styles)
	for _, group := range measured.Groups {
		formatGroup(&builder, group, styles)
	}
	if prepared.ax {
		nodes, err := client.accessibilityTree(ctx)
		if err != nil {
			return tools.Result{}, err
		}
		formatAccessibility(&builder, nodes)
	}

	text := sanitizeMultiline(builder.String())
	truncated := false
	if len(text) > MaxSnapshotBytes {
		// The marker is part of the result, so the cut reserves room for it and
		// for the newline that separates it from the last kept line.
		marker := fmt.Sprintf("[truncated: snapshot exceeded %d bytes]\n", MaxSnapshotBytes)
		cut := truncateAtLine(text, MaxSnapshotBytes-len(marker)-1)
		if !strings.HasSuffix(cut, "\n") {
			cut += "\n"
		}
		text = cut + marker
		truncated = true
	}
	return tools.Result{
		OK:        true,
		Code:      tools.CodeOK,
		Output:    text,
		Truncated: truncated,
		Details:   resultDetails(finalURL, popup, "snapshot"),
	}, nil
}

// measure runs the fixed measurement script over the current document.
func measure(ctx context.Context, client *cdpClient, prepared preparedArgs) (measuredDocument, error) {
	cfg := map[string]any{
		"selectors": prepared.selectors,
		"styles":    styleSet(prepared.styles),
		"per":       maxMatchesPerSelector,
		"total":     maxMatchesTotal,
		"text":      maxElementTextBytes,
		"label":     maxLabelBytes,
		"style":     maxStyleValueBytes,
	}
	expression := `/*web_render:measure*/(()=>{const cfg=` + jsData(cfg) + `;
const out={title:document.title,ready:document.readyState,
 viewport:{w:window.innerWidth,h:window.innerHeight},
 document:{w:document.documentElement.scrollWidth,h:document.documentElement.scrollHeight},
 groups:[],errors:[]};
let remaining=cfg.total;
for(let i=0;i<cfg.selectors.length;i++){
 const selector=cfg.selectors[i];
 let nodes;
 try{nodes=document.querySelectorAll(selector);}catch(e){out.errors.push({index:i,selector:selector,message:String((e&&e.message)||e)});continue;}
 const group={selector:selector,count:nodes.length,items:[]};
 const shown=Math.max(0,Math.min(nodes.length,cfg.per,remaining));
 remaining-=shown;
 for(let j=0;j<shown;j++){
  const el=nodes[j];
  const rect=el.getBoundingClientRect();
  const cs=getComputedStyle(el);
  const styles={};
  for(const name of cfg.styles){const value=cs.getPropertyValue(name);if(value)styles[name]=value.slice(0,cfg.style);}
  const tag=el.tagName?el.tagName.toLowerCase():"";
  let label=tag;
  if(el.id)label+="#"+el.id;
  if(el.classList){for(const cls of el.classList)label+="."+cls;}
  let text="";
  if(!/^(input|textarea|select|option)$/.test(tag)){
   const source=el.getClientRects().length>0?el.innerText:el.textContent;
   text=(source||"").replace(/\s+/g," ").trim().slice(0,cfg.text);
  }
  group.items.push({label:label.slice(0,cfg.label),
   rect:{x:rect.x,y:rect.y,w:rect.width,h:rect.height},
   visible:rect.width>0&&rect.height>0&&rect.bottom>0&&rect.right>0&&rect.top<window.innerHeight&&rect.left<window.innerWidth,
   styles:styles,text:text});
 }
 out.groups.push(group);
}
return JSON.stringify(out);})()`
	encoded, err := client.evalString(ctx, expression)
	if err != nil {
		return measuredDocument{}, err
	}
	var measured measuredDocument
	if err := decodeEngineJSON([]byte(encoded), &measured); err != nil {
		return measuredDocument{}, fmt.Errorf("decode snapshot measurements: %w", err)
	}
	return measured, nil
}

// formatGroup writes one selector's matches.
func formatGroup(builder *lineBuilder, group measuredGroup, styles []string) {
	selector := truncateBytes(sanitizeInline(group.Selector), maxSelectorLen)
	if group.Count == 0 {
		builder.add(fmt.Sprintf("selector %q: 0 matches", selector))
		return
	}
	shown := len(group.Items)
	if shown == group.Count {
		builder.add(fmt.Sprintf("selector %q: %d matches", selector, group.Count))
	} else {
		builder.add(fmt.Sprintf("selector %q: %d matches (showing %d)", selector, group.Count, shown))
	}
	for index, item := range group.Items {
		var line strings.Builder
		label := truncateBytes(sanitizeInline(item.Label), maxLabelBytes)
		_, _ = fmt.Fprintf(&line, "  [%d] %s  rect=%.0f,%.0f %.0fx%.0f visible=%s", index, label,
			item.Rect.X, item.Rect.Y, item.Rect.Width, item.Rect.Height, yesNo(item.Visible))
		for _, name := range styles {
			value, ok := item.Styles[name]
			if !ok || value == "" {
				continue
			}
			_, _ = fmt.Fprintf(&line, "  %s=%s", name, truncateBytes(sanitizeInline(value), maxStyleValueBytes))
		}
		if text := truncateBytes(sanitizeInline(item.Text), maxElementTextBytes); text != "" {
			_, _ = fmt.Fprintf(&line, "  text=%q", text)
		}
		builder.add(line.String())
	}
}

// formatAccessibility writes the tree indented from its root.
func formatAccessibility(builder *lineBuilder, nodes []axNode) {
	byID := make(map[string]*axNode, len(nodes))
	children := make(map[string][]string, len(nodes))
	child := make(map[string]bool, len(nodes))
	for index := range nodes {
		node := &nodes[index]
		if node.NodeID == "" {
			continue
		}
		byID[node.NodeID] = node
		children[node.NodeID] = node.ChildIDs
		for _, id := range node.ChildIDs {
			child[id] = true
		}
	}
	roots := make([]string, 0, 1)
	for index := range nodes {
		node := &nodes[index]
		if node.NodeID == "" || child[node.NodeID] {
			continue
		}
		if axText(node.Role) == "RootWebArea" {
			roots = append([]string{node.NodeID}, roots...)
		} else {
			roots = append(roots, node.NodeID)
		}
	}
	if len(roots) == 0 {
		builder.add("accessibility: (empty)")
		return
	}
	builder.add("accessibility:")

	written := 0
	truncatedBy := ""
	visited := make(map[string]bool, len(nodes))
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if truncatedBy != "" || depth > maxAXDepth {
			return
		}
		// The depth guard bounds the printed indent only, so the walk itself is
		// bounded by visited nodes; a chain of skipped wrappers reaches neither.
		if len(visited) >= maxAXVisited {
			truncatedBy = fmt.Sprintf("accessibility tree exceeds %d visited nodes", maxAXVisited)
			return
		}
		node := byID[id]
		if node == nil || visited[id] {
			return
		}
		visited[id] = true
		nextDepth := depth
		if !axSkipped(node) {
			if written >= maxAXNodes {
				truncatedBy = fmt.Sprintf("accessibility tree exceeds %d named nodes", maxAXNodes)
				return
			}
			builder.add(formatAXNode(node, depth))
			written++
			nextDepth = depth + 1
		}
		for _, next := range children[id] {
			walk(next, nextDepth)
		}
	}
	for _, root := range roots {
		walk(root, 0)
	}
	if written == 0 {
		builder.add("accessibility: (no named nodes)")
	}
	if truncatedBy != "" {
		builder.add("[truncated: " + truncatedBy + "]")
	}
}

// axSkipped reports nodes that add no information beyond their children.
func axSkipped(node *axNode) bool {
	if node.Ignored {
		return true
	}
	switch axText(node.Role) {
	case "", "generic", "none", "StaticText", "InlineTextBox", "LineBreak", "presentation":
		return true
	default:
		return false
	}
}

// formatAXNode writes one accessibility line.
func formatAXNode(node *axNode, depth int) string {
	var line strings.Builder
	line.WriteString(strings.Repeat("  ", depth))
	line.WriteString(truncateBytes(sanitizeInline(axText(node.Role)), maxAXNameBytes))
	if name := axText(node.Name); name != "" {
		_, _ = fmt.Fprintf(&line, " name=%q", truncateBytes(sanitizeInline(name), maxAXNameBytes))
	}
	properties := map[string]string{}
	for _, property := range node.Properties {
		properties[property.Name] = axText(property.Value)
	}
	for _, name := range []string{"level", "checked", "disabled", "expanded", "selected", "pressed", "required", "readonly", "focused"} {
		value, ok := properties[name]
		if !ok || value == "" || value == "false" {
			continue
		}
		_, _ = fmt.Fprintf(&line, " %s=%s", name, truncateBytes(sanitizeInline(value), maxAXPropertyBytes))
	}
	return line.String()
}

// axText renders one accessibility value as text.
func axText(value axValue) string {
	switch typed := value.Value.(type) {
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		return ""
	}
}

// yesNo renders one boolean for text output.
func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// round converts a CSS pixel measurement to a whole pixel.
func round(value float64) int {
	if value < 0 {
		return 0
	}
	return int(value + 0.5)
}

// sanitizeMultiline keeps line structure while removing invalid UTF-8 and
// control characters that would corrupt a terminal or the transcript.
func sanitizeMultiline(text string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
			builder.WriteRune(r)
		case unicode.IsControl(r):
			builder.WriteByte(' ')
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

// truncateAtLine cuts text at the last newline before limit.
func truncateAtLine(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := truncateBytes(text, limit)
	if index := strings.LastIndexByte(cut, '\n'); index >= 0 {
		return cut[:index+1]
	}
	return cut
}
