// ai-generated: vkteams spike repro - HTTP auth chain (steps 1-6) mirroring the
// web client wire format captured in phase 1. See docs/spikes/vkteams/README.md.
package main

import (
	"bytes"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	rapiBase     = "https://u.myteam.vmailru.net/api/v150"
	fbBase       = "https://calls.okcdn.ru"
	akesDevID    = "ic1zmlWFTdkiTnkL" // static public client key inlined in the page HTML
	appKey       = "CIAPPDKGDIHBABABA"
	protoVer     = "6" // joinFromMultipleDevices in the SDK
	capabilities = "253F"

	// wire constants the SDK sends; copied verbatim from the VK_TEAMS profile
	clientTypeValue   = "VK_TEAMS"
	platformValue     = "WEB"
	appVersionValue   = "0.0.0"
	deviceValue       = "browser"
	languageValue     = "ru-RU"
	clientNameValue   = "webVKTeams"
	sessionTimeoutSec = "2592000" // 30 days, IM session
	tgtJoin           = "join"

	// truncLimit is the shared body/preview truncation limit.
	truncLimit = 300
)

// static caps blobs copied verbatim from the web client (public, not secrets).
const (
	staticAssertCaps   = "094613584C7F11D18222444553540000,0946135C4C7F11D18222444553540000,0946135b4c7f11d18222444553540000,0946135E4C7F11D18222444553540000,AABC2A1AF270424598B36993C6231952,1f99494e76cbc880215d6aeab8e42268,A20C362CD4944B6EA3D1E77642201FD8,B5ED3E51C7AC4137B5926BC686E7A60D,094613504c7f11d18222444553540000,094613514c7f11d18222444553540000,094613564c7f11d18222444553540000,094613503c7f11d18222444553540000"
	staticInterestCaps = "8eec67ce70d041009409a7c1602a5c84,094613504c7f11d18222444553540000,094613514c7f11d18222444553540000,094613564c7f11d18222444553540000"
	staticEvents       = "myInfo,presence,buddylist,typing,hiddenChat,hist,mchat,sentIM,imState,dataIM,offlineIM,userAddedToBuddyList,service,lifestream,apps,permitDeny,diff,webrtcMsg"
	staticPresence     = "aimId,displayId,friendly,friendlyName,state,userType,statusMsg,statusTime,ssl,mute,counterEnabled,abContactName,abPhoneNumber,abPhones,official,quiet,autoAddition,largeIconId,nick,userState"
)

// creds is the credential chain: each step consumes the previous one.
type creds struct {
	GuestSn    string         // <hex>@guest, step 1
	IDToken    string         // Mail.ru ID token, step 1
	AimSID     string         // 001.<...>:<sn>, step 2
	OKToken    string         // $uumk... okcalls token, step 3
	SessionKey string         // fb.do session_key, step 5
	WSEndpoint string         // join response endpoint, step 6
	JoinRaw    map[string]any // full step 6 response
	ConvID     string         // conversation UUID, step 4
}

//nolint:gochecknoglobals // single-process spike CLI probe
var httpcli = &http.Client{Timeout: 30 * time.Second}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = crand.Read(b)
	return hex.EncodeToString(b)
}

func reqID() string {
	n, err := crand.Int(crand.Reader, big.NewInt(90000))
	if err != nil {
		n = big.NewInt(12345)
	}
	return fmt.Sprintf("%d-%d", 10000+n.Int64(), time.Now().Unix())
}

// post sends a request and decodes a JSON object response (or returns raw).
func post(label, uri, contentType, body string) (map[string]any, string, int, error) {
	t0 := time.Now()
	req, err := http.NewRequest(http.MethodPost, uri, bytes.NewReader([]byte(body)))
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := httpcli.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "", resp.StatusCode, err
	}
	var m map[string]any
	if jerr := json.Unmarshal(raw, &m); jerr != nil {
		fmt.Printf("[step] %s http=%d non-JSON body: %s\n", label, resp.StatusCode, truncate(string(raw)))
	}
	steps = append(steps, stepLog{Step: label, URL: uri, Code: resp.StatusCode, Body: m, Raw: string(raw), MS: time.Since(t0).Milliseconds()})
	fmt.Printf("[step] %s http=%d %dms body=%d bytes\n", label, resp.StatusCode, time.Since(t0).Milliseconds(), len(raw))
	return m, string(raw), resp.StatusCode, nil
}

