package vkcalls

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"

	"github.com/openlibrecommunity/olcrtc/internal/engine"
)

// A VK_TEAMS session whose link every state it can read calls up while
// nothing moves must say so and rejoin (the stall of 2026-12-18: the SFU
// re-offered an ICE restart every 20 s for eight minutes, /stats read up and
// no client could pair).
//
// ai-generated: the whole file.

// fixtureUfrag is the ICE username fragment of every section of the fixture
// offer; a restart offer replaces it.
const fixtureUfrag = "QcK1avCrgDjn21p"

// restartOffer is the fixture offer as an ICE restart number n: new ICE
// credentials and a new origin version, everything else the same.
func restartOffer(n int) string {
	offer := strings.ReplaceAll(pionOffer(), "a=ice-ufrag:"+fixtureUfrag, fmt.Sprintf("a=ice-ufrag:Restart%08d", n))
	offer = strings.ReplaceAll(offer, "a=ice-pwd:GZU7Kw3Sq1YSJxrABCtRTGhms",
		fmt.Sprintf("a=ice-pwd:RestartPassword%010d", n))
	return strings.Replace(offer, "o=- 1790552099500 1790552100511",
		fmt.Sprintf("o=- 1790552099500 %d", 1790552100511+n), 1)
}

// fakeClock is a clock the test moves by hand.
type fakeClock struct{ at time.Time }

func (c *fakeClock) now() time.Time             { return c.at }
func (c *fakeClock) advance(step time.Duration) { c.at = c.at.Add(step) }

func newTestWatch(clock *fakeClock) *stallWatch {
	watch := newStallWatch()
	watch.now = clock.now
	watch.seed(pionOffer())
	return watch
}

func TestTheThirdICERestartInAMinuteIsALoop(t *testing.T) {
	clock := &fakeClock{at: time.Unix(1_800_000_000, 0)}
	watch := newTestWatch(clock)
	// The SFU's measured cadence: a restart offer every 20 s.
	for n := 1; n <= 2; n++ {
		clock.advance(20 * time.Second)
		if reason, stalled := watch.offer(restartOffer(n)); stalled {
			t.Fatalf("restart %d was called a loop (%s); the path still has its chance", n, reason)
		}
	}
	clock.advance(20 * time.Second)
	reason, stalled := watch.offer(restartOffer(3))
	if !stalled || reason != reasonICERestartLoop {
		t.Fatalf("the third restart in 40 s: stalled=%v reason=%q, want %q", stalled, reason, reasonICERestartLoop)
	}
}

func TestRestartsFarApartAreNoLoop(t *testing.T) {
	clock := &fakeClock{at: time.Unix(1_800_000_000, 0)}
	watch := newTestWatch(clock)
	for n := 1; n <= 6; n++ {
		clock.advance(40 * time.Second)
		if reason, stalled := watch.offer(restartOffer(n)); stalled {
			t.Fatalf("restarts 40 s apart were called a loop at %d (%s)", n, reason)
		}
	}
}

func TestARenegotiationWithTheSameICEIsNoRestart(t *testing.T) {
	clock := &fakeClock{at: time.Unix(1_800_000_000, 0)}
	watch := newTestWatch(clock)
	// A participant joining is a new offer on the same ICE session.
	for range 10 {
		clock.advance(time.Second)
		if reason, stalled := watch.offer(offerWithPeer(t, false)); stalled {
			t.Fatalf("an offer that keeps the ICE credentials was counted as a restart (%s)", reason)
		}
	}
}

func TestSixUnansweredReportsAreSilence(t *testing.T) {
	watch := newStallWatch()
	watch.replied()
	if _, stalled := watch.tick(); stalled {
		t.Fatal("a tick after a reply was called silent")
	}
	for n := 1; n < stallSilentTicks; n++ {
		if reason, stalled := watch.tick(); stalled {
			t.Fatalf("%d unanswered reports were called a stall (%s)", n, reason)
		}
	}
	reason, stalled := watch.tick()
	if !stalled || reason != reasonSFUSilent {
		t.Fatalf("%d unanswered reports: stalled=%v reason=%q, want %q", stallSilentTicks, stalled, reason, reasonSFUSilent)
	}
}

func TestAReplyStartsTheSilenceOver(t *testing.T) {
	watch := newStallWatch()
	watch.replied()
	watch.tick()
	for range 3 * stallSilentTicks {
		for n := 1; n < stallSilentTicks; n++ {
			if reason, stalled := watch.tick(); stalled {
				t.Fatalf("silence outlived a reply (%s)", reason)
			}
		}
		watch.replied()
		watch.tick()
	}
}

