// Package render implements the web_render host tool: a small CDP client and
// the measurement, navigation, and capture logic behind one recorded tool
// schema.
//
// The sidecar browser is operator-provisioned and speaks CDP over WebSocket,
// so nothing here launches a browser or depends on one being installed. The
// client implements the RFC 6455 client subset CDP needs — text frames,
// fragmentation, ping/pong, and close — rather than taking a WebSocket
// dependency for a protocol the standard library does not cover.
//
// Fetched content is untrusted. No model-supplied JavaScript runs: every
// measurement script is fixed here and model input reaches it only as
// JSON-encoded data. The tool also refuses targets outside the operator's
// origin allowlist, including a URL reached by clicking a link.
package render
