package vkteams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/openlibrecommunity/olcrtc/internal/auth"
)

// The gateway's own answers, as the spike captured them (ids kept, every
// token replaced by an obvious fake). The tests below answer with these and
// nothing invented.
const (
	testHash    = "b1e7a9c2d3f4_Ab01"
	testLink    = "https://calls.myteam.mail.ru/join/" + testHash
	testSN      = "e28620abdc9be8@guest"
	testIDToken = "vcIDTOKEN000000000000"
	testAimSID  = "001.vcAIMSID0000000000:" + testSN
	testOKToken = "$uumkvcOKTOKEN00000000"
	testSessKey = "vcSESSIONKEY00000000"
	testJoin    = "vcJOINTOKEN0000000000"
	testConvID  = "3a6d6c49-21af-48b1-9adc-ab738d7573ca"
	testWS      = "wss://videowebrtc.okcdn.ru/ws2?externalUserId=e28620abdc9be8%40guest" +
		"&conversationId=" + testConvID + "&token=" + testJoin + "&peerId=5195402978432644"

	replyGuest = `{"status":{"code":20000},"results":{"sn":"` + testSN + `","token":"` + testIDToken + `"}}`
	replyStart = `{"response":{"data":{"aimsid":"` + testAimSID + `","fetchBaseURL":"https://u.myteam.vmailru.net/api/v150/bos/aim/fetchEvents"}}}`
	replyOK    = `{"status":{"code":20000},"results":{"token":"` + testOKToken + `","apiServer":"https://calls.okcdn.ru"}}`
	replyInfo  = `{"status":{"code":20000},"results":{"id":"` + testConvID + `","creatorId":"8e2a491038ab8b@guest","type":"group","numericId":"347576682966","conferencePin":"9241"}}`
	replyLogin = `{"uid":"1125900330765962","session_key":"` + testSessKey + `","api_server":"https://calls.okcdn.ru/","external_user_id":"` + testSN + `"}`
	replyJoin  = `{"token":"` + testJoin + `","endpoint":"` + testWS + `","wt_endpoint":"https://videowebrtc.okcdn.ru:23456/wt",` +
		`"turn_server":{"urls":["turn:91.231.135.144:19302","turn:95.163.34.156:19302"],"username":"1750000000:1125900330765962","credential":"vcTURNCREDS="},` +
		`"stun_server":{"urls":["stun:91.231.135.144:19302"]},"client_type":"VK_TEAMS","device_idx":0,` +
		`"id":"` + testConvID + `","p2p_forbidden":false}`
	replyNoName = `{"status":{"code":40000,"reason":"name required"}}`
	replyGone   = `{"status":{"code":40300,"reason":"Method forbidden"}}`
	replyDenied = `{"status":{"code":40003,"reason":"no access"}}`
)

// gateway is the service behind one test server: both hosts of the chain
// (the rapi frontend and fb.do) answer on it. calls records what was asked,
// in order; raws keeps every request body by path, which the startSession
// encoding test reads raw.
type gateway struct {
	t     *testing.T
	mu    sync.Mutex
	calls []string
	raws  map[string]string
	// apiFn overrides the answer of an api path: status and body.
	apiFn func(path string, body []byte) (int, string)
	// fbFn overrides the answer of an fb.do method: status and body.
	fbFn func(method string, form url.Values) (int, string)
}

func newGateway(t *testing.T) (*gateway, *httptest.Server) {
	t.Helper()
	g := &gateway{t: t, raws: map[string]string{}}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	return g, srv
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body))) // ParseForm reads it again
	g.mu.Lock()
	g.calls = append(g.calls, r.Method+" "+r.URL.Path)
	g.raws[r.URL.Path] = string(body)
	apiFn, fbFn := g.apiFn, g.fbFn
	g.mu.Unlock()

	switch {
	case strings.HasPrefix(r.URL.Path, "/api/v150/"):
		path := strings.TrimPrefix(r.URL.Path, "/api/v150/")
		if apiFn != nil {
			code, reply := apiFn(path, body)
			writeReply(w, code, reply)
			return
		}
		code, reply := g.apiAnswer(path, body)
		writeReply(w, code, reply)
	case r.URL.Path == "/fb.do":
		if err := r.ParseForm(); err != nil {
			g.t.Errorf("fb.do form: %v", err)
		}
		method := r.Form.Get("method")
		if fbFn != nil {
			code, reply := fbFn(method, r.Form)
			writeReply(w, code, reply)
			return
		}
		code, reply := http.StatusOK, g.fbAnswer(method, r.Form)
		writeReply(w, code, reply)
	default:
		g.t.Errorf("the provider asked for %s %s, which the web client never does", r.Method, r.URL.Path)
		http.Error(w, "not acceptable", http.StatusNotAcceptable)
	}
}

