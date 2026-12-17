// ai-generated: vkteams spike repro - generic fb.do caller and conversation creator
// probes (startConversation as guest, getAnonymTokenByLink, arbitrary vchat methods).
package main

import (
	crand "crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
)

// fbCall invokes an fb.do method with the guest session (or without one).
func fbCall(c *creds, method string, params map[string]any, withSession bool) (map[string]any, error) {
	parts := []string{
		"method=" + url.QueryEscape(method),
		"format=JSON",
		"application_key=" + appKey,
	}
	if withSession && c != nil && c.SessionKey != "" {
		parts = append(parts, "session_key="+url.QueryEscape(c.SessionKey))
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	// stable order for reproducible bodies
	slices.Sort(keys)
	for _, k := range keys {
		parts = append(parts, k+"="+url.QueryEscape(flatParam(params[k])))
	}
	m, _, _, err := post("fb.do:"+method, fbBase+"/fb.do", "application/x-www-form-urlencoded", strings.Join(parts, "&"))
	if err != nil {
		return nil, err
	}
	return m, nil
}

func flatParam(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func uuid4() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func parseParamsJSON(s string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return map[string]any{}
	}
	return m
}

// cmdFB: generic fb.do method probe. -session=false sends no session_key.
func cmdFB(args []string) error {
	fs := flag.NewFlagSet("fb", flag.ContinueOnError)
	method := fs.String("method", "", "fb.do method (vchat.* / auth.*)")
	params := fs.String("params", "{}", "JSON object of params")
	paramsFile := fs.String("params-file", "", "read params JSON from file")
	link := fs.String("link", "", "join link for guest auth scope (optional)")
	name := fs.String("name", "olcrtc-fb-"+randHex(4), "guest name")
	session := fs.Bool("session", true, "send session_key")
	verbose := fs.Bool("v", false, "print full response")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *method == "" {
		return fmt.Errorf("-method is required")
	}
	paramsJSON := *params
	if *paramsFile != "" {
		b, err := os.ReadFile(*paramsFile)
		if err != nil {
			return err
		}
		paramsJSON = string(b)
	}
	c, err := authChain(*link, *name)
	if err != nil {
		return err
	}
	m, err := fbCall(c, *method, parseParamsJSON(paramsJSON), *session)
	if err != nil {
		return err
	}
	if *verbose {
		b, _ := json.MarshalIndent(m, "", " ")
		fmt.Println(string(b))
	} else {
		fmt.Println(truncate(m))
	}
	return nil
}

// cmdCreate: try to create a conversation (and join link) as a guest.
func cmdCreate(args []string) error {
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	link := fs.String("link", "", "existing join link for guest scope (optional)")
	name := fs.String("name", "olcrtc-create-"+randHex(4), "guest name")
	session := fs.Bool("session", true, "send session_key")
	noLinkInfo := fs.Bool("nolinkinfo", false, "skip step 4 (bogus scope probe)")
	verbose := fs.Bool("v", false, "print full response")
	if err := fs.Parse(args); err != nil {
		return err
	}
	skipLinkInfo = *noLinkInfo
	c, err := authChain(*link, *name)
	if err != nil {
		return err
	}
	convID := uuid4()
	m, err := fbCall(c, "vchat.startConversation", map[string]any{
		"conversationId":  convID,
		"isVideo":         false,
		"protocolVersion": 6,
		"createJoinLink":  true,
	}, *session)
	if err != nil {
		return err
	}
	if *verbose {
		b, _ := json.MarshalIndent(m, "", " ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("startConversation(conv=%s): %s\n", convID, truncate(m))
	}
	jl := asString(m, "join_link")
	if jl == "" {
		for _, k := range []string{"joinLink", "link", "url"} {
			if jl = asString(m, k); jl != "" {
				break
			}
		}
	}
	if jl != "" {
		fmt.Println("JOIN_LINK_SHAPE:", previewLink(jl))
	}
	return nil
}

// previewLink shows the first chars plus the length of a join link shape;
// deliberately different from truncate() (body dumps).
func previewLink(s string) string {
	if len(s) > 20 {
		return s[:20] + "...(" + strconv.Itoa(len(s)) + " chars)"
	}
	return s
}
