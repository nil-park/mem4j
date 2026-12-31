package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func codexLine(t *testing.T, typ, ts string, payload map[string]any) string {
	t.Helper()
	return mustJSON(t, map[string]any{"type": typ, "timestamp": ts, "payload": payload})
}

func codexTaskStarted(t *testing.T, ts, trigger string) string {
	t.Helper()
	payload := map[string]any{"type": "task_started"}
	if trigger != "" {
		payload["turn_attribution"] = map[string]any{"turn_trigger": trigger}
	}
	return codexLine(t, "event_msg", ts, payload)
}

func codexUserMessage(t *testing.T, ts, text string) string {
	t.Helper()
	return codexLine(t, "event_msg", ts, map[string]any{"type": "item_completed", "item": map[string]any{
		"type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": text}},
	}})
}

func agyLine(t *testing.T, fields map[string]any) string {
	t.Helper()
	return mustJSON(t, fields)
}

func agyUserInput(t *testing.T, step int, ts, text string) string {
	t.Helper()
	return agyLine(t, map[string]any{"step_index": step, "source": "USER_EXPLICIT", "type": "USER_INPUT", "created_at": ts,
		"content": "<USER_REQUEST>\n" + text + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: x.\n</ADDITIONAL_METADATA>"})
}

func agySDKMessage(t *testing.T, step int, ts, hookName, body string) string {
	t.Helper()
	return agyLine(t, map[string]any{"step_index": step, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "created_at": ts,
		"content": "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\nThe following system message was injected by a " + hookName + " hook:\n" + body + "\n</SYSTEM_MESSAGE>"})
}
