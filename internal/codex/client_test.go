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

func TestTranslationRequiresIsolatedThread(t *testing.T) {
	const confirmed = `{"isolatedDynamicTools":true,"instructionSources":[],"approvalPolicy":"never","sandbox":{"type":"readOnly","networkAccess":false},"thread":{"id":"translation","ephemeral":true,"environments":[]}}`
	for _, tc := range []struct {
		name, confirmation string
		allowed            bool
	}{
		{"confirmed", confirmed, true},
		{"unsupported", strings.Replace(confirmed, `"isolatedDynamicTools":true,`, "", 1), false},
		{"environment", strings.Replace(confirmed, `"environments":[]`, `"environments":[{}]`, 1), false},
		{"instruction files", strings.Replace(confirmed, `"instructionSources":[]`, `"instructionSources":["AGENTS.md"]`, 1), false},
		{"persistent", strings.Replace(confirmed, `"ephemeral":true`, `"ephemeral":false`, 1), false},
		{"network", strings.Replace(confirmed, `"networkAccess":false`, `"networkAccess":true`, 1), false},
		{"sandbox", strings.Replace(confirmed, `"readOnly"`, `"dangerFullAccess"`, 1), false},
		{"approval", strings.Replace(confirmed, `"never"`, `"on-request"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests bytes.Buffer
			reply := `{"id":1,"result":{}}` + "\n" + `{"id":2,"result":` + tc.confirmation + `}` + "\n" +
				`{"id":3,"result":{"turn":{"id":"turn"}}}` + "\n" +
				`{"method":"item/completed","params":{"threadId":"translation","turnId":"turn","item":{"type":"agentMessage","text":"translated"}}}` + "\n" +
				`{"method":"turn/completed","params":{"threadId":"translation","turn":{"id":"turn","status":"completed"}}}`
			client := Client{encoder: json.NewEncoder(&requests), decoder: json.NewDecoder(strings.NewReader(reply))}
			result, err := client.exchange(Input{DocumentURI: "synthetic", Instructions: "Translate only.", Text: "synthetic translation input"})
			if tc.allowed {
				if err != nil || result != "translated" {
					t.Fatalf("result=%q, err=%v", result, err)
				}
			} else if err == nil || strings.Contains(requests.String(), "synthetic translation input") {
				t.Fatalf("unconfirmed isolation sent source input: err=%v", err)
			}
			var calls []struct {
				Method string
				Params map[string]any
			}
			decoder := json.NewDecoder(bytes.NewReader(requests.Bytes()))
			for decoder.More() {
				var call struct {
					Method string
					Params map[string]any
				}
				if err := decoder.Decode(&call); err != nil {
					t.Fatal(err)
				}
				calls = append(calls, call)
			}
			wantCalls := 3
			if tc.allowed {
				wantCalls++
			}
			if len(calls) != wantCalls || calls[2].Method != "thread/start" {
				t.Fatalf("requests=%v", calls)
			}
			capabilities, ok := calls[0].Params["capabilities"].(map[string]any)
			if !ok || capabilities["experimentalApi"] != true {
				t.Fatalf("experimental isolation capability missing: %v", calls[0])
			}
			params := calls[2].Params
			if params["isolatedDynamicTools"] != true || params["ephemeral"] != true ||
				!reflect.DeepEqual(params["dynamicTools"], []any{}) || !reflect.DeepEqual(params["environments"], []any{}) ||
				params["developerInstructions"] == "" {
				t.Fatalf("isolation request: %v", params)
			}
		})
	}
}
