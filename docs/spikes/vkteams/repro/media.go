// ai-generated: vkteams spike repro - change-media-settings probe. The live
// engine saw the VK_TEAMS SFU reject the command the VK profile sends; this
// probe replays the frame field-by-field against a real conversation and
// walks a battery of payload/order variants, printing each server verdict.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// mediaSettings variants. "engine" is byte-equal to what
// internal/engine/vkcalls sends after the producer offer; the rest narrow
// down which field the VK_TEAMS backend refuses.
var mediaVariants = map[string]map[string]any{
	"engine": {
		"isAudioEnabled": false, "isVideoEnabled": false,
		"isScreenSharingEnabled": false, "isFastScreenSharingEnabled": false,
		"isAudioSharingEnabled": false, "isAnimojiEnabled": true,
	},
	"no-animoji": {
		"isAudioEnabled": false, "isVideoEnabled": false,
		"isScreenSharingEnabled": false, "isFastScreenSharingEnabled": false,
		"isAudioSharingEnabled": false,
	},
	"animoji-false": {
		"isAudioEnabled": false, "isVideoEnabled": false,
		"isScreenSharingEnabled": false, "isFastScreenSharingEnabled": false,
		"isAudioSharingEnabled": false, "isAnimojiEnabled": false,
	},
	"audio-video": {
		"isAudioEnabled": false, "isVideoEnabled": false,
	},
	"empty": {},
}

// cmdMedia joins a conversation and fires the change-media-settings battery.
// -mint makes a throwaway self-created conversation first, so a probe never
// touches the room a real link belongs to.
func cmdMedia(args []string) error {
	fs := flag.NewFlagSet("media", flag.ContinueOnError)
	link := fs.String("link", "", "join link hash or url (empty with -mint)")
	mint := fs.Bool("mint", false, "mint a fresh self-created conversation and probe that")
	name := fs.String("name", "olcrtc-media-"+randHex(4), "guest display name")
	order := fs.String("order", "after-allocate", "after-allocate | after-connection")
	variants := fs.String("variants", "engine,no-animoji,animoji-false,audio-video,empty", "comma list")
	observe := fs.Int("observe", 10, "seconds to keep listening after the battery")
	frames := fs.String("frames", "", "append WS frames as JSONL to this file")
	noLinkInfo := fs.Bool("nolinkinfo", false, "skip step 4 callLinkInfo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	skipLinkInfo = *noLinkInfo
	if *mint {
		// The scope value is unvalidated at auth time (spike 12.1 A1), so the
		// creator authenticates with a bogus one and skips the link check.
		skipLinkInfo = true
		probe, err := mintConversation(*name+"-creator", "zzz-mint-"+randHex(4))
		if err != nil {
			return err
		}
		*link = probe
		fmt.Println("minted a throwaway conversation")
	}
	if *link == "" {
		return fmt.Errorf("-link or -mint is required")
	}
	c, err := chain(*link, *name)
	if err != nil {
		return fmt.Errorf("chain: %w", err)
	}
	fmt.Printf("joined sn=%s conv=%s topology probe starts\n", c.GuestSn, c.ConvID)

	m, err := dialMedia(c.WSEndpoint, *frames)
	if err != nil {
		return err
	}
	defer m.close()

	connection, err := m.awaitNotification("connection", 30*time.Second)
	if err != nil {
		return fmt.Errorf("connection: %w", err)
	}
	topology := "?"
	if conv, ok := connection["conversation"].(map[string]any); ok {
		topology, _ = conv["topology"].(string)
	}
	fmt.Printf("connection notification: topology=%s\n", topology)

	if *order == "after-allocate" {
		if reply, err := m.command("allocate-consumer", map[string]any{"capabilities": referenceCaps()}, 20*time.Second); err != nil {
			fmt.Printf("allocate-consumer: REJECTED %s\n", reply)
		} else {
			fmt.Printf("allocate-consumer: accepted\n")
		}
	}

	for _, v := range strings.Split(*variants, ",") {
		settings, ok := mediaVariants[v]
		if !ok {
			return fmt.Errorf("unknown variant %q", v)
		}
		payload := map[string]any{"mediaSettings": settings}
		reply, err := m.command("change-media-settings", payload, 15*time.Second)
		verdict := "accepted"
		if err != nil {
			verdict = "REJECTED"
		}
		fmt.Printf("change-media-settings[%s]: %s\n  reply: %s\n", v, verdict, reply)
	}

	if *observe > 0 {
		fmt.Printf("listening %ds for pushed frames\n", *observe)
		time.Sleep(time.Duration(*observe) * time.Second)
	}
	m.hangup()
	return nil
}

// mintConversation runs the chain under a bogus scope and
// vchat.startConversation with createJoinLink, returning the new link's hash.
func mintConversation(creatorName, scope string) (string, error) {
	c, err := authChain(scope, creatorName)
	if err != nil {
		return "", fmt.Errorf("creator chain: %w", err)
	}
	m, err := fbCall(c, "vchat.startConversation", map[string]any{
		"conversationId": uuid4(), "isVideo": false, "protocolVersion": 6, "createJoinLink": true,
	}, true)
	if err != nil {
		return "", err
	}
	link := asString(m, "join_link")
	if link == "" {
		return "", fmt.Errorf("startConversation: no join_link: %s", truncate(m))
	}
	return extractHash(link), nil
}

// referenceCaps is the engine's allocate-consumer feature report.
func referenceCaps() map[string]any {
	return map[string]any{
		"estimatedPerformanceIndex": 0, "audioMix": true, "consumerUpdate": true,
		"producerNotificationDataChannelVersion": 8, "producerCommandDataChannelVersion": 3,
		"consumerScreenDataChannelVersion": 1, "producerScreenDataChannelVersion": 1,
		"asrDataChannelVersion": 1, "animojiDataChannelVersion": 2, "animojiBackendRender": true,
		"onDemandTracks": true, "unifiedPlan": true, "singleSession": true, "videoTracksCount": 36,
		"red": true, "audioShare": true, "fastScreenShare": true, "videoSuspend": false,
		"simulcast": true, "simulcastNativeOrder": true, "consumerFastScreenShare": false,
		"consumerFastScreenShareQualityOnDemand": false, "transparentAudio": false,
	}
}

// mediaConn is one probe socket: a single reader correlating responses by
// sequence, everything else logged or queued as notifications.
type mediaConn struct {
	conn *websocket.Conn
	sink *frameSink

	notifications chan map[string]any

	mu      sync.Mutex
	seq     int64
	replies map[int64]chan string
}

func dialMedia(endpoint, framesFile string) (*mediaConn, error) {
	dialer := websocket.Dialer{HandshakeTimeout: wsHandshakeTimeout}
	conn, resp, err := dialer.Dial(wsURL(endpoint), nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("ws dial: %w (http %d)", err, resp.StatusCode)
		}
		return nil, fmt.Errorf("ws dial: %w", err)
	}
	m := &mediaConn{
		conn: conn, sink: newFrameSink(framesFile), replies: map[int64]chan string{},
		notifications: make(chan map[string]any, 64),
	}
	go m.reader()
	return m, nil
}