// apiAnswer is the measured api contract. The gateway enforces what the
// service enforces: a guest body without a name or scopes is a 40000.
func (g *gateway) apiAnswer(path string, body []byte) (int, string) {
	switch path {
	case stageGuest:
		var req struct {
			ReqID  string `json:"reqId"` //nolint:tagliatelle // the service's camelCase wire name
			Params struct {
				Name   string   `json:"name"`
				Scopes []string `json:"scopes"`
			} `json:"params"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			g.t.Errorf("auth/guest body: %v", err)
		}
		if req.ReqID == "" || req.Params.Name == "" || len(req.Params.Scopes) == 0 {
			return http.StatusOK, replyNoName
		}
		return http.StatusOK, replyGuest
	case stageStart:
		return http.StatusOK, replyStart
	case stageCallToken:
		return http.StatusOK, replyOK
	case stageLinkInfo:
		return http.StatusOK, replyInfo
	}
	g.t.Errorf("the provider asked the api for %s, which the web client never does", path)
	return http.StatusNotAcceptable, `{"status":{"code":40000}}`
}

// fbAnswer is the measured fb.do contract.
func (g *gateway) fbAnswer(method string, form url.Values) string {
	switch method {
	case stageLogin:
		if form.Get("application_key") != fbAppKey || form.Get("session_data") == "" {
			g.t.Errorf("anonymLogin form = %v", form)
		}
		return replyLogin
	case stageJoin:
		for _, k := range []string{"joinLink", "isVideo", "protocolVersion", "capabilities", "anonymToken", "session_key"} {
			if form.Get(k) == "" {
				g.t.Errorf("join form lacks %s: %v", k, form)
			}
		}
		return replyJoin
	}
	g.t.Errorf("the provider asked fb.do for %s, which the web client never does", method)
	return `{"error":"unknown method"}`
}

func writeReply(w http.ResponseWriter, code int, reply string) {
	w.WriteHeader(code)
	_, _ = io.WriteString(w, reply)
}

func (g *gateway) log() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.calls...)
}

func (g *gateway) raw(path string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.raws[path]
}

func issue(t *testing.T, srv *httptest.Server, link, name string) (auth.Credentials, error) {
	t.Helper()
	return Provider{APIBase: srv.URL, FBBase: srv.URL}.Issue(
		context.Background(), auth.Config{RoomURL: link, Name: name})
}

func TestParseRoom(t *testing.T) {
	for _, tc := range []struct {
		link      string
		hash, can string
		ok        bool
	}{
		{testLink, testHash, testLink, true},
		{"  " + testLink + "\n", testHash, testLink, true},
		{"https://myteam.mail.ru/webim/vkcalls.html?saas=1&call_id=" + testHash, testHash, testLink, true},
		{"https://myteam.mail.ru/webim/vkcalls.html?call_id=" + testHash, testHash, testLink, true},
		{testHash, testHash, testLink, true},
		{"", "", "", false},
		{"not a url", "", "", false},
		{"short", "", "", false},
		{"calls.myteam.mail.ru/join/" + testHash, "", "", false}, // no scheme
		{"http://calls.myteam.mail.ru/join/" + testHash, "", "", false},
		{"https://evil.example/join/" + testHash, "", "", false},
		{"https://user@calls.myteam.mail.ru/join/" + testHash, "", "", false},
		{"https://calls.myteam.mail.ru:8443/join/" + testHash, "", "", false},
		{"https://calls.myteam.mail.ru/join/" + testHash + "/extra", "", "", false},
		{"https://calls.myteam.mail.ru/join/" + testHash + "?x=1", "", "", false},
		{"https://calls.myteam.mail.ru/other/" + testHash, "", "", false},
		{"https://myteam.mail.ru/webim/other.html?call_id=" + testHash, "", "", false},
		{"https://myteam.mail.ru/webim/vkcalls.html", "", "", false},
		{"https://myteam.mail.ru/webim/vkcalls.html?saas=1", "", "", false},
		{"my/team/slash", "", "", false},
	} {
		hash, canonical, err := parseRoom(tc.link)
		if tc.ok && (err != nil || hash != tc.hash || canonical != tc.can) {
			t.Errorf("parseRoom(%q) = %q, %q, %v; want %q, %q", tc.link, hash, canonical, err, tc.hash, tc.can)
		}
		if !tc.ok && !errors.Is(err, ErrRoomRef) && !errors.Is(err, ErrRoomURLRequired) {
			t.Errorf("parseRoom(%q) error = %v, want %v", tc.link, err, ErrRoomRef)
		}
	}
}

// The whole guest flow, in the web client's order: the guest identity, the
// IM session, the okcalls token, the link check, the SDK login, the join.
func TestIssueWalksTheGuestChain(t *testing.T) {
	g, srv := newGateway(t)
	creds, err := issue(t, srv, testLink, "Мария Ковалёва")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	wantCalls := []string{
		"POST /api/v150/" + stageGuest,
		"POST /api/v150/" + stageStart,
		"POST /api/v150/" + stageCallToken,
		"POST /api/v150/" + stageLinkInfo,
		"POST /fb.do",
		"POST /fb.do",
	}
	if strings.Join(g.log(), "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(g.log(), "\n"), strings.Join(wantCalls, "\n"))
	}
	if creds.URL != testWS || creds.Token != testJoin {
		t.Fatalf("URL/Token = %q / %q", creds.URL, creds.Token)
	}
	checks := map[string]string{
		KeySchema:         "1",
		KeyRoomURL:        testLink,
		KeyParticipantID:  testSN,
		KeyConversationID: testConvID,
		KeyPeerIDHint:     "5195402978432644",
		KeyDeviceIdx:      "0",
		KeyClientType:     "VK_TEAMS",
		KeyP2PForbidden:   "false",
	}
	for k, want := range checks {
		if creds.Extra[k] != want {
			t.Errorf("Extra[%s] = %q, want %q", k, creds.Extra[k], want)
		}
	}
	var ice []map[string]any
	if err := json.Unmarshal([]byte(creds.Extra[KeyICEServers]), &ice); err != nil {
		t.Fatalf("ice json: %v", err)
	}
	if len(ice) != 2 {
		t.Fatalf("ice servers: %v", ice)
	}
	if urls, _ := ice[1]["urls"].([]any); len(urls) != 2 || urls[0] != "turn:91.231.135.144:19302" {
		t.Fatalf("turn urls: %v", ice[1])
	}
	if ice[1]["username"] == "" || ice[1]["credential"] == "" {
		t.Fatalf("turn creds: %v", ice[1])
	}
	// Bootstrap secrets must not leak into credentials.
	for key, v := range creds.Extra {
		for _, secret := range []string{testIDToken, testAimSID, testOKToken, testSessKey} {
			if strings.Contains(v, secret) {
				t.Fatalf("chain secret leaked into Extra[%s]", key)
			}
		}
	}
}

// The startSession form is hand-rolled browser-exact: only a/userSn go
// through url.QueryEscape, the caps and event lists keep their literal
// commas, and a body url.Values.Encode() would have built (commas folded
// into %2C) never leaves. The server rejected the encoded body with
// "Invalid events=" (spike quirk 3).
func TestStartSessionBodyIsBrowserExact(t *testing.T) {
	g, srv := newGateway(t)
	if _, err := issue(t, srv, testLink, ""); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	body := g.raw("/api/v150/" + stageStart)
	for _, want := range []string{
		"ts=", "a=" + testIDToken, "userSn=e28620abdc9be8%40guest", "k=" + akesDevID,
		"view=online", "clientName=webVKTeams", "language=ru-RU", "deviceId=",
		"sessionTimeout=2592000", "assertCaps=" + assertCaps, "interestCaps=" + interestCaps,
		"subscriptions=", "events=" + events, "includePresenceFields=" + presence,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("startSession body lacks %q", want)
		}
	}
	if strings.Contains(body, "%2C") {
		t.Errorf("startSession body percent-encoded a comma: %s", body)
	}
	if !strings.Contains(body, `subscriptions=%5B%7B%22type%22%3A%22status%22%7D%5D`) {
		t.Errorf("startSession subscriptions is not the escaped form the repro proved: %s", body)
	}
}

// The guest body carries a first name of the guest's own and the link's
// scope. The config's name is not used: a process passes one name for every
// identity it makes, and a fixed name looks like a bot.
//
// ai-generated: reworked for the per-identity name (vkteams v0.18.0).
func TestIssueSendsNameAndScope(t *testing.T) {
	for _, cfgName := range []string{"Мария Ковалёва", "", "olcrtc"} {
		g, srv := newGateway(t)
		if _, err := issue(t, srv, testLink, cfgName); err != nil {
			t.Fatalf("Issue(%q): %v", cfgName, err)
		}
		var req struct {
			Params struct {
				Name   string   `json:"name"`
				Scopes []string `json:"scopes"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(g.raw("/api/v150/"+stageGuest)), &req); err != nil {
			t.Fatalf("auth body: %v", err)
		}
		if !slices.Contains(guestNames, req.Params.Name) {
			t.Errorf("auth name = %q, want one of the guest names", req.Params.Name)
		}
		if len(req.Params.Scopes) != 1 || req.Params.Scopes[0] != "calls/"+testHash {
			t.Errorf("auth scopes = %v, want [calls/%s]", req.Params.Scopes, testHash)
		}
	}
}