func TestASessionTheSFUNeverAnsweredIsNotJudgedSilent(t *testing.T) {
	watch := newStallWatch()
	for range 10 * stallSilentTicks {
		if reason, stalled := watch.tick(); stalled {
			t.Fatalf("a session with no reply yet was called silent (%s)", reason)
		}
	}
}

func TestANilWatchJudgesNothing(t *testing.T) {
	var watch *stallWatch
	watch.seed(pionOffer())
	watch.replied()
	if _, stalled := watch.offer(restartOffer(1)); stalled {
		t.Fatal("a session without a watch judged an offer")
	}
	if _, stalled := watch.tick(); stalled {
		t.Fatal("a session without a watch judged a tick")
	}
}

// restartingSFU is a signaling peer that answers every command and keeps
// sending ICE restart offers, as the SFU did through the stall.
type restartingSFU struct {
	fsfu    *fakeSFU
	server  *httptest.Server
	ready   chan struct{}
	mu      sync.Mutex
	accepts int
}

func newRestartingSFU(t *testing.T) *restartingSFU {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	peer := &restartingSFU{fsfu: &fakeSFU{}, ready: make(chan struct{})}
	var once sync.Once
	peer.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		peer.fsfu.conn = conn
		peer.fsfu.onCommand = peer.noteCommand
		once.Do(func() { close(peer.ready) })
		peer.fsfu.serve()
	}))
	t.Cleanup(peer.server.Close)
	return peer
}

func (p *restartingSFU) noteCommand(command string) {
	if command != "accept-producer" {
		return
	}
	p.mu.Lock()
	p.accepts++
	p.mu.Unlock()
}

func (p *restartingSFU) accepted() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepts
}

// reoffer sends ICE restart offer n as a producer-updated notification.
func (p *restartingSFU) reoffer(n int) {
	p.fsfu.write(map[string]any{
		"type": "notification", "notification": noteProducer,
		"sessionId": fmt.Sprintf("restart-%d", n), "description": restartOffer(n),
	})
}

