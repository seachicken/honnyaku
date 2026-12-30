package codex

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReadThreadResponses(t *testing.T) {
	var requests bytes.Buffer
	reply := `{"id":1,"result":{"thread":{"id":"selected","turns":[{"items":[{"type":"userMessage","text":"prompt"},{"type":"agentMessage","text":"one"},{"type":"commandExecution","text":"output"}]},{"items":[{"type":"agentMessage","text":"two"}]}]}}}`
	client := Client{initialized: true, encoder: json.NewEncoder(&requests), decoder: json.NewDecoder(strings.NewReader(reply))}
	var messages []string
	_, err := client.exchange(Input{ReadThreadID: "selected", OnResponses: func(result []string) { messages = result }})
	if err != nil || !reflect.DeepEqual(messages, []string{"one", "two"}) {
		t.Fatalf("read = %v, %v", messages, err)
	}
	var request struct {
		Method string
		Params struct {
			ThreadID     string
			IncludeTurns bool
		}
	}
	if err := json.Unmarshal(requests.Bytes(), &request); err != nil || request.Method != "thread/read" || request.Params.ThreadID != "selected" || !request.Params.IncludeTurns {
		t.Fatalf("unexpected request: %s", requests.Bytes())
	}
}