func TestIssueRefusesTokenAndEmptyRoom(t *testing.T) {
	_, srv := newGateway(t)
	if _, err := issue(t, srv, "", "a"); !errors.Is(err, ErrRoomURLRequired) {
		t.Errorf("empty room: %v", err)
	}
	p := Provider{APIBase: srv.URL, FBBase: srv.URL}
	if _, err := p.Issue(context.Background(), auth.Config{RoomURL: testLink, Token: "acc"}); !errors.Is(err, ErrTokenUnsupported) {
		t.Errorf("account token: %v", err)
	}
}

// A contract change that takes the name away answers 40000; the provider
// names it as the name sentinel, any other code as a generic rejection.
func TestIssueMapsAuthStatuses(t *testing.T) {
	g, srv := newGateway(t)
	g.apiFn = func(string, []byte) (int, string) { return http.StatusOK, replyNoName }
	if _, err := issue(t, srv, testLink, "a"); !errors.Is(err, ErrNameRequired) {
		t.Fatalf("40000: error = %v, want %v", err, ErrNameRequired)
	}

	g, srv = newGateway(t)
	g.apiFn = func(path string, _ []byte) (int, string) {
		if path == stageGuest {
			return http.StatusOK, `{"status":{"code":50021,"reason":"denied"}}`
		}
		return http.StatusOK, replyStart
	}
	if _, err := issue(t, srv, testLink, "a"); !errors.Is(err, ErrAPIRejected) {
		t.Fatalf("50021: error = %v, want %v", err, ErrAPIRejected)
	}
}