// reader is the socket's only reader: answers bare pings, delivers every
// response frame to its waiter, queues notifications.
func (m *mediaConn) reader() {
	for {
		_ = m.conn.SetReadDeadline(time.Now().Add(120 * time.Second))
		mt, data, err := m.conn.ReadMessage()
		if err != nil {
			m.sink.log("err", "read: "+err.Error())
			m.failAll()
			close(m.notifications)
			return
		}
		if mt != websocket.TextMessage {
			continue
		}
		text := string(data)
		m.sink.log("in", text)
		if text == "ping" {
			m.sink.log("out", "pong")
			_ = m.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			_ = m.conn.WriteMessage(websocket.TextMessage, []byte("pong"))
			continue
		}
		var frame map[string]any
		if json.Unmarshal(data, &frame) != nil {
			continue
		}
		if seq, _ := frame["sequence"].(float64); seq != 0 {
			m.mu.Lock()
			ch, ok := m.replies[int64(seq)]
			m.mu.Unlock()
			if ok {
				select {
				case ch <- text:
				default:
				}
				continue
			}
		}
		select {
		case m.notifications <- frame:
		default:
		}
	}
}

// command sends one command frame and waits for its response or error frame.
func (m *mediaConn) command(name string, payload any, wait time.Duration) (string, error) {
	m.mu.Lock()
	m.seq++
	seq := m.seq
	ch := make(chan string, 1)
	m.replies[seq] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.replies, seq)
		m.mu.Unlock()
	}()
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	// The SDK's frame order: command, sequence, then the payload's fields.
	msg := fmt.Sprintf(`{"command":%q,"sequence":%d,%s`, name, seq, strings.TrimPrefix(string(body), "{"))
	m.sink.log("out", msg)
	_ = m.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := m.conn.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		return "", err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case reply := <-ch:
		var frame map[string]any
		_ = json.Unmarshal([]byte(reply), &frame)
		if t, _ := frame["type"].(string); t == "error" {
			return reply, fmt.Errorf("error frame")
		}
		return reply, nil
	case <-timer.C:
		return "", fmt.Errorf("timeout")
	}
}

// awaitNotification waits for one named notification frame from the
// reader's queue.
func (m *mediaConn) awaitNotification(name string, wait time.Duration) (map[string]any, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-m.notifications:
			if !ok {
				return nil, fmt.Errorf("socket gone waiting for %s", name)
			}
			if n, _ := frame["notification"].(string); n == name && frame["type"] == "notification" {
				return frame, nil
			}
		case <-timer.C:
			return nil, fmt.Errorf("no %s notification in %s", name, wait)
		}
	}
}

func (m *mediaConn) hangup() {
	m.mu.Lock()
	m.seq++
	seq := m.seq
	m.mu.Unlock()
	msg := fmt.Sprintf(`{"command":"hangup","sequence":%d,"reason":"HUNGUP"}`, seq)
	m.sink.log("out", msg)
	_ = m.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_ = m.conn.WriteMessage(websocket.TextMessage, []byte(msg))
	time.Sleep(2 * time.Second)
}

func (m *mediaConn) failAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ch := range m.replies {
		select {
		case ch <- `{"type":"error","error":"socket gone"}`:
		default:
		}
	}
}

func (m *mediaConn) close() {
	_ = m.conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"), time.Now().Add(time.Second))
	_ = m.conn.Close()
	m.sink.close()
}
