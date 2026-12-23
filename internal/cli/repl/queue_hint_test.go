package repl

import (
	"strings"
	"testing"
)

func TestQueuedInputSteeringHint(t *testing.T) {
	m := steeringModel(t, false)
	m.queuedInputs = []string{"first message", "second message"}
	rendered := m.renderQueuedInputs()
	if strings.Count(rendered, "ctrl+enter to send now") != 1 {
		t.Fatalf("expected one steering hint: %q", rendered)
	}
	if first := strings.Index(rendered, "ctrl+enter"); first > strings.Index(rendered, "second message") {
		t.Fatal("hint is not on the first queued message")
	}
	if strings.Index(rendered, "first message") > strings.Index(rendered, "ctrl+enter") {
		t.Fatal("hint must appear after the message, not in the queue chip")
	}
	for _, state := range []string{"pending", "command", "router", "finished"} {
		t.Run(state, func(t *testing.T) {
			m := steeringModel(t, false)
			m.queuedInputs = []string{"first message", "second message"}
			switch state {
			case "pending":
				m.steering.pending = "already sending"
			case "command":
				m.queuedInputs[0] = "/some-command"
			case "router":
				m.router.pending = true
			case "finished":
				m.turn = nil
			}
			if rendered := m.renderQueuedInputs(); strings.Contains(rendered, "ctrl+enter") {
				t.Fatalf("unavailable steering has hint: %q", rendered)
			}
		})
	}
}