// 40300 at the link check answers a link outside the guest's scope (not a
// dead room: measured 2026-12-18); the chain stops there, as the web client
// does.
func TestIssueStopsAt40300(t *testing.T) {
	g, srv := newGateway(t)
	g.apiFn = func(path string, body []byte) (int, string) {
		if path == stageLinkInfo {
			return http.StatusOK, replyGone
		}
		return g.apiAnswer(path, body)
	}
	if _, err := issue(t, srv, testLink, "a"); !errors.Is(err, ErrLinkForbidden) {
		t.Fatalf("40300: error = %v, want %v", err, ErrLinkForbidden)
	}
	for _, call := range g.log() {
		if strings.Contains(call, "fb.do") {
			t.Fatal("the chain walked on to fb.do past a link outside the guest's scope")
		}
	}
}

// 40003 at the link check is NOT a dead link: a self-created link probed by
// a non-creator answers it and the join still works (spike 12.1 A2). The
// chain continues and the credentials stand.
func TestIssueWalksOnPast40003(t *testing.T) {
	g, srv := newGateway(t)
	g.apiFn = func(path string, body []byte) (int, string) {
		if path == stageLinkInfo {
			return http.StatusOK, replyDenied
		}
		return g.apiAnswer(path, body)
	}
	creds, err := issue(t, srv, testLink, "a")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if creds.Token != testJoin || creds.Extra[KeyConversationID] != testConvID {
		t.Fatalf("credentials after 40003: %v", creds.Extra)
	}
	if last := g.log()[len(g.log())-1]; last != "POST /fb.do" {
		t.Fatalf("last call = %s, want the join", last)
	}
}

