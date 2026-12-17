# vkteams spike repro client

Standalone Go module (not part of the olcrtc module tree) used to verify the VK Teams
(Myteam) guest-call protocol headlessly during the spike. Source of the wire-format
findings in `docs/spikes/vkteams/README.md`.

Build: `go build ./...` (Go 1.24+, needs network access to the live backend).

Subcommands:

- `chain -link <hash|url> -name <n> -observe <sec> -action hangup|abrupt|close
  -frames <jsonl> -save <fixtures-dir>` - full 6-step guest auth chain
  (rapi/auth/guest -> wim/aim/startSession -> okcalls/getAuthToken ->
  okcalls/callLinkInfo -> fb.do anonymLogin -> fb.do joinConversationByLink),
  then a WebSocket observation loop that answers server pings.
- `joinloop -link <hash> -count <n> -interval <sec> -jitter <sec> -observe <sec>
  -out <jsonl>` - N joins spread over time (anti-abuse probing).
- `fb -method <vchat.x> -params <json> [-params-file f] [-session=false]` -
  generic fb.do method probe with a guest session.
- `create -link <hash> [-nolinkinfo]` - create a fresh conversation and join link
  as a guest (vchat.startConversation, createJoinLink=true).
- `dial -url-file <f> [-extra <query>]` - raw WS dial with a prebuilt endpoint
  (token TTL / query-validation probes).
- `redial -link <hash>` - join, close, immediately redial the same endpoint to
  verify session resume (B6 reconnect test).

`fixtures/` holds sanitized golden responses of the six auth steps (credentials
masked) intended to become provider tests. No live links, tokens or cookies are
committed; probes read links from a git-ignored local file.

Known wire quirks encoded here: `startSession` needs a browser-exact form body
(only `a`/`userSn` percent-encoded, full encoding breaks it); WS requires
`clientType` in the query when `externalUserId` is present; stale per-join
endpoints fail with `participant-not-found` after the activity timeout (~120 s).