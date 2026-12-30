package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

type Agent func(context.Context, Input) (string, error)

type Input struct {
	ReadThreadID      string
	ListThreads       bool
	ThreadCWD         string
	ThreadIDs         []string
	OnThreads         func([]Session)
	OnResponses       func([]string)
	ListModels        bool
	OnModels          func([]Model)
	Model             string
	DocumentURI       string
	Feedback          string
	Instructions      string
	OutputSchema      map[string]any
	Text              string
	OnTextDelta       func(string)
	OnTokenUsage      func(TokenUsage)
	OnReasoningEffort func(*string)
}

type TokenUsage struct {
	InputTokens       int64 `json:"inputTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	TotalTokens       int64 `json:"totalTokens"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

type appMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func NewClient(stderr io.Writer) *Client { return &Client{stderr: stderr} }

// One App Server process serves all files. Threads are retained by URI for the
// lifetime of this connection, including when a document is closed and reopened.
type Client struct {
	stderr      io.Writer
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	encoder     *json.Encoder
	decoder     *json.Decoder
	nextID      int
	initialized bool
	threads     map[string]codexThread
}

type codexThread struct {
	ID              string
	ReasoningEffort *string
}

func (c *Client) Close() {
	if c.cmd != nil {
		c.stdin.Close()
		c.cmd.Process.Kill()
		c.cmd.Wait()
	}
	*c = Client{stderr: c.stderr}
}

func (c *Client) Run(ctx context.Context, input Input) (text string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.cmd == nil {
		cmd := exec.Command("codex", "app-server", "--listen", "stdio://")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return "", err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			stdin.Close()
			return "", err
		}
		cmd.Stderr = c.stderr
		if cmd.Stderr == nil {
			cmd.Stderr = os.Stderr
		}
		if err := cmd.Start(); err != nil {
			stdin.Close()
			stdout.Close()
			return "", fmt.Errorf("start Codex App Server: %w", err)
		}
		c.cmd, c.stdin = cmd, stdin
		c.encoder, c.decoder = json.NewEncoder(stdin), json.NewDecoder(stdout)
	}
	// Cancellation must also unblock a pending read. Reset all thread IDs if the
	// connection is lost; ephemeral threads belong to this App Server process.
	cmd := c.cmd
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { cmd.Process.Kill(); close(stopped) })
	defer func() {
		if !stop() {
			<-stopped
		}
		if ctx.Err() != nil {
			text, err = "", fmt.Errorf("agent: %w", ctx.Err())
		}
		var rejection *rpcError
		if err != nil && !(input.ReadThreadID != "" && errors.As(err, &rejection)) {
			c.Close()
		}
	}()
	return c.exchange(input)
}

func (c *Client) exchange(prompt Input) (string, error) {
	var queued []appMessage
	read := func() (appMessage, error) {
		var msg appMessage
		if err := c.decoder.Decode(&msg); err != nil {
			return msg, fmt.Errorf("read Codex App Server: %w", err)
		}
		if msg.Method != "" && len(msg.ID) != 0 {
			return msg, fmt.Errorf("unsupported Codex request: %s", msg.Method)
		}
		return msg, nil
	}
	request := func(method string, params any, result any) error {
		c.nextID++
		if err := c.encoder.Encode(map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
			return err
		}
		for {
			msg, err := read()
			if err != nil {
				return err
			}
			if string(msg.ID) != fmt.Sprint(c.nextID) {
				if msg.Method != "" {
					queued = append(queued, msg)
				}
				continue
			}
			if msg.Error != nil {
				return fmt.Errorf("%s: %w", method, msg.Error)
			}
			return json.Unmarshal(msg.Result, result)
		}
	}
	if !c.initialized {
		var ignored any
		if err := request("initialize", map[string]any{
			"clientInfo":   map[string]string{"name": "honnyaku", "version": "0.1.0"},
			"capabilities": map[string]bool{"experimentalApi": true},
		}, &ignored); err != nil {
			return "", err
		}
		if err := c.encoder.Encode(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
			return "", err
		}
		c.initialized = true
		c.threads = make(map[string]codexThread)
	}
	if prompt.ListThreads {
		params := map[string]any{
			"limit": len(prompt.ThreadIDs), "sortKey": "updated_at", "sortDirection": "desc",
			"includedThreadIds": prompt.ThreadIDs, "sourceKinds": []string{"cli", "vscode", "exec", "appServer"},
		}
		if prompt.ThreadCWD != "" {
			params["cwd"] = prompt.ThreadCWD
		}
		var result struct{ Data []Session }
		if err := request("thread/list", params, &result); err != nil {
			return "", err
		}
		prompt.OnThreads(result.Data)
		return "", nil
	}
	if prompt.ReadThreadID != "" {
		var result struct {
			Thread struct {
				ID    string
				Turns []struct{ Items []struct{ Type, Text string } }
			}
		}
		if err := request("thread/read", map[string]any{"threadId": prompt.ReadThreadID, "includeTurns": true}, &result); err != nil {
			return "", err
		}
		if result.Thread.ID != prompt.ReadThreadID {
			return "", fmt.Errorf("unexpected Codex thread ID")
		}
		responses := []string{}
		for _, turn := range result.Thread.Turns {
			for _, item := range turn.Items {
				if item.Type == "agentMessage" && strings.TrimSpace(item.Text) != "" {
					normalized := strings.ReplaceAll(item.Text, "\r\n", "\n")
					responses = append(responses, strings.ReplaceAll(normalized, "\r", "\n"))
				}
			}
		}
		prompt.OnResponses(responses)
		return "", nil
	}
	if prompt.ListModels {
		models := []Model{}
		cursor := ""
		seen := map[string]bool{}
		for {
			params := map[string]any{"limit": 100, "includeHidden": false}
			if cursor != "" {
				params["cursor"] = cursor
			}
			var page struct {
				Data       []Model `json:"data"`
				NextCursor *string `json:"nextCursor"`
			}
			if err := request("model/list", params, &page); err != nil {
				return "", err
			}
			for _, model := range page.Data {
				if !model.Hidden && model.Model != "" {
					models = append(models, model)
				}
			}
			if page.NextCursor == nil || *page.NextCursor == "" {
				break
			}
			cursor = *page.NextCursor
			if seen[cursor] {
				return "", fmt.Errorf("model/list returned a repeated cursor")
			}
			seen[cursor] = true
		}
		prompt.OnModels(models)
		return "", nil
	}
	thread := c.threads[prompt.DocumentURI]
	if thread.ID == "" {
		var started struct {
			ReasoningEffort      *string  `json:"reasoningEffort"`
			IsolatedDynamicTools bool     `json:"isolatedDynamicTools"`
			InstructionSources   []string `json:"instructionSources"`
			ApprovalPolicy       string   `json:"approvalPolicy"`
			Sandbox              struct {
				Type          string `json:"type"`
				NetworkAccess bool   `json:"networkAccess"`
			} `json:"sandbox"`
			Thread struct {
				ID           string            `json:"id"`
				Ephemeral    bool              `json:"ephemeral"`
				Environments []json.RawMessage `json:"environments"`
			} `json:"thread"`
		}
		params := map[string]any{
			"approvalPolicy": "never", "sandbox": "read-only", "ephemeral": true,
			"baseInstructions":      prompt.Instructions,
			"developerInstructions": "Translate only the supplied text. Do not call tools or access additional data.",
			"isolatedDynamicTools":  true,
			"dynamicTools":          []any{},
			"environments":          []any{},
			"config":                map[string]any{"model_reasoning_effort": "low"},
		}
		if prompt.Model != "" {
			params["model"] = prompt.Model
		}
		if err := request("thread/start", params, &started); err != nil {
			return "", fmt.Errorf("start isolated translation thread (Codex 0.180.0+ required): %w", err)
		}
		// Older servers can silently ignore isolation fields. Do not send any
		// translation text until the server confirms an isolated thread.
		if !started.IsolatedDynamicTools || !started.Thread.Ephemeral ||
			started.Thread.Environments == nil || len(started.Thread.Environments) != 0 ||
			started.InstructionSources == nil || len(started.InstructionSources) != 0 ||
			started.ApprovalPolicy != "never" || started.Sandbox.Type != "readOnly" || started.Sandbox.NetworkAccess {
			return "", fmt.Errorf("Codex did not confirm isolated translation permissions; use a compatible Codex CLI")
		}
		if started.Thread.ID == "" {
			return "", fmt.Errorf("Codex returned an empty thread ID")
		}
		thread = codexThread{ID: started.Thread.ID, ReasoningEffort: started.ReasoningEffort}
		c.threads[prompt.DocumentURI] = thread
	}
	// Report the resolved value returned by Codex, never the requested fallback.
	if prompt.OnReasoningEffort != nil {
		prompt.OnReasoningEffort(thread.ReasoningEffort)
	}
	threadID := thread.ID
	var turn struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	input := []any{}
	if prompt.Feedback != "" {
		input = append(input, map[string]any{"type": "text", "text": prompt.Feedback})
	}
	input = append(input, map[string]any{"type": "text", "text": prompt.Text})
	params := map[string]any{"threadId": threadID, "input": input}
	if prompt.OutputSchema != nil {
		params["outputSchema"] = prompt.OutputSchema
	}
	if err := request("turn/start", params, &turn); err != nil {
		return "", err
	}
	if turn.Turn.ID == "" {
		return "", fmt.Errorf("Codex returned an empty turn ID")
	}
	var text string
	phases := map[string]string{}
	for {
		var msg appMessage
		var err error
		if len(queued) > 0 {
			msg, queued = queued[0], queued[1:]
		} else {
			msg, err = read()
		}
		if err != nil {
			return "", err
		}
		var event struct {
			TokenUsage *struct {
				Total TokenUsage `json:"total"`
			} `json:"tokenUsage"`
			ItemID   string `json:"itemId"`
			Delta    string `json:"delta"`
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Item     struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Text  string `json:"text"`
				Phase string `json:"phase"`
			} `json:"item"`
			Turn struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"turn"`
		}
		if err := json.Unmarshal(msg.Params, &event); err != nil {
			return "", fmt.Errorf("invalid Codex notification: %w", err)
		}
		if event.ThreadID != threadID {
			continue
		}
		if msg.Method == "item/started" && event.TurnID == turn.Turn.ID {
			phases[event.Item.ID] = event.Item.Phase
		}
		if msg.Method == "item/agentMessage/delta" && event.TurnID == turn.Turn.ID && phases[event.ItemID] != "commentary" && prompt.OnTextDelta != nil {
			prompt.OnTextDelta(event.Delta)
		}
		if msg.Method == "thread/tokenUsage/updated" && event.TurnID == turn.Turn.ID && event.TokenUsage != nil && prompt.OnTokenUsage != nil {
			prompt.OnTokenUsage(event.TokenUsage.Total)
		}
		if msg.Method == "item/completed" && event.TurnID == turn.Turn.ID && event.Item.Type == "agentMessage" && event.Item.Phase != "commentary" {
			text = event.Item.Text
		}
		if msg.Method == "turn/completed" && event.Turn.ID == turn.Turn.ID {
			if event.Turn.Status != "completed" {
				if event.Turn.Error != nil {
					return "", fmt.Errorf("agent failed: %s", event.Turn.Error.Message)
				}
				return "", fmt.Errorf("agent ended with status %q", event.Turn.Status)
			}
			if strings.TrimSpace(text) == "" {
				return "", fmt.Errorf("Codex returned no agent response")
			}
			return text, nil
		}
	}
}

// Model capabilities come from Codex, including model-specific reasoning levels.
type Model struct {
	Model                     string                  `json:"model"`
	DisplayName               string                  `json:"displayName"`
	Hidden                    bool                    `json:"hidden"`
	IsDefault                 bool                    `json:"isDefault"`
	DefaultReasoningEffort    string                  `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []ReasoningEffortOption `json:"supportedReasoningEfforts"`
}
type ReasoningEffortOption struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

func (m Model) SupportsLow() bool {
	for _, option := range m.SupportedReasoningEfforts {
		if option.ReasoningEffort == "low" {
			return true
		}
	}
	return false
}
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	var models []Model
	_, err := c.Run(ctx, Input{ListModels: true, OnModels: func(result []Model) { models = result }})
	return models, err
}