// Replies that name nothing are incomplete: the guest without a token, the
// session without an aimsid, the okcalls call without a token, the login
// without a session key, the join without an endpoint.
func TestRepliesThatNameNothingAreIncomplete(t *testing.T) {
	overrides := map[string]func(path string) (int, string){
		"no sn": func(path string) (int, string) {
			if path == stageGuest {
				return http.StatusOK, `{"status":{"code":20000},"results":{}}`
			}
			return 0, ""
		},
		"no aimsid": func(path string) (int, string) {
			if path == stageStart {
				return http.StatusOK, `{"response":{"data":{}}}`
			}
			return 0, ""
		},
		"no ok token": func(path string) (int, string) {
			if path == stageCallToken {
				return http.StatusOK, `{"status":{"code":20000},"results":{}}`
			}
			return 0, ""
		},
		"no session key": func(path string) (int, string) {
			if path == stageLinkInfo {
				return http.StatusOK, replyDenied // 40003: the walk must reach fb.do to fail there
			}
			return 0, ""
		},
	}
	for name, override := range overrides {
		g, srv := newGateway(t)
		g.apiFn = func(path string, body []byte) (int, string) {
			if code, reply := override(path); reply != "" {
				return code, reply
			}
			return g.apiAnswer(path, body)
		}
		if name == "no session key" || name == "no endpoint" {
			g.fbFn = func(_ string, _ url.Values) (int, string) {
				return http.StatusOK, `{"uid":"1"}`
			}
		}
		if _, err := issue(t, srv, testLink, "a"); !errors.Is(err, ErrIncompleteReply) {
			t.Errorf("%s: error = %v, want %v", name, err, ErrIncompleteReply)
		}
	}
}

// What the service answers is never in an error: a body can carry a token.
func TestAnUnexpectedStatusNamesTheCallAndTheNumberOnly(t *testing.T) {
	g, srv := newGateway(t)
	g.fbFn = func(string, url.Values) (int, string) {
		return http.StatusInternalServerError, `{"error":"boom","session_key":"` + testSessKey + `"}`
	}
	_, err := issue(t, srv, testLink, "a")
	if !errors.Is(err, ErrBadStatus) {
		t.Fatalf("error = %v, want %v", err, ErrBadStatus)
	}
	if msg := err.Error(); !strings.Contains(msg, stageLogin) || !strings.Contains(msg, "500") || strings.Contains(msg, testSessKey) {
		t.Fatalf("error text = %q", msg)
	}
}

// The join answer is held to the v1 validations before it becomes
// credentials.
func TestJoinValidations(t *testing.T) {
	build := func(mutate func(reply string) string) (auth.Credentials, error) {
		g, srv := newGateway(t)
		g.fbFn = func(method string, _ url.Values) (int, string) {
			if method == stageJoin {
				return http.StatusOK, mutate(replyJoin)
			}
			return http.StatusOK, replyLogin
		}
		return issue(t, srv, testLink, "a")
	}
	if _, err := build(func(string) string { return `{"client_type":"VK_TEAMS"}` }); !errors.Is(err, ErrIncompleteReply) {
		t.Errorf("endpointless join: %v", err)
	}
	if _, err := build(func(r string) string { return strings.Replace(r, `"wss://`, `"http://`, 1) }); !errors.Is(err, ErrInvalidEndpoint) {
		t.Errorf("http endpoint: %v", err)
	}
	if _, err := build(func(r string) string { return strings.Replace(r, "token="+testJoin, "token=other", 1) }); !errors.Is(err, ErrEndpointToken) {
		t.Errorf("token mismatch: %v", err)
	}
	if _, err := build(func(r string) string { return strings.Replace(r, `"client_type":"VK_TEAMS",`, ``, 1) }); !errors.Is(err, ErrMissingClientType) {
		t.Errorf("missing client_type: %v", err)
	}
	if _, err := build(func(r string) string { return strings.Replace(r, `"device_idx":0`, `"device_idx":"x"`, 1) }); !errors.Is(err, ErrInvalidDeviceIdx) {
		t.Errorf("bad device_idx: %v", err)
	}
	// A p2p_forbidden the reply omits forbids DIRECT.
	creds, err := build(func(r string) string { return strings.Replace(r, `,"p2p_forbidden":false`, ``, 1) })
	if err != nil {
		t.Fatalf("absent p2p_forbidden: %v", err)
	}
	if creds.Extra[KeyP2PForbidden] != "true" {
		t.Errorf("absent p2p_forbidden = %q, want true", creds.Extra[KeyP2PForbidden])
	}
}

