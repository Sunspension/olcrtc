package common_test

import (
	"testing"

	"github.com/openlibrecommunity/olcrtc/internal/transport/common"
)

// ai-generated: the whole file (the VK_TEAMS stall).

type lossSource struct{ cb func(string) }

func (s *lossSource) SetLinkLostHandler(cb func(string)) { s.cb = cb }

func TestOnLinkLostReachesAnEngineThatReports(t *testing.T) {
	source := &lossSource{}
	var heard string
	if !common.OnLinkLost(source, func(reason string) { heard = reason }) {
		t.Fatal("an engine that reports lost links was taken for one that does not")
	}
	source.cb("sfu_silent")
	if heard != "sfu_silent" {
		t.Fatalf("the handler heard %q, want the engine's reason", heard)
	}
}

func TestOnLinkLostSaysWhenTheEngineDoesNotReport(t *testing.T) {
	if common.OnLinkLost(struct{}{}, func(string) {}) {
		t.Fatal("an engine without lost-link reports was said to report them")
	}
}
