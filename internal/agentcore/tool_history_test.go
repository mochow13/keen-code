package agentcore

import "testing"

func TestDropRetainedToolOutputMatchesNoneRecording(t *testing.T) {
	messages := []Message{
		{Role: RoleUser, Content: "hi"},
		{Role: RoleAssistant, Content: "Reading.Done.", TurnMemory: &TurnMemory{ToolActivity: []HistoricalToolActivity{
			{
				TextOffset: 8, Tool: ToolNameReadFile, Status: "success", Input: map[string]any{"path": "a.go"},
				HasRawOutput: true, RawOutput: "raw", RetainedOutput: "1|x", CallID: "c1",
				Replay: &ToolStepReplay{Source: "s", CallIDs: []string{"c1"}},
			},
			{TextOffset: 8, Tool: ToolNameAskUser, Status: "success", HasRawOutput: true, RetainedOutput: map[string]any{"cancelled": false}, CallID: "c2"},
		}}},
	}

	if !DropRetainedToolOutput(messages) {
		t.Fatal("expected change")
	}
	read, ask := messages[1].TurnMemory.ToolActivity[0], messages[1].TurnMemory.ToolActivity[1]
	if read.HasRawOutput || read.RawOutput != nil || read.RetainedOutput != nil || read.CallID != "" || read.Replay != nil {
		t.Fatalf("read_file activity not compacted: %+v", read)
	}
	if read.Tool != ToolNameReadFile || read.Status != "success" || read.Input["path"] != "a.go" || read.TextOffset != 8 {
		t.Fatalf("read_file metadata lost: %+v", read)
	}
	if ask.RetainedOutput == nil || ask.HasRawOutput || ask.CallID != "" {
		t.Fatalf("ask_user should keep only its retained output: %+v", ask)
	}
	if DropRetainedToolOutput(messages) {
		t.Fatal("second pass should be a no-op")
	}
}