// Every guest identity draws an ordinary first name: never empty, never the
// engine's name, and not one name for all.
//
// ai-generated: the test (vkteams v0.18.0, guest names).
func TestGuestNamesAreOrdinaryAndDrawnPerIdentity(t *testing.T) {
	seen := map[string]bool{}
	for _, name := range guestNames {
		if strings.TrimSpace(name) == "" || strings.Contains(strings.ToLower(name), "olcrtc") || seen[name] {
			t.Fatalf("guest name %q is empty, the engine's own or repeated", name)
		}
		seen[name] = true
	}
	drawn := map[string]bool{}
	for range 200 {
		name := guestName()
		if name == "" || name == "olcrtc" || !seen[name] {
			t.Fatalf("guestName() = %q", name)
		}
		drawn[name] = true
	}
	if len(drawn) < 2 {
		t.Fatalf("200 draws gave %d name(s)", len(drawn))
	}

	// Through Issue: each call is an identity with its own draw.
	g, srv := newGateway(t)
	var mu sync.Mutex
	names := map[string]bool{}
	g.apiFn = func(path string, body []byte) (int, string) {
		if path == stageGuest {
			var req struct {
				Params struct {
					Name string `json:"name"`
				} `json:"params"`
			}
			_ = json.Unmarshal(body, &req)
			mu.Lock()
			names[req.Params.Name] = true
			mu.Unlock()
		}
		return g.apiAnswer(path, body)
	}
	for range 20 {
		if _, err := issue(t, srv, testLink, "olcrtc"); err != nil {
			t.Fatalf("Issue: %v", err)
		}
	}
	if len(names) < 2 || names["olcrtc"] || names[""] {
		t.Fatalf("20 identities joined under %v", names)
	}
}

// The SDK login's device_id has the web client's shape, a lowercase UUID v4
// (crypto.randomUUID()), and no request carries the engine's name.
//
// ai-generated: the test (vkteams v0.18.0, device id).
func TestTheLoginDeviceIDIsTheWebClientsShape(t *testing.T) {
	g, srv := newGateway(t)
	var mu sync.Mutex
	var sessionData string
	g.fbFn = func(method string, form url.Values) (int, string) {
		if method == stageLogin {
			mu.Lock()
			sessionData = form.Get("session_data")
			mu.Unlock()
		}
		return http.StatusOK, g.fbAnswer(method, form)
	}
	if _, err := issue(t, srv, testLink, ""); err != nil {
		t.Fatalf("Issue: %v", err)
	}
	var sd map[string]any
	if err := json.Unmarshal([]byte(sessionData), &sd); err != nil {
		t.Fatalf("session_data: %v", err)
	}
	id, _ := sd[fieldDeviceID].(string)
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("device_id = %q, want a lowercase UUID v4", id)
	}
	for _, path := range []string{"/api/v150/" + stageGuest, "/api/v150/" + stageStart, "/fb.do"} {
		if strings.Contains(strings.ToLower(g.raw(path)), "olcrtc") {
			t.Fatalf("%s names the engine: %s", path, g.raw(path))
		}
	}
}

