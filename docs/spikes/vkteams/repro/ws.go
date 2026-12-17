// ai-generated: vkteams spike repro - WS observation loop (ping/pong, frame log, actions).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// wsHandshakeTimeout mirrors the engine's dial timeout (internal/engine/vkcalls).
const wsHandshakeTimeout = 15 * time.Second

// writeTimeout bounds every WS write so a stalled peer cannot block the loop.
const writeTimeout = 10 * time.Second

type wsOpts struct {
	name       string
	observe    time.Duration
	action     string // hangup | abrupt | close
	framesFile string
	rawURL     string // prebuilt WS URL (dial subcommand); skips wsURL()
	extraQuery string // appended to the endpoint query (dial probes)
}

type frameRow struct {
	T    string `json:"t"`
	Dir  string `json:"dir"`
	Text string `json:"text"`
}

type frameSink struct {
	f *os.File
}

func newFrameSink(path string) *frameSink {
	s := &frameSink{}
	if path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, "warn: frames file not writable:", err)
		} else {
			s.f = f
		}
	}
	return s
}

func (s *frameSink) log(dir, text string) {
	if s.f != nil {
		b, _ := json.Marshal(frameRow{T: time.Now().UTC().Format(time.RFC3339Nano), Dir: dir, Text: text})
		if _, err := s.f.Write(append(b, '\n')); err != nil {
			fmt.Fprintln(os.Stderr, "warn: frames write failed:", err)
		}
	}
	preview := text
	if len(preview) > truncLimit {
		preview = preview[:truncLimit] + "..."
	}
	fmt.Printf("[ws %s] %s\n", dir, preview)
}

func (s *frameSink) close() {
	if s.f != nil {
		s.f.Close()
	}
}

// observeWS connects, answers server pings, logs frames, then acts per opts.action.
func observeWS(endpoint string, o wsOpts) error {
	dialer := websocket.Dialer{HandshakeTimeout: wsHandshakeTimeout}
	url := endpoint
	if o.rawURL != "" {
		url = o.rawURL
	} else {
		url = wsURL(endpoint)
	}
	if o.extraQuery != "" {
		sep := "?"
		if strings.Contains(url, "?") {
			sep = "&"
		}
		url = url + sep + o.extraQuery
	}
	conn, resp, err := dialer.Dial(url, nil)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("ws dial: %w (http %d)", err, resp.StatusCode)
		}
		return fmt.Errorf("ws dial: %w", err)
	}
	defer conn.Close()
	sink := newFrameSink(o.framesFile)
	defer sink.close()

	sink.log("in", "<connected>")
	deadline := time.Now().Add(o.observe)
	var seq int64

	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		mt, data, rerr := conn.ReadMessage()
		if rerr != nil {
			var closeErr *websocket.CloseError
			if errors.As(rerr, &closeErr) {
				sink.log("err", fmt.Sprintf("close frame code=%d text=%q", closeErr.Code, closeErr.Text))
				break
			}
			sink.log("err", fmt.Sprintf("read error: %v (%T)", rerr, rerr))
			break
		}
		if mt != websocket.TextMessage {
			continue
		}
		text := string(data)
		sink.log("in", text)
		if text == "ping" {
			sink.log("out", "pong")
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if werr := conn.WriteMessage(websocket.TextMessage, []byte("pong")); werr != nil {
				sink.log("err", "pong write: "+werr.Error())
			}
			continue
		}
		if strings.HasPrefix(text, "{") {
			summarizeFrame(text)
		}
	}

	switch o.action {
	case "hangup":
		seq++
		msg := fmt.Sprintf(`{"command":"hangup","sequence":%d,"reason":"HUNGUP"}`, seq)
		sink.log("out", msg)
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if werr := conn.WriteMessage(websocket.TextMessage, []byte(msg)); werr != nil {
			// A failed hangup turns a graceful leave into a TIMEOUT reap ~120 s later.
			sink.log("err", "hangup write: "+werr.Error())
		}
		time.Sleep(2 * time.Second)
	case "abrupt":
		sink.log("out", "<abrupt process exit, no close frame>")
		os.Exit(1)
	}
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"), time.Now().Add(time.Second))
	return nil
}

// summarizeFrame prints a compact view of JSON signaling frames.
func summarizeFrame(text string) {
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return
	}
	kind := "?"
	if t, ok := m["type"].(string); ok {
		kind = "type=" + t
	} else if c, ok := m["command"].(string); ok {
		kind = "cmd=" + c
	} else if r, ok := m["response"].(string); ok {
		kind = "resp=" + r
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	fmt.Printf("[frame] %s keys=%v\n", kind, keys)
}
