package auth

import (
	"errors"
	"fmt"
	"testing"
)

// ai-generated: the file (vkteams carrier, reason codes).

type reasonedError struct{ code string }

func (e reasonedError) Error() string  { return "refused" }
func (e reasonedError) Reason() string { return e.code }

// A reason is found through any wrapping; one that is not a bounded code is
// no reason at all.
func TestReasonOfReadsTheChainAndBoundsTheCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"plain", errors.New("dial tcp: i/o timeout"), ""},
		{"direct", reasonedError{"link_unknown"}, "link_unknown"},
		{"wrapped twice", fmt.Errorf("issue: %w", fmt.Errorf("auth: %w", reasonedError{"guests_refused"})), "guests_refused"},
		{"upper case", reasonedError{"LINK_UNKNOWN"}, ""},
		{"a link", reasonedError{"https://calls.example/join/abcdefghijkl"}, ""},
		{"spaces", reasonedError{"method forbidden"}, ""},
		{"too long", reasonedError{"a_reason_code_that_is_far_too_long_to_report"}, ""},
		{"empty", reasonedError{""}, ""},
	} {
		if got := ReasonOf(tc.err); got != tc.want {
			t.Errorf("%s: ReasonOf = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The note follows the last issue: a refusal sets it, a success clears it,
// and so does a failure that names no reason.
func TestNoteIssueFollowsTheLastIssue(t *testing.T) {
	t.Cleanup(func() { NoteIssue(nil) })
	NoteIssue(fmt.Errorf("x: %w", reasonedError{"link_unknown"}))
	if got := LastReason(); got != "link_unknown" {
		t.Fatalf("after a refusal: %q", got)
	}
	NoteIssue(errors.New("dial tcp: connection refused"))
	if got := LastReason(); got != "" {
		t.Fatalf("after a network failure: %q, want none", got)
	}
	NoteIssue(reasonedError{"vk_error"})
	NoteIssue(nil)
	if got := LastReason(); got != "" {
		t.Fatalf("after a success: %q, want none", got)
	}
}