// An fb.do error is a refusal with a reason code the server reports: 1114
// (VK does not know the link) is link_unknown, 960 guests_refused, any other
// vk_error. The error names the method and the code, never what the service
// wrote. A rapi refusal is vk_error; an HTTP failure or a network failure
// names no reason.
//
// ai-generated: the test (vkteams v0.18.0, reason codes).
func TestRefusalsCarryTheirReasonCode(t *testing.T) {
	fbErr := func(code int) string {
		return `{"error_code":` + strconv.Itoa(code) + `,"error_msg":"SECRET-BODY ` + testLink + `","error_data":null}`
	}
	for _, tc := range []struct {
		name     string
		at       string
		code     int
		sentinel error
		reason   string
	}{
		{"unknown link at the join", stageJoin, codeLinkUnknown, ErrLinkUnknown, ReasonLinkUnknown},
		{"guests refused at the join", stageJoin, codeGuestsRefused, ErrGuestsRefused, ReasonGuestsRefused},
		{"guests refused at the login", stageLogin, codeGuestsRefused, ErrGuestsRefused, ReasonGuestsRefused},
		{"another code", stageJoin, 100, ErrAPIRejected, ReasonVKError},
	} {
		g, srv := newGateway(t)
		g.fbFn = func(method string, form url.Values) (int, string) {
			if method == tc.at {
				return http.StatusOK, fbErr(tc.code)
			}
			return http.StatusOK, g.fbAnswer(method, form)
		}
		_, err := issue(t, srv, testLink, "")
		if !errors.Is(err, tc.sentinel) {
			t.Errorf("%s: error = %v, want %v", tc.name, err, tc.sentinel)
			continue
		}
		if got := auth.ReasonOf(fmt.Errorf("issue: %w", err)); got != tc.reason {
			t.Errorf("%s: reason = %q, want %q", tc.name, got, tc.reason)
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.at) || !strings.Contains(msg, strconv.Itoa(tc.code)) ||
			strings.Contains(msg, "SECRET-BODY") || strings.Contains(msg, testHash) {
			t.Errorf("%s: error text = %q", tc.name, msg)
		}
	}

	// A rapi refusal: vk_error, and a reason phrase that is not plain words
	// is dropped.
	g, srv := newGateway(t)
	g.apiFn = func(path string, body []byte) (int, string) {
		if path == stageGuest {
			return http.StatusOK, `{"status":{"code":50021,"reason":"bad scope calls/` + testHash + `"}}`
		}
		return g.apiAnswer(path, body)
	}
	_, err := issue(t, srv, testLink, "")
	if auth.ReasonOf(err) != ReasonVKError || strings.Contains(err.Error(), testHash) {
		t.Errorf("rapi refusal: %v (reason %q)", err, auth.ReasonOf(err))
	}

	// An HTTP failure and a network failure name no reason.
	g, srv = newGateway(t)
	g.fbFn = func(string, url.Values) (int, string) { return http.StatusBadGateway, "" }
	if _, err := issue(t, srv, testLink, ""); err == nil || auth.ReasonOf(err) != "" {
		t.Errorf("502: %v (reason %q)", err, auth.ReasonOf(err))
	}
	_, srv = newGateway(t)
	srv.Close()
	if _, err := issue(t, srv, testLink, ""); err == nil || auth.ReasonOf(err) != "" {
		t.Errorf("network failure: %v (reason %q)", err, auth.ReasonOf(err))
	}
}

// A malformed room never comes back in an error: it is still a room
// credential.
//
// ai-generated: the test (vkteams v0.18.0, log hygiene).
func TestAMalformedRoomIsNotEchoed(t *testing.T) {
	const secret = "SECRETROOMxyz"
	for _, raw := range []string{
		secret + "$", // a bare hash with a bad character
		"S3cr",       // a bare hash too short
		"https://calls.myteam.mail.ru/join/%zz" + secret, // a bad escape: url.Parse fails
		"https://calls.myteam.mail.ru/join/" + secret + "/x",
		"https://evil.example/join/" + secret,
	} {
		_, _, err := parseRoom(raw)
		if err == nil {
			t.Fatalf("parseRoom(%q) accepted it", raw)
		}
		if strings.Contains(err.Error(), "SECRETROOM") || strings.Contains(err.Error(), "S3cr") {
			t.Fatalf("parseRoom error echoes the room: %q", err.Error())
		}
	}
}
