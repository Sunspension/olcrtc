// ai-generated: vkteams spike repro - fixture sanitizer (masks credentials before saving).
package main

import (
	"encoding/json"
	"regexp"
)

// secretKeys are JSON keys whose values are credentials and must never reach git.
//
//nolint:gochecknoglobals // static lookup table
var secretKeys = map[string]bool{
	"token": true, "session_key": true, "sessionKey": true,
	"session_secret_key": true,
	"credential":         true, "anonymToken": true, "aimsid": true,
	"username": true, "password": true, "auth_token": true,
	"join_link": true, "joinLink": true,
}

var tokenQueryRe = regexp.MustCompile(`(token|credential|anonymToken|aimsid|joinLink)=[^&"\s]+`)

//nolint:gochecknoglobals // compiled once per process
var blobRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)

// sanitizeJSON masks secret values in a raw JSON response, keeping structure.
func sanitizeJSON(raw string) string {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return maskString(raw)
	}
	masked := maskValue(v)
	b, _ := json.MarshalIndent(masked, "", "  ")
	return string(b)
}

func maskValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch {
			case secretKeys[k]:
				out[k] = "<REDACTED>"
			case k == "endpoint" || k == "wt_endpoint" || k == "fetchBaseURL" || k == "api_server" || k == "apiServer":
				// URL-shaped values keep their query structure: only the
				// secret-bearing params are masked, ids stay readable.
				out[k] = maskURL(toString(val))
			default:
				out[k] = maskValue(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = maskValue(val)
		}
		return out
	case string:
		return maskString(t)
	default:
		return v
	}
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

// maskURL masks only secret query params inside a URL string.
func maskURL(s string) string {
	return tokenQueryRe.ReplaceAllString(s, "$1=<REDACTED>")
}

// maskString masks secrets in a bare (non-URL) string value.
func maskString(s string) string {
	s = maskURL(s)
	// mask long base64/hex blobs that are not field names
	s = blobRe.ReplaceAllString(s, "<REDACTED>")
	return s
}