// waitAccepted waits until the session has answered n offers.
func (p *restartingSFU) waitAccepted(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for p.accepted() < n {
		if time.Now().After(deadline) {
			t.Fatalf("the session answered %d restart offers, want %d", p.accepted(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// joinedSession is a session of profile p that has joined the fake SFU: its
// generation holds a peer connection negotiated on the fixture offer, and
// run owns it from here.
func joinedSession(t *testing.T, p clientProfile, peer *restartingSFU) (*Session, *generation) {
	t.Helper()
	created, err := newSession(p, engine.Config{URL: "wss://signaling.invalid/ws"})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := created.(*Session)
	if !ok {
		t.Fatalf("newSession returned %T", created)
	}
	t.Cleanup(func() { _ = s.Close() })
	track, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "video", "proofkit")
	if err != nil {
		t.Fatal(err)
	}
	if addErr := s.AddVideoTrack(track); addErr != nil {
		t.Fatal(addErr)
	}
	signal, err := dialSignaling(context.Background(), "ws"+peer.server.URL[4:]+"?token=t&userId=42", p, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-peer.ready
	gen := s.newGeneration(signal)
	gen.sessionID = "joined"
	memo := &viewMemo{}
	pc, _, _ := negotiateFixture(t, pionOffer(), memo)
	// A joined session gathered long ago; Pion refuses an ICE restart while
	// it still gathers.
	select {
	case <-webrtc.GatheringCompletePromise(pc):
	case <-time.After(10 * time.Second):
		t.Fatal("the fixture's ICE gathering never completed")
	}
	gen.pc, gen.view = pc, memo
	gen.watch.seed(pionOffer())
	s.mu.Lock()
	s.gen = gen
	s.mu.Unlock()
	t.Cleanup(gen.teardown)
	return s, gen
}

// TestAnICERestartLoopTakesTheLinkDownAndRejoins drives a VK_TEAMS session's
// own loop with a peer that keeps re-offering ICE restarts: the first two
// are answered, the third is the loop, which the session reports as a lost
// link before it asks for the rejoin.
func TestAnICERestartLoopTakesTheLinkDownAndRejoins(t *testing.T) {
	peer := newRestartingSFU(t)
	s, gen := joinedSession(t, vkTeamsProfile, peer)
	lost := make(chan string, 4)
	s.SetLinkLostHandler(func(reason string) { lost <- reason })
	go s.run(gen, notification{})

	for n := 1; n <= 2; n++ {
		peer.reoffer(n)
		peer.waitAccepted(t, n)
	}
	select {
	case reason := <-lost:
		t.Fatalf("the link was reported lost (%s) before the loop was proven", reason)
	default:
	}
	peer.reoffer(3)
	select {
	case reason := <-lost:
		if reason != reasonICERestartLoop {
			t.Fatalf("the link was reported lost as %q, want %q", reason, reasonICERestartLoop)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a third ICE restart in a row did not take the link down")
	}
	if got := peer.accepted(); got != 2 {
		t.Fatalf("the session answered %d restart offers, want the loop's third left unanswered", got)
	}
	if got := s.Request(false, false); got != engine.ReconnectCoalesced {
		t.Fatalf("no rejoin was asked for: a fresh request was %v", got)
	}
	// More restart offers from the same broken attempt report nothing new.
	peer.reoffer(4)
	select {
	case reason := <-lost:
		t.Fatalf("one stalled attempt was reported lost twice (%s)", reason)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestTheVKProfileKeepsAnsweringRestarts pins VK Calls' own behaviour: the
// same offers are answered one by one, nothing is reported and no rejoin is
// asked for.
func TestTheVKProfileKeepsAnsweringRestarts(t *testing.T) {
	peer := newRestartingSFU(t)
	s, gen := joinedSession(t, vkProfile, peer)
	lost := make(chan string, 4)
	s.SetLinkLostHandler(func(reason string) { lost <- reason })
	go s.run(gen, notification{})

	for n := 1; n <= 5; n++ {
		peer.reoffer(n)
		peer.waitAccepted(t, n)
	}
	select {
	case reason := <-lost:
		t.Fatalf("a VK Calls session reported its link lost (%s)", reason)
	case <-time.After(300 * time.Millisecond):
	}
	if got := s.Request(false, false); got != engine.ReconnectQueued {
		t.Fatalf("a VK Calls session asked for a rejoin on restart offers: a fresh request was %v", got)
	}
}

// TestALostLinkIsReportedOnlyByTheTeamsProfile covers the engine's other
// lost-link paths, the peer connection failing and the signaling socket
// closing: VK_TEAMS reports them before the rejoin, VK does not.
func TestALostLinkIsReportedOnlyByTheTeamsProfile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile clientProfile
		reports bool
	}{
		{"vkteams", vkTeamsProfile, true},
		{"vk", vkProfile, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := newRestartingSFU(t)
			s, gen := joinedSession(t, tc.profile, peer)
			lost := make(chan string, 4)
			s.SetLinkLostHandler(func(reason string) { lost <- reason })
			done := make(chan struct{})
			go func() {
				s.run(gen, notification{})
				close(done)
			}()
			gen.signal.shutdown()
			<-done
			select {
			case reason := <-lost:
				if !tc.reports {
					t.Fatalf("a VK Calls session reported its link lost (%s)", reason)
				}
				if reason != reasonSignalingClosed {
					t.Fatalf("the closed socket was reported as %q, want %q", reason, reasonSignalingClosed)
				}
			default:
				if tc.reports {
					t.Fatal("a VK Teams session lost its socket without reporting the link lost")
				}
			}
			if got := s.Request(false, false); got != engine.ReconnectCoalesced {
				t.Fatalf("the closed socket asked for no rejoin: a fresh request was %v", got)
			}
		})
	}
}

// TestATeamsSocketTakenForDeadHangsUpFirst is the frozen client of the live
// run (2026-12-18): the socket outlived the freeze, its read deadline ended
// it, and the old guest stayed in the room until VK's own timeout, 116 s
// later. A VK_TEAMS socket ended by its silence sends the hangup before it
// closes, so the rejoin leaves no ghost; a VK socket closes as before.
func TestATeamsSocketTakenForDeadHangsUpFirst(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile clientProfile
		hangup  bool
	}{
		{"vkteams", vkTeamsProfile, true},
		{"vk", vkProfile, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
			heard := make(chan string, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				// Open, silent, reading: the peer of a socket that outlived a freeze.
				fsfu := &fakeSFU{conn: conn, onCommand: func(command string) { heard <- command }}
				fsfu.serve()
			}))
			defer server.Close()

			client, err := dialSignalingWithin(context.Background(), "ws"+server.URL[4:]+"?token=t&userId=42",
				tc.profile, nil, 300*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-client.Closed():
			case <-time.After(5 * time.Second):
				t.Fatal("a silent signaling socket was not closed")
			}
			select {
			case command := <-heard:
				if !tc.hangup || command != "hangup" {
					t.Fatalf("the silent socket sent %q before it closed; hangup wanted: %v", command, tc.hangup)
				}
			case <-time.After(500 * time.Millisecond):
				if tc.hangup {
					t.Fatal("a VK Teams socket taken for dead closed without a hangup")
				}
			}
		})
	}
}
