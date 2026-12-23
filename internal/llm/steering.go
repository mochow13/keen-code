package llm

import (
	"context"

	"github.com/mochow13/keen-code/internal/llm/core"
)

type steeringState struct {
	input   <-chan string
	pending string
	applied bool
}

func newSteeringState(opts core.StreamOptions) steeringState {
	if opts.OneShot {
		return steeringState{}
	}
	return steeringState{input: opts.Steering}
}

func (s *steeringState) receive() string {
	if s.pending == "" {
		s.pending = drainSteering(s.input)
	}
	return s.pending
}

func (s *steeringState) apply(ctx context.Context, eventCh chan<- core.StreamEvent, history *[]core.Message) bool {
	*history = append(*history, core.Message{Role: core.RoleUser, Content: s.pending})
	if !sendStreamEvent(ctx, eventCh, core.StreamEvent{Type: core.StreamEventTypeSteeringSent, Content: s.pending}) {
		return false
	}
	s.applied = true
	s.pending = ""
	return true
}

func drainSteering(input <-chan string) string {
	select {
	case message := <-input:
		return message
	default:
		return ""
	}
}
