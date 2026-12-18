package main

import (
	"errors"
	"fmt"
	"testing"
)

// ai-generated: the file (vkteams v0.18.0, reason codes).

type refusedError struct{}

func (refusedError) Error() string  { return "vkteams: the link is unknown" }
func (refusedError) Reason() string { return "link_unknown" }

// A run that ends on a refused join names the reason on a line of its own;
// any other ending adds no line.
func TestRefusalLineNamesTheReason(t *testing.T) {
	wrapped := fmt.Errorf("server: failed to create transport: open engine session: %w", refusedError{})
	if got := refusalLine(wrapped); got != "refused: reason=link_unknown" {
		t.Fatalf("refusalLine = %q", got)
	}
	if got := refusalLine(errors.New("dial tcp: i/o timeout")); got != "" {
		t.Fatalf("a network failure gave %q", got)
	}
}