// stepLog records one HTTP response for fixture extraction.
type stepLog struct {
	Step string
	URL  string
	Code int
	Body map[string]any
	Raw  string
	MS   int64
}

//nolint:gochecknoglobals // single-process spike CLI probe
var steps []stepLog

// skipLinkInfo is set by creation probes: step 4 (callLinkInfo) validates the
// guest scope against a real link; creation probes deliberately use a bogus
// scope, so step 4 is skipped for them.
//
//nolint:gochecknoglobals // single-process spike CLI probe
var skipLinkInfo bool

// extractHash accepts a bare hash or any of the known link shapes.
func extractHash(link string) string {
	link = strings.TrimSpace(link)
	if i := strings.LastIndex(link, "/join/"); i >= 0 {
		return link[i+len("/join/"):]
	}
	if i := strings.Index(link, "call_id="); i >= 0 {
		v := link[i+len("call_id="):]
		if j := strings.IndexAny(v, "&#"); j >= 0 {
			v = v[:j]
		}
		return v
	}
	return strings.Trim(link, "\"'")
}

func jsonBody(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func statusCode(m map[string]any) int {
	if m == nil {
		return -1
	}
	st, _ := m["status"].(map[string]any)
	if st == nil {
		return -1
	}
	f, _ := st["code"].(float64)
	return int(f)
}

func results(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	r, _ := m["results"].(map[string]any)
	return r
}

func asString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// chain runs the full guest auth chain (steps 1-5) plus the join (step 6).
func chain(link, name string) (*creds, error) {
	c, err := authChain(link, name)
	if err != nil {
		return nil, err
	}
	if err := joinConv(c, extractHash(link)); err != nil {
		return nil, err
	}
	return c, nil
}

// authChain runs steps 1-5 (guest identity -> okcalls token -> fb session).
// skipLinkInfo short-circuits step 4 for conversation-creation probes where
// the guest scope points at a bogus link on purpose.
func authChain(link, name string) (*creds, error) {
	hash := extractHash(link)
	c := &creds{}

	// 1. guest auth: name is required (40000 without it)
	params := map[string]any{"name": name}
	if hash != "" {
		params["scopes"] = []string{"calls/" + hash}
	}
	m, _, _, err := post("rapi/auth/guest", rapiBase+"/rapi/auth/guest", "application/json",
		jsonBody(map[string]any{"reqId": reqID(), "params": params}))
	if err != nil {
		return nil, fmt.Errorf("auth/guest: %w", err)
	}
	if statusCode(m) != 20000 {
		return nil, fmt.Errorf("auth/guest: status %d", statusCode(m))
	}
	r := results(m)
	c.GuestSn = asString(r, "sn")
	c.IDToken = asString(r, "token")

	// 2. ICQ/BOS startSession: hand-rolled form body, browser-exact encoding
	// (only a/userSn percent-encoded; commas/braces literal, else "Invalid events=").
	form := strings.Join([]string{
		"ts=" + fmt.Sprint(time.Now().Unix()),
		"a=" + url.QueryEscape(c.IDToken),
		"userSn=" + url.QueryEscape(c.GuestSn),
		"k=" + akesDevID,
		"view=online",
		"clientName=" + clientNameValue,
		"language=" + languageValue,
		"deviceId=" + randHex(16),
		"sessionTimeout=" + sessionTimeoutSec,
		"assertCaps=" + staticAssertCaps,
		"interestCaps=" + staticInterestCaps,
		"subscriptions=" + url.QueryEscape("[{\"type\":\"status\"}]"),
		"events=" + staticEvents,
		"includePresenceFields=" + staticPresence,
	}, "&")
	m, _, _, err = post("wim/aim/startSession", rapiBase+"/wim/aim/startSession", "application/x-www-form-urlencoded", form)
	if err != nil {
		return nil, fmt.Errorf("startSession: %w", err)
	}
	resp, _ := m["response"].(map[string]any)
	data, _ := resp["data"].(map[string]any)
	c.AimSID = asString(data, "aimsid")
	if c.AimSID == "" {
		return nil, fmt.Errorf("startSession: no aimsid, raw=%v", truncate(m))
	}

	// 3. okcalls token
	m, _, _, err = post("rapi/okcalls/getAuthToken", rapiBase+"/rapi/okcalls/getAuthToken", "application/json",
		jsonBody(map[string]any{"reqId": reqID(), "aimsid": c.AimSID}))
	if err != nil {
		return nil, fmt.Errorf("getAuthToken: %w", err)
	}
	c.OKToken = asString(results(m), "token")
	if c.OKToken == "" {
		return nil, fmt.Errorf("getAuthToken: no token")
	}

	// 4. call link info: 40300 "Method forbidden" on dead/unknown link,
	// 40003 when the guest identity lacks the calls/<hash> scope. Skipped
	// when no link is given (scope-less guest probe).
	if hash != "" && !skipLinkInfo {
		m, _, _, err = post("rapi/okcalls/callLinkInfo", rapiBase+"/rapi/okcalls/callLinkInfo", "application/json",
			jsonBody(map[string]any{"reqId": reqID(), "aimsid": c.AimSID, "params": map[string]any{
				"joinLink": hash,
			}}))
		if err != nil {
			return nil, fmt.Errorf("callLinkInfo: %w", err)
		}
		if sc := statusCode(m); sc == 40003 {
			// No access: expected when a non-creator queries a self-created
			// link; the join itself still works, so warn and continue.
			fmt.Println("warn: callLinkInfo 40003 (no access; expected for self-created links), continuing")
		} else if sc != 20000 {
			return nil, fmt.Errorf("callLinkInfo: status %d reason=%v", sc, results(m))
		}
		c.ConvID = asString(results(m), "id")
	}

	// 5. fb.do anonym login
	sessionData := jsonBody(map[string]any{
		"version": 3, "device_id": "olcrtc-" + randHex(8),
		"client_version": 1.1, "client_type": "SDK_JS", "auth_token": c.OKToken,
	})
	fbBody := "session_data=" + url.QueryEscape(sessionData) +
		"&method=auth.anonymLogin&format=JSON&application_key=" + appKey
	m, _, _, err = post("fb.do:anonymLogin", fbBase+"/fb.do", "application/x-www-form-urlencoded", fbBody)
	if err != nil {
		return nil, fmt.Errorf("anonymLogin: %w", err)
	}
	c.SessionKey = asString(m, "session_key")
	if c.SessionKey == "" {
		return nil, fmt.Errorf("anonymLogin: no session_key, raw=%v", truncate(m))
	}
	return c, nil
}

// joinConv runs step 6 (vchat.joinConversationByLink) and fills the WS endpoint.
func joinConv(c *creds, hash string) error {
	m, err := fbCall(c, "vchat.joinConversationByLink", map[string]any{
		"joinLink":        hash,
		"isVideo":         false,
		"protocolVersion": protoVer,
		"capabilities":    capabilities,
		"anonymToken":     c.OKToken,
		"session_key":     c.SessionKey,
	}, true)
	if err != nil {
		return fmt.Errorf("join: %w", err)
	}
	if m == nil || asString(m, "endpoint") == "" {
		return fmt.Errorf("join: no endpoint, raw=%v", truncate(m))
	}
	c.JoinRaw = m
	c.WSEndpoint = asString(m, "endpoint")
	return nil
}

func truncate(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > truncLimit {
		return s[:truncLimit] + "..."
	}
	return s
}

// wsURL appends the client params the web client adds to the join endpoint.
func wsURL(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	q := u.Query()
	q.Set("platform", platformValue)
	q.Set("appVersion", appVersionValue)
	q.Set("version", protoVer)
	q.Set("device", deviceValue)
	q.Set("capabilities", capabilities)
	q.Set("clientType", clientTypeValue)
	q.Set("tgt", tgtJoin)
	u.RawQuery = q.Encode()
	return u.String()
}
