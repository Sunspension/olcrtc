# Spike: VK Teams (Myteam) video calls as an olcrtc carrier

Date: 2026-12-13. Status: **GO** (guest join proven end-to-end headless).
Implemented: `internal/auth/vkteams` plus the vkcalls engine parameterized for the VK_TEAMS client profile, registered as `vkteams`; DIRECT-2-endpoint decided as recruit-always (the engine's own wait-and-recruit), and `change-media-settings` carries no animoji flag (`chgMs.prohibited`, live probe).

Research method: live capture of the web client (`myteam.mail.ru/webim/vkcalls.html`,
bundle `vkcalls.20261201150025.js`, VK Calls SDK 2.8.13-beta.12 embedded) in a browser
(page-level WebSocket/XHR/fetch instrumentation), one guest join from the browser, one
guest join from a bare HTTP client (no cookies, no browser), media generated with synthetic
tracks and measured. Captures kept out of git (`spike-captures/`, locally excluded);
everything below is sanitized: no tokens, no cookies, no live links.

## 1. What the service is

VK Teams (Myteam, Mail.ru corporate messenger) calls are **not a separate SFU protocol**.
The calls ride the same "okcalls"/vchat backend family as VK Calls
(`calls.okcdn.ru` fb.do API + `videowebrtc.okcdn.ru` signaling WS): the Myteam web client
embeds the VK Calls SDK with `clientType=VK_TEAMS`. Differences from VK Calls are confined
to the auth frontend and a few wire constants:

| | VK Calls (existing `vkcalls` provider) | VK Teams (this spike) |
|---|---|---|
| guest auth frontend | VK API anonymous chain (`api.vk.me/method/auth.getAnonymToken`...) | Myteam rapi chain (`u.myteam.vmailru.net/api/v150/rapi/auth/guest`) |
| IM session | - | ICQ/BOS (`wim/aim/startSession`, `bos/.../aim/fetchEvents` long-poll) |
| `application_key` (fb.do) | `CGMMEJLGDIHBABABA` | `CIAPPDKGDIHBABABA` |
| `protocolVersion` | 5 | 6 (= `joinFromMultipleDevices` in the SDK) |
| `capabilities` (WS query) | engine mask `2F7F` | `253F` (computed feature bitmask, hex upper) |
| `clientType` (WS query) | `VK` | `VK_TEAMS` |
| WS identity query | `userId` | `externalUserId=<sn>@guest` + `peerId` |
| join method | `vchat.joinConversationByLink` | identical |
| signaling WS | `videowebrtc.okcdn.ru/ws2` | identical |
| anonymous-call kill switch | VK disabled anonymous calls Dec 2026 (error 960, issue #87) | **not affected**: guest join works |

The fb.do join response has the same field shape the existing provider already parses
(`endpoint`, `token`, `wt_endpoint`, `turn_server`, `stun_server`, `client_type`,
`device_idx`, `id`, `p2p_forbidden`), so `engine.Credentials` map 1:1 onto the v1 contract.

## 2. Auth flow (guest, no account)

Proven headless with a bare HTTP client, zero cookies, zero special headers:

```
1. POST u.myteam.vmailru.net/api/v150/rapi/auth/guest
   {"reqId":"<rand>-<ts>","params":{"name":"<guest name>","scopes":["calls/<joinLinkHash>"]}}
   -> {"status":{"code":20000},"results":{"sn":"<16hex>@guest","token":"<base64 Mail.ru ID token>"}}
   * name is REQUIRED: without it -> status 40000
   * the scopes FIELD is required too (40000 without it); its VALUE is not validated
     at auth time - a bogus calls/<x> still authenticates, access is enforced later
     by callLinkInfo (40003), so do not treat 40003 as a dead link
   * the invite link hash is the scope credential: no password, no account

2. POST u.myteam.vmailru.net/api/v150/wim/aim/startSession   (form-encoded)
   ts, a=<ID token>, userSn=<sn>, k=<akes_dev_id>, view=online,
   clientName=webVKTeams, language, deviceId, sessionTimeout=2592000,
   assertCaps, interestCaps, subscriptions, events, includePresenceFields
   -> {"response":{"data":{"aimsid":"001.<...>:<sn>", "fetchBaseURL":"...bos.../aim/fetchEvents..."}}}
   * k=akes_dev_id is a static public client key inlined in the page HTML ("akes_dev_id")
   * form-body encoding quirk: see section 6

3. POST u.myteam.vmailru.net/api/v150/rapi/okcalls/getAuthToken
   {"reqId":...,"aimsid":...} -> {"results":{"token":"$uumk...","apiServer":"https://calls.okcdn.ru"}}

4. POST u.myteam.vmailru.net/api/v150/rapi/okcalls/callLinkInfo
   {"reqId":...,"aimsid":...,"params":{"joinLink":"<hash>"}}
   -> {"results":{"id":"<conversation UUID>","creatorId":"<hash>@guest","type":"group",
       "numericId":"...","conferencePin":"<pin>"}}
   * invalid link -> {"status":{"code":40300,"reason":"Method forbidden"}}

5. POST calls.okcdn.ru/fb.do  method=auth.anonymLogin&format=JSON
   &application_key=CIAPPDKGDIHBABABA
   &session_data={"version":3,"device_id":"...","client_version":1.1,
                  "client_type":"SDK_JS","auth_token":"$uumk..."}
   -> {"uid":"<numeric>","session_key":"-w-7l...","api_server":"https://calls.okcdn.ru/",
       "external_user_id":"<sn>"}

6. POST calls.okcdn.ru/fb.do  method=vchat.joinConversationByLink&format=JSON
   &application_key=CIAPPDKGDIHBABABA
   &joinLink=<hash>&isVideo=false&protocolVersion=6&capabilities=253F
   &anonymToken=$uumk...&session_key=<session_key>
   -> {"token":"<WS token>","endpoint":"wss://videowebrtc.okcdn.ru/ws2?externalUserId=..&conversationId=..&token=..&peerId=..",
       "wt_endpoint":"https://videowebrtc.okcdn.ru:23456/wt?..","ws_ip_addresses":[..],
       "turn_server":{"urls":[..],"username":"<expiry>:<uid>","credential":"<b64>"},
       "stun_server":{"urls":[..]},"client_type":"VK_TEAMS","device_idx":0,
       "id":"<conversation UUID>","p2p_forbidden":false}

7. WSS <endpoint>&platform=WEB&appVersion=0.0.0&version=6&device=browser
   &capabilities=253F&clientType=VK_TEAMS&tgt=join
   -> first frame: notification "connection" with conversationParams (TURN/STUN creds)
      and conversation state (topology, participants, participantsLimit 20480)
```

Token chain ("фокусы с токеном"): four distinct credentials in sequence -
(1) Mail.ru ID token from `auth/guest` -> (2) `aimsid` (ICQ/BOS session) ->
(3) `$uumk...` okcalls token (used as `anonymToken` in both fb.do calls) ->
(4) per-join WS token from `joinConversationByLink`, plus the fb.do `session_key`.
Three ID spaces coexist: guest `sn` (`<hex>@guest`, string), numeric `uid`
(anonymLogin), numeric `peerId` (per WS connection). Each layer consumes the previous
one; nothing is reusable across calls (the guest scope is `calls/<hash>`).

Link shapes: `calls.myteam.mail.ru/join/<hash>` serves the same page as
`myteam.mail.ru/webim/vkcalls.html?saas=1&call_id=<hash>`; the hash is identical to the
`joinLink` the API takes. The provider should accept both plus a bare hash.

## 3. Guest vs account verdict

**Guest join exists and works** - the question the spike had to answer definitively.
`rapi/auth/guest` issues an ephemeral `<hex>@guest` identity scoped to one call link,
with only a display name as input (required, else 40000). No account, no password,
no captcha, no cookies observed in the headless run. The VK Calls anonymous disablement
(960) does not touch this path: it is a different auth frontend in front of the same
call backend. Account login was not explored (out of scope; not needed for the go decision).

## 4. Signaling protocol (WS)

JSON text frames over `wss://videowebrtc.okcdn.ru/ws2`, one socket per participant.
Shapes identical to what `internal/engine/vkcalls/signaling.go` already implements:

- client -> server: `{"command":"<name>","sequence":N,...}` - observed:
  `change-media-settings`, `transmit-data` (SDP offers/answers + ICE candidates of other
  participants), `custom-data` (sdk bad-net stats), `hangup`
  (`{"command":"hangup","sequence":N,"reason":"HUNGUP"}` on leave),
  `allocate-consumer`, `accept-producer` (SERVER topology);
- server -> client: `{"type":"response","response":"<command>","sequence":N}` acks;
  notifications: `connection` (join, carries TURN/STUN + conversation state),
  `transmitted-data` (relayed peer SDP/ICE with `peerId`), `settings-update`
  (camera/screen caps: 1280px/2000kbps camera, 1920px/3000kbps/30fps screen),
  `topology-changed`, `participant-joined`, `registered-peer`, `hungup`;
- keepalive: server sends bare text `ping` every ~5 s, client answers bare `pong`
  (same contract the vkcalls engine's silence detector relies on);
- every command must fit one WS frame (the vkcalls engine's 256 KiB write buffer lesson applies).

## 5. Media stack and topology

Standard WebRTC, no proprietary media: opus (+RED) audio; VP8 and H264 (several
profile-levels) video; BUNDLE, rtcp-mux, trickle ICE, DTLS-SRTP, transport-cc/nack/pli.
ICE servers come per join: TURN `turn:<ip>:19302` x2 with ephemeral credentials
(username `<expiry>:<uid>`, base64 credential), STUN `stun:<ip>:19302`.

Topology behavior measured live (identical to VK Calls):

- 2 participants: `topology:"DIRECT"` - mesh; each client holds one RTCPeerConnection
  per peer; SDP/ICE relayed through the WS server via `transmit-data`. Media went
  P2P srflx<->srflx over UDP; TURN was not needed on this path.
- 3rd simultaneous participant: `topology-changed` -> `SERVER` (SFU), clients switch to
  `allocate-consumer`/`accept-producer`; **sticks for the room's lifetime** - observed a
  live flip when the headless probe joined, and the room stayed SERVER after it left.
- olcrtc tunnel use (server+client = 2 endpoints) lands in DIRECT; the existing
  `vkcalls` engine's recruit trick (signaling-only guest joins to force the SERVER flip)
  is the proven way to get stable SFU semantics if preferred.

## 6. Quirks, blocks, wire details

1. `auth/guest` requires a name (status 40000 without it); the UI default is "Гость".
2. `callLinkInfo` with an unknown link -> status 40300 "Method forbidden" (not VK's 960).
3. `startSession` form-body encoding: the server rejected a fully percent-encoded body
   with `Invalid events=`; the browser's style (only `a`/`userSn` percent-encoded,
   commas/quotes/braces literal) works. Go's `url.Values.Encode()` encodes commas -
   the provider must hand-roll the body or verify tolerance first.
4. `conferencePin` is returned by `callLinkInfo` but guest join via the link scope did
   not require it; PIN semantics unexplored.
5. `protocolVersion:6` == SDK's `joinFromMultipleDevices` flag; its multi-device join
   semantics (peerId reuse across devices) unexplored.
6. `wt_endpoint` (WebTransport, port 23456) is offered per join; the web client ignores
   it. WS needs no Origin/UA check (bare .NET client connected).
7. `activityTimeout:120000` in conversationParams; `participantsLimit:20480`.
8. No rate limiting or blocking observed during the spike (deliberately few requests).
9. Telemetry noise (xray.mail.ru, top-fwz1, apptracer) rides along in the web client;
   irrelevant to the carrier.
10. `change-media-settings` with `isAnimojiEnabled:true` is rejected with
   `chgMs.prohibited` on the VK_TEAMS backend (live probe, 2026-12-13, both DIRECT and
   SERVER); the same payload without the flag, or with it false, is accepted. The
   engine's VK_TEAMS profile therefore sends no animoji flag (see
   `internal/engine/vkcalls`, clientProfile).

## 7. Traffic verification (measured)

Synthetic tracks injected (canvas 640x480@15 video, 440 Hz tone audio) into a live guest
join; numbers below are the browser's own WebRTC stats as reported by the SDK, plus
OS-level NIC sampling:

- audio sent: ~78 kbps with tone on, ~15.6 kbps "silence" baseline when muted
  (the client keeps sending a silent audio track);
- video: ~15 fps encoded (frames_encoded delta), frames_dropped 0;
- RTT: 7-10 ms DIRECT (srflx<->srflx, UDP), 15-18 ms after the SERVER flip;
  jitter 3 ms;
- loss: 0 across the whole session (audio_loss, in_audio_loss, nack, pli, fir all 0);
- OS NIC: egress ~3.3 Mbps while fake video flowed vs ~1.0 Mbps baseline machine noise;
  ingress ~340-430 kbps (not cleanly attributable: machine noise plus possible remote
  media);
- signaling HTTP RTT to `u.myteam.vmailru.net`: ~20-70 ms per call (fetch timing).

The tunnel would carry its payload the way the vkcalls engine does today:
`videochannel` transport (payload dressed as a published video track), since no
arbitrary data channel is bridged between guests in this topology family.

## 8. Comparison with existing carriers

- `mtslink`: own SFU protocol, HTTP SDP exchange, VP9/H264 only, vp8channel. Different
  family - not a template here.
- `vkcalls`: **the template**. Same fb.do methods, same WS endpoint family, same JSON
  command set, same topology rules. The Myteam carrier is a new auth frontend plus wire
  constants; the engine logic (signaling client, SERVER-topology wait, recruit trick,
  videochannel) carries over nearly unchanged.
- livekit-family engines (`wbstream`, `salutejazz`): not applicable.

## 9. Feasibility verdict

**GO.** Go/no-go criteria met: joined the call programmatically twice (browser + bare
HTTP/WS client), saw and decoded all signaling messages, mapped them onto the existing
`engine.Credentials` contract (URL=WS endpoint, Token=join token, Extra=ice_servers/
client_type/participant ids). Guest join needs no account - strictly better than the
current VK Calls situation (anonymous calls disabled, issue #87).

Risk: the same policy change that killed VK Calls anonymous calls could land on Myteam
guests; the auth frontend is one endpoint (`rapi/auth/guest`) away from breaking. Keep
the provider's error mapping explicit (40000/40300/960 families) so a switch shows up
as a clear diagnostic.

## 10. Implementation plan

- `internal/auth/vkteams/` - provider: parse room URL (3 shapes, bare hash accepted),
  run the 6-step chain, hand-rolled form encoding for `startSession` (quirk 3),
  return v1-shaped `Credentials`; tests against a fake gateway mirroring the observed
  paths (copy `internal/auth/mtslink/mtslink_test.go` shape).
- `internal/engine/vkteams/` (the engine registered as vkteams; the vkcalls one parameterized) - either parameterize the vkcalls engine with a client
  profile (clientType, protocolVersion, capabilities, WS query `externalUserId`/`peerId`,
  Origin/Referer headers) or add a thin engine that reuses the signaling client; decide
  after reading `negotiate.go`/`control.go` once more. DIRECT-2-endpoint behavior must be
  decided explicitly (recruit trick vs mesh mode).
- transport: `videochannel` (no new transport).
- `internal/engine/builtin/builtin.go` registration, `docs/examples/` pair, gate cells,
  `readme.md` line, provider table row in `docs/providers.md`.

## 11. Effort estimate

- auth provider + tests: 2-3 days
- engine parameterization/wrapper + live verification (topology flip, rejoin): 1-2 days
- gate/examples/docs: 1 day
- **total: ~4-6 days**

## 12. Phase 2: call lifecycle and long sessions

Date: 2026-12-13 (same day). Method: headless Go repro client (`spike-captures/vkteams/repro/`,
module `vkteamsrepro`, subcommands chain/joinloop/fb/create/dial/redial), ~25 guest joins and
~35 auth chains in ~2 h, no browser, no account, no cookies. All findings below are sanitized;
live links live in the git-ignored `spike-captures/vkteams/links.txt`.

### 12.1 A. Call lifecycle - verdict: VIABLE, and better than expected

**A1. The call model needs no account at all.** A guest identity can create its own
conversation and invite link: `fb.do method=vchat.startConversation` with
`{conversationId:<uuid4>, isVideo:false, protocolVersion:6, createJoinLink:true}` returns
the full join bundle including a fresh `join_link` (proven 3x, three distinct conversations).
The scope string in `auth/guest` is not validated against anything real (a bogus
`calls/zzz-bogus-scope` still authenticates), and the phase-1 conversation's `creatorId`
was itself a `<hex>@guest` - guest-created conversations are a normal citizen of this
backend. Tunnel model impact: the server bot can mint its own permanent room with zero
credentials; clients join by link; no host account exists anywhere in the chain.
Empty-conversation survival: the phase-1 conversation stayed `state:"ACTIVE"` for 6+ hours
with zero connected participants (cross-day check pending).

**A2. Link reuse: same-day YES.** The original invite link resolved and joined repeatedly
over hours (conversation UUID stable, `participantsLimit:20480`). Self-created links are
joinable by OTHER guest identities via `vchat.joinConversationByLink` (proven). One trap:
`rapi/okcalls/callLinkInfo` for a self-created link returns status **40003** for a
non-creator guest (with a correct-looking scope), while the join itself works - the provider
must treat 40003 as "info forbidden", NOT as a dead link, and must not gate joins on it.
Cross-day reuse: pending (schedule a next-day probe).

**A3. Max duration:** none observed inside the test window; the empty conversation persisted
6+ hours. The 2-4 h media soak (C8) is the real answer for active calls; pending.

### 12.2 B. Long-session and rejoin mechanics

- **B4. Per-join WS token TTL = participant-slot lifetime.** Redialing a stale endpoint
  (40+ min after the slot was cleaned) fails with a WS error frame
  `{"error":"participant-not-found","type":"error"}` + close 1000 "Bye" - not "token
  expired". The slot survives ~activityTimeout after the last activity (see B7).
- **B5. activityTimeout=120000 (server-pushed, conversationParams).** Measured: a guest
  killed abruptly (process exit, no hangup) was reaped **118 s** after TCP death, with a
  broadcast `hungup` notification `reason:"TIMEOUT"`. Server sends bare-text `ping` every
  ~5.1-6 s; answering bare `pong` kept the connection up indefinitely inside the 10-min
  observation (no server-side kicks). Pong traffic alone is sufficient keepalive for the
  signaling leg.
- **B6. Reconnect = redial the same endpoint; resume works.** Immediately after a WS close
  (1 s gap), redialing the SAME per-join endpoint URL restored the SAME peerId
  (`144209660947746` in both phases) with a fresh `connection` notification - session
  resume without re-chain. After slot cleanup the endpoint is dead (`participant-not-found`)
  and a full 6-step re-chain is required: 6 HTTP requests, ~400 ms total, zero cookies.
  The SDK's `tgt=retry&recoverTs=<stamp>` variant exists client-side; plain redial was
  sufficient in tests. Engine guidance: `reconnectAttempt` should redial first, re-chain only
  on `participant-not-found`.
- **B7. Ghost participants.** Abrupt death: slot lingers ~120 s (activityTimeout), then
  `hungup reason=TIMEOUT` is broadcast. Graceful `hangup` command: `hungup reason=HUNGUP`
  broadcast ~150 ms later. `participant-joined` + `registered-peer` notifications fire on
  live joins and ARE delivered to other raw WS clients (observer saw both joiners). No
  slot reuse by name: every `auth/guest` mints a random 12-hex `sn`, a new `peerId`, and a
  new numeric id from a shared `112590033xxxxxx` pool (non-monotonic across identities).
  Names are free-form. The vkcalls engine's waitServerTopology + recruit-trick semantics
  carry over unchanged.

### 12.3 C. Server/publisher role

- SERVER topology is sticky: the phase-1 room flipped to SERVER when a 3rd participant
  joined and has stayed SERVER for hours across many join/leave cycles.
- Per-conversation media caps differ: the original room caps camera at 1200 kbps, the
  self-created rooms at 2000 kbps (settings-update notification). Don't hardcode caps.
- C8 interim (browser SDK soak, synthetic canvas 640x480@15 + tone): publishing confirmed
  via patched-getUserMedia; first stats sample: video encoder active (framesEncoded
  growing), RTT 16 ms, loss 0, ~666 kbps available outbound; audio sent 0 bytes (autoplay
  policy suspends the AudioContext without a user gesture - silent audio track still
  published). The page died ~45 min in (tab reset to about:blank); relaunched - browser
  soaks are fragile, a headless pion publisher is the production-grade C8.
- The original conversation survived 2.8+ h from creation (callLinkInfo `createdAt` to the
  post-loop control join) with all participants gone in between - see A1/A2.

### 12.4 D. Provider-spec pins (verified, no guessing)

| step | transport | body | required fields / traps |
|---|---|---|---|
| 1 `rapi/auth/guest` | POST JSON | `{"reqId":"<rand>-<ts>","params":{...}}` | `name` REQUIRED (40000 without); `scopes:["calls/<x>"]` field REQUIRED (40000 without), value unvalidated (bogus strings accepted; one odd 40300 observed with scope `calls/-params`); returns `sn` + base64 Mail.ru ID `token` |
| 2 `wim/aim/startSession` | POST form | hand-rolled, browser-exact | only `a`/`userSn` percent-encoded; commas/braces/quotes LITERAL; full `url.Values.Encode()` breaks it ("Invalid events="); `k=akes_dev_id` static public client key inlined in page HTML; `sessionTimeout=2592000` (30 d IM session) |
| 3 `rapi/okcalls/getAuthToken` | POST JSON | `{"reqId":...,"aimsid":...}` | returns `$uumk...` token + apiServer |
| 4 `rapi/okcalls/callLinkInfo` | POST JSON | `{"reqId":...,"aimsid":...,"params":{"joinLink":"<hash>"}}` | 20000 ok; **40300** "Method forbidden" = dead/unknown link; **40003** = no access (self-created link, non-creator guest) - do not treat as dead link |
| 5 `fb.do auth.anonymLogin` | POST form | `session_data=<json, pct-encoded>&method=...&format=JSON&application_key=CIAPPDKGDIHBABABA` | session_data `{version:3, device_id, client_version:1.1, client_type:"SDK_JS", auth_token:$uumk}`; returns uid + session_key |
| 6 `fb.do vchat.joinConversationByLink` | POST form | flat fields | `joinLink, isVideo=false, protocolVersion=6, capabilities=253F, anonymToken, session_key`; returns WS endpoint/token/TURN/STUN/wt_endpoint |

WS query (server-validated): `conversationId, peerId, token, externalUserId` come from the
join response; the client must add `clientType` or the server rejects with
`{"error":"invalid-request","message":"Parameter clientType is required for externalUserId"}`
+ close 1000. Also sent by the SDK: `platform=WEB, appVersion=0.0.0, version=6,
device=browser, capabilities=253F, tgt=join` (+`recoverTs` on retry). No Origin/UA check.

- **capabilities 253F decoded** (SDK computes it at runtime from its flag map `yd.getFlags()`;
  bit i = flag i): bits 0-5 `producerScreenTrack, videoTracksCount>0, waitingHall,
  filteredMessages, consumerScreenTrack, muteNotificationForAdmins`; bit 8 `useRooms`;
  bit 10 `useCallsToContacts`; bit 13 `animojiBackendRender`. Value depends on client
  config - treat as opaque, copy `253F` for the VK_TEAMS profile.
- **protocolVersion 6** = SDK getter `joinFromMultipleDevices ? 6 : 5`. Multi-device join
  semantics unexplored (peerId stayed per-connection in tests).
- **ID spaces**: guest `sn` = random 12-hex + `@guest` (fresh per auth); numeric uid pool
  `112590033xxxxxx` shared across identities (not monotonic); per-connection `peerId`
  (large random). TURN username = `<expiry>:<uid>` with expiry = serverTime + **28800 s
  (8 h, measured)**; TURN credential base64 per join; TURN/STUN IP pool rotates per
  conversation (6+ distinct IPs seen).
- **DTLS**: the SFU is the same okcalls/vchat family the engine already shapes for;
  `chrome-linux-138-compat-v1` profile validity to be confirmed by the C8 soak.

### 12.5 E. Anti-abuse probes

- **E14 (join frequency): clean.** 8 planned joins at 420+-60 s spread (17:40:14-18:35:30
  UTC, 55 min, one IP, one link): 8/8 `ok:true`, chain_ms 283-447, unique random `sn`
  per join, zero throttle/captcha/failing steps; a 9th control join immediately after the
  loop also succeeded. Across the whole evening ~35 auth chains + ~30 WS joins from one IP:
  no blocking observed at this rate.
- E15 fingerprintable state: nothing persistent client-side (no cookies, random sn/peerId/
  deviceId/name per join). Server-side identity is per-auth; the only stable signal is the
  IP. What would look bot-like: fixed display names, join cadence far above human, and
  hundreds of conversations created per identity - keep names varied and creation rate low.

### 12.6 F. Theory notes

- **F16. Command surface (from the SDK bundle, complete enum):** client->server commands
  include `switch-topology {topology, force}` (clients can REQUEST topology change),
  `request-realloc, grant-roles, mute-participant, pin-participant, enable-feature-for-roles,
  update-media-modifiers, change-options, chat-message, chat-history, custom-data,
  get-participants(-list-chunk), get-waiting-hall, promote-participant, request-promotion,
  accept-promotion, hold, put-hands-down, change-simulcast, record-*, asr-*,
  start/stop-url-sharing, rooms CRUD, switch-room, feedback, request-test-mode`.
  fb.do vchat methods: `startConversation` (options `requireAuthToJoin, joiningAllowed,
  audienceMode, audioOnly, waitForAdmin, closedConversation, onlyAdminCanShareMovie,
  createJoinLink, payload, externalIds`), `createJoinLink, removeJoinLink,
  getAnonymTokenByLink {joinLink, anonymName} -> {uid, token}` (an alternate anonymous
  token path that skips the rapi chain), `joinConversationByLink, getConversationParams,
  hangupConversation, getParticipants, getInbounds`; plus `system.getInfo` (serverTime).
  Hangup reason enum: CANCELED, REJECTED, REMOVED, HUNGUP, MISSED, BUSY, FAILED,
  NETWORK_ERROR, KILLED, BANNED, HAS_ACTIVE_CALL, OBSOLETE_CLIENT, TIMEOUT (server-reaped),
  PARTICIPANT_LIMIT_REACHED, ... - map these 1:1 in the provider's error surface.
- **F17. OK.ru revival path:** unresolved - ok.ru now serves a VK-branded portal and its
  calls frontend sits behind login; probing it needs an OK account. The backend
  (calls.okcdn.ru fb.do + videowebrtc WS) is shared, so IF OK guests still allow anonymous
  creation, the existing vkcalls provider could be revived by swapping application_key +
  auth frontend. Open question for someone with an OK account.
- **F18. WebTransport:** the SDK ships a full WebTransport client class and every join
  returns `wt_endpoint` (`https://videowebrtc.okcdn.ru:23456/wt?<same query>`); the Myteam
  web client uses WS anyway. Untested (no Go WebTransport client in stdlib); a Chrome-based
  probe is cheap if a WT lane is ever wanted. Note-only.

### 12.7 Ops runbook: link sourcing and failure signatures

- **Link sourcing: self-service, no burners needed.** A guest identity can create unlimited
  conversations + invite links (`vchat.startConversation` + `createJoinLink:true`, proven 3x
  with zero account involvement). The tunnel server bot should mint its own conversation at
  startup and publish the join_link; clients need nothing but the link (guest join, no
  account). If the platform ever closes guest creation, fall back to a link from any Myteam
  user ("one kind soul") - the join path does not care who created the conversation.
- **Failure signatures to alert on:** `auth/guest 40000` = contract change (name/scopes
  required fields); `40300` = policy/link forbidden (the VK-Calls-960-class event would
  surface here or at fb.do); `callLinkInfo 40003` = access restriction (expected for
  self-created links when probed by non-creator - NOT an outage); WS `invalid-request` =
  query contract changed; WS `participant-not-found` = re-chain, not an error; fb.do `960`
  = the VK anonymous-kill-switch class of policy change hit the okcalls backend.
- **Reconnect policy:** redial same endpoint first (works inside the ~120 s slot window),
  re-chain (6 requests, ~0.4 s) on `participant-not-found`. Never assume token refresh
  without a join.