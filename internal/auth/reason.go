package auth

import (
	"errors"
	"sync/atomic"
)

// A provider whose service refuses a join can say why, as a bounded code the
// server reports in /stats beside its link state (the "reason" field), so an
// operator's agent can tell "the room is gone" from "guests are refused" from
// a network failure, which names no reason. Codes are lower-case letters and
// underscores, at most reasonMaxLen characters: never a link, a token, an id
// or anything the service wrote.
//
// ai-generated: the file (vkteams carrier, reason codes).

// reasonMaxLen bounds a reason code.
const reasonMaxLen = 32

// Reasoned is an error that names the service's reason for a refused join.
type Reasoned interface {
	Reason() string
}

// ReasonOf returns the reason code err carries anywhere in its chain, or ""
// when it carries none or one that is not a bounded code.
func ReasonOf(err error) string {
	var r Reasoned
	if err == nil || !errors.As(err, &r) {
		return ""
	}
	code := r.Reason()
	if !boundedReason(code) {
		return ""
	}
	return code
}

func boundedReason(code string) bool {
	if code == "" || len(code) > reasonMaxLen {
		return false
	}
	for _, c := range code {
		if (c < 'a' || c > 'z') && c != '_' {
			return false
		}
	}
	return true
}

// lastReason is the reason of the most recent credential issue in this
// process. A process runs one role (a server or a client), so one note is
// that role's; it is what the server's /stats reports while its link is not
// up.
//
//nolint:gochecknoglobals // process-wide, swapped atomically
var lastReason atomic.Pointer[string]

// NoteIssue records the outcome of one credential issue: a refusal's reason
// code, or none - a success, and a failure that names no reason (a network
// error, a timeout), both clear it.
func NoteIssue(err error) {
	code := ReasonOf(err)
	lastReason.Store(&code)
}

// LastReason is the reason code of the most recent credential issue, or "".
func LastReason() string {
	if p := lastReason.Load(); p != nil {
		return *p
	}
	return ""
}
