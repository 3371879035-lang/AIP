package native

import "testing"

func TestNormalizeTerminalStopReasonAvoidsRawContextCancellation(t *testing.T) {
	if got := normalizeTerminalStopReason("context canceled"); got != "user-cancelled" {
		t.Fatalf("normalizeTerminalStopReason()=%q", got)
	}
	if got := humanTerminalStopReason("user-cancelled"); got != "用户已取消本轮任务" {
		t.Fatalf("humanTerminalStopReason()=%q", got)
	}
}
