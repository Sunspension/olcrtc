package vkcalls

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The VK_TEAMS stall: a link that every state the session can read calls up
// while nothing moves. Seen live on 2026-12-18: the SFU re-offered an ICE
// restart every 20 s for eight minutes, each one went checking -> connected,
// the producer command channel stopped answering the perf-stat reports, the
// peer connection never failed, /stats read up, and no client could pair.
// The watch below judges one generation; a verdict is a lost link, which the
// session reports up and rejoins as a new guest, as on any other lost link.
//
// ai-generated: the whole file.

const (
	// stallRestarts ICE restarts within stallWindow are a loop. The SFU
	// re-offers every 20 s while the path does not take, so the third
	// restart lands about 40 s into the loop: past the ~30 s a restart
	// needs to bring traffic back (measured 25.6-29.5 s), so the path has
	// had its chance, and one rejoin's ~30 s sooner than any later count.
	// A healthy session saw one ICE restart in 47 minutes.
	stallRestarts = 3
	stallWindow   = 60 * time.Second

	// stallSilentTicks perf-stat reports in a row without a single reply on
	// the producer command channel are a silent SFU: 6 x perfStatInterval =
	// 30 s. The SFU answers each report (measured: 562 replies in 47
	// minutes, never more than 5 s apart, alone in the room or with ten
	// clients), so six missed ones are no lull - the signaling socket's own
	// rule for VK's pings (signalingSilence). Ticks are counted, not wall
	// time, so a process that was frozen is judged on what it sees after it
	// runs again.
	stallSilentTicks = 6

	reasonICERestartLoop  = "ice_restart_loop"
	reasonSFUSilent       = "sfu_silent"
	reasonSignalingClosed = "signaling_closed"
	reasonPeerFailed      = "peer_connection_failed"
	reasonRenegotiation   = "renegotiation_failed"
)

// stallWatch judges one generation. A nil watch judges nothing: the VK
// profile has none, so VK Calls keeps its behaviour.
type stallWatch struct {
	now func() time.Time

	mu        sync.Mutex
	ufrag     string
	restarted []time.Time

	replies atomic.Uint64
	seen    uint64
	armed   bool
	silent  int
}

func newStallWatch() *stallWatch {
	return &stallWatch{now: time.Now}
}

// seed records the ICE credentials the generation connected with.
func (w *stallWatch) seed(offer string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ufrag = iceUfrag(offer)
}

// offer judges a renegotiation offer. New ICE credentials are a restart; the
// stallRestarts-th within stallWindow is a loop.
func (w *stallWatch) offer(sdp string) (string, bool) {
	if w == nil {
		return "", false
	}
	ufrag := iceUfrag(sdp)
	w.mu.Lock()
	defer w.mu.Unlock()
	if ufrag == "" || ufrag == w.ufrag {
		return "", false
	}
	w.ufrag = ufrag
	now := w.now()
	kept := w.restarted[:0]
	for _, at := range w.restarted {
		if now.Sub(at) < stallWindow {
			kept = append(kept, at)
		}
	}
	kept = append(kept, now)
	w.restarted = kept
	if len(kept) >= stallRestarts {
		return reasonICERestartLoop, true
	}
	return "", false
}

// replied counts a message on the producer command channel.
func (w *stallWatch) replied() {
	if w == nil {
		return
	}
	w.replies.Add(1)
}

// tick judges the interval since the last report: called once per perf-stat
// report sent. Silence counts only once the SFU has answered this
// generation at all.
func (w *stallWatch) tick() (string, bool) {
	if w == nil {
		return "", false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if count := w.replies.Load(); count != w.seen {
		w.seen = count
		w.armed = true
		w.silent = 0
		return "", false
	}
	if !w.armed {
		return "", false
	}
	w.silent++
	if w.silent >= stallSilentTicks {
		return reasonSFUSilent, true
	}
	return "", false
}

// iceUfrag is the first ICE username fragment of an SDP: the session's,
// since every section of a bundled offer carries the same one.
func iceUfrag(sdp string) string {
	const key = "a=ice-ufrag:"
	at := strings.Index(sdp, key)
	if at < 0 {
		return ""
	}
	rest := sdp[at+len(key):]
	if end := strings.IndexAny(rest, "\r\n"); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}
