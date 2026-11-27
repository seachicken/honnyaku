package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

func Test_Lifecycle(t *testing.T) {
	var input, output bytes.Buffer
	messages := []string{
		`{"jsonrpc":"2.0","id":"1","method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`,
		`{"jsonrpc":"2.0","method":"exit"}`,
	}
	for _, message := range messages {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	code, err := serveWithAgent(&input, &output, func(_ context.Context, input agentInput) (string, error) {
		t.Fatal("unexpected inference")
		return "", nil
	})
	if err != nil || code != 0 {
		t.Fatalf("serve = %d, %v", code, err)
	}
	reader := bufio.NewReader(&output)
	for i, want := range []string{
		`{"jsonrpc":"2.0","id":"1","result":{"capabilities":{"experimental":{"honnyakuThreadResponses":true,"honnyakuTranslationInstructions":true,"honnyakuCacheDeletion":true,"honnyakuRangeTranslation":true,"honnyakuModelSelection":true,"honnyakuModelCatalog":true,"honnyakuViewportTranslation":true},"textDocumentSync":{"openClose":true,"change":1}},"serverInfo":{"name":"Honnyaku"}}}`,
		`{"jsonrpc":"2.0","id":2,"result":null}`,
	} {
		body, err := readMessage(reader)
		if err != nil {
			t.Fatal(err)
		}
		var gotValue, wantValue any
		if err := json.Unmarshal(body, &gotValue); err != nil {
			t.Fatal(err)
		}
		json.Unmarshal([]byte(want), &wantValue)
		gotJSON, _ := json.Marshal(gotValue)
		wantJSON, _ := json.Marshal(wantValue)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("response %d: got %s, want %s", i, gotJSON, wantJSON)
		}
	}
	if reader.Buffered() != 0 || output.Len() != 0 {
		t.Fatal("unexpected response to notification")
	}
}

func Test_ExitWithoutShutdown(t *testing.T) {
	message := `{"jsonrpc":"2.0","method":"exit"}`
	input := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(message), message)
	code, err := serve(bytes.NewBufferString(input), &bytes.Buffer{})
	if code != 1 || err != nil {
		t.Fatalf("serve = %d, %v; want 1, nil", code, err)
	}
}

func Test_Framing(t *testing.T) {
	for _, input := range []string{
		"\r\n", "Content-Length: -1\r\n\r\n", "Content-Length: 4\r\n\r\n{}",
		"Content-Length: 999999999\r\n\r\n",
	} {
		if _, err := readMessage(bufio.NewReader(bytes.NewBufferString(input))); err == nil {
			t.Errorf("expected error for %q", input)
		}
	}
}

func Test_VisibleTranslationLSP(t *testing.T) {
	var input, output bytes.Buffer
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"targetLanguage":"French","model":"  test-model  "}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.md","languageId":"markdown","version":1,"text":"unchanged\n\nold"}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":2},"contentChanges":[{"text":"unchanged\n\n日本語😀\n\n追加"}]}}`,
		translateSnapshot(2, "unchanged\n\n日本語😀\n\n追加"),
	} {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	calls := 0
	code, err := serveWithAgent(&input, &output, func(_ context.Context, input agentInput) (string, error) {
		calls++
		effort := "medium"
		input.OnReasoningEffort(&effort)
		if input.Model != "test-model" {
			t.Fatalf("unexpected model: %q", input.Model)
		}
		if input.DocumentURI != "file:///a.md" {
			t.Fatalf("unexpected document URI: %q", input.DocumentURI)
		}
		var params translationParams
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(params, translationParams{Lines: []translationLine{{Line: 0, Text: "unchanged"}, {Line: 2, Text: "日本語😀"}, {Line: 4, Text: "追加"}}, TargetLanguage: "French"}) {
			t.Fatalf("unexpected translation input: %+v", params)
		}
		return translationReply(t, input, []string{"same", "translated", "added"}), nil
	})
	if code != 0 || err != nil || calls != 1 {
		t.Fatalf("code=%d err=%v calls=%d", code, err, calls)
	}
	reader := bufio.NewReader(&output)
	if _, err := readMessage(reader); err != nil {
		t.Fatal(err)
	} // initialize
	body, err := readMessage(reader)
	if err != nil {
		t.Fatal(err)
	}
	var pending notification[translationUpdate]
	if err := json.Unmarshal(body, &pending); err != nil || !pending.Params.Pending || len(pending.Params.Translations) != 3 {
		t.Fatalf("missing progress: %s", body)
	}
	body, err = readMessage(reader)
	if err != nil {
		t.Fatal(err)
	}
	var effortNotification notification[reasoningEffortUpdate]
	if err := json.Unmarshal(body, &effortNotification); err != nil {
		t.Fatal(err)
	}
	if effortNotification.Method != "honnyaku/reasoningEffort" || effortNotification.Params.URI != "file:///a.md" || effortNotification.Params.ReasoningEffort == nil || *effortNotification.Params.ReasoningEffort != "medium" {
		t.Fatalf("unexpected effort notification: %s", body)
	}
	body, err = readMessage(reader)
	if err != nil {
		t.Fatal(err)
	}
	var got notification[translationUpdate]
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	want := notification[translationUpdate]{
		JSONRPC: "2.0",
		Method:  "honnyaku/translations",
		Params: translationUpdate{
			URI: "file:///a.md", Version: 2, TargetLanguage: "French",
			Translations: []unitTranslation{
				{Range: textRange{position{0, 0}, position{0, 9}}, SourceText: "unchanged", Text: "same"},
				{Range: textRange{position{2, 0}, position{2, 5}}, SourceText: "日本語😀", Text: "translated"},
				{Range: textRange{position{4, 0}, position{4, 2}}, SourceText: "追加", Text: "added"},
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	body, err = readMessage(reader)
	if err != nil {
		t.Fatal(err)
	}
	var reply response
	if err := json.Unmarshal(body, &reply); err != nil || reply.Error != nil || string(reply.Result) != "null" {
		t.Fatalf("request was not acknowledged: %s", body)
	}
	if _, err := readMessage(reader); err != io.EOF {
		t.Fatalf("unexpected extra message: %v", err)
	}
}

func Test_ModelCatalogSelectionAndRecovery(t *testing.T) {
	low := []reasoningEffortOption{{ReasoningEffort: "low"}}
	for _, tt := range []struct {
		name     string
		selected string
		models   []codexModel
		failures int
		want     string
	}{
		{"default", "", []codexModel{{Model: "fallback", SupportedReasoningEfforts: low}, {Model: "default", IsDefault: true, SupportedReasoningEfforts: low}}, 0, "default"},
		{"eligible fallback", "", []codexModel{{Model: "unsupported", IsDefault: true}, {Model: "fallback", SupportedReasoningEfforts: low}}, 0, "fallback"},
		{"explicit recovery", "chosen", []codexModel{{Model: "chosen", SupportedReasoningEfforts: low}}, 2, "chosen"},
		{"omitted recovery", "", []codexModel{{Model: "default", IsDefault: true, SupportedReasoningEfforts: low}}, 2, "default"},
		{"invalid explicit", "missing", []codexModel{{Model: "default", IsDefault: true, SupportedReasoningEfforts: low}}, 0, ""},
		{"no eligible model", "", []codexModel{{Model: "unsupported", IsDefault: true}}, 0, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var input, output bytes.Buffer
			messages := []string{
				fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"model":%q}}}`, tt.selected),
				`{"jsonrpc":"2.0","method":"initialized"}`,
				`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.md","languageId":"markdown","version":1,"text":"old"}}}`,
				`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":2},"contentChanges":[{"text":"new"}]}}`,
			}
			// A failed request must not cache a failure; the next request must retry.
			for i := 0; i < 3; i++ {
				messages = append(messages, translateSnapshot(2, "new"))
			}
			for _, message := range messages {
				fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
			}
			catalogCalls, runs := 0, 0
			code, err := serveWithAgent(&input, &output, func(_ context.Context, input agentInput) (string, error) {
				runs++
				if input.Model != tt.want || tt.want == "" {
					t.Fatalf("unexpected selected model %q", input.Model)
				}
				return translationReply(t, input, []string{"translated"}), nil
			}, func(context.Context) ([]codexModel, error) {
				catalogCalls++
				if catalogCalls <= tt.failures {
					return nil, fmt.Errorf("temporary catalog failure")
				}
				return tt.models, nil
			})
			wantRuns := 1
			if tt.want == "" {
				wantRuns = 0
			}
			if code != 0 || err != nil || runs != wantRuns || catalogCalls != tt.failures+1 {
				t.Fatalf("code=%d err=%v runs=%d catalogCalls=%d", code, err, runs, catalogCalls)
			}
		})
	}
}

func Test_AppendLineRetranslatesBlockInSameConversation(t *testing.T) {
	var input, output bytes.Buffer
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.md","languageId":"markdown","version":1,"text":"元の行"}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":2},"contentChanges":[{"text":"翻訳する行"}]}}`,
		translateSnapshot(2, "翻訳する行"),
		`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":3},"contentChanges":[{"text":"翻訳する行\n追加の行"}]}}`,
		translateSnapshot(3, "翻訳する行\n追加の行"),
		`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":4},"contentChanges":[{"text":"翻訳する行\n\n追加の行\n"}]}}`,
		translateSnapshot(4, "翻訳する行\n\n追加の行\n"),
	} {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	var calls []translationParams
	code, err := serveWithAgent(&input, &output, func(_ context.Context, request agentInput) (string, error) {
		var params translationParams
		if err := json.Unmarshal([]byte(request.Text), &params); err != nil {
			t.Fatal(err)
		}
		if request.DocumentURI != "file:///a.md" {
			t.Fatalf("lost file conversation: %q", request.DocumentURI)
		}
		calls = append(calls, params)
		return translationReply(t, request, []string{strings.Repeat("translated\n", strings.Count(params.Lines[0].Text, "\n")) + "translated"}), nil
	})
	if err != nil || code != 0 {
		t.Fatalf("serve = %d, %v", code, err)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %+v", calls)
	}
	if !reflect.DeepEqual(calls[0].Lines, []translationLine{{Line: 0, Text: "翻訳する行"}}) || !reflect.DeepEqual(calls[1].Lines, []translationLine{{Line: 0, Text: "翻訳する行\n追加の行"}}) {
		t.Fatalf("block was not retranslated: %+v", calls)
	}
	encoded, err := json.Marshal(calls[1])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["lines"] == nil || fields["targetLanguage"] == nil {
		t.Fatalf("unexpected prompt fields: %s", encoded)
	}
}

func Test_VisibleRequestsReuseWholeBlocksAndRetranslateEdits(t *testing.T) {
	var calls [][]translationLine
	run := func(_ context.Context, request agentInput) (string, error) {
		if request.DocumentURI != "file:///a.md" {
			t.Fatal("file conversation lost")
		}
		var params translationParams
		if err := json.Unmarshal([]byte(request.Text), &params); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, params.Lines)
		var translations []string
		for _, line := range params.Lines {
			translations = append(translations, strings.ToUpper(line.Text))
		}
		return translationReply(t, request, translations), nil
	}
	updates := runCacheSession(t, &translationCache{}, run, initializeEnglish, openUnchanged,
		translateUnchanged, translateUnchanged,
		`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"file:///a.md","version":2},"contentChanges":[{"text":"already\nuntouched\nadded"}]}}`,
		translateSnapshot(2, "already\nuntouched\nadded"))
	if !reflect.DeepEqual(calls, [][]translationLine{{{Line: 0, Text: "already\nuntouched"}}, {{Line: 0, Text: "already\nuntouched\nadded"}}}) {
		t.Fatalf("unexpected inference: %+v", calls)
	}
	if !updates[0].Pending || len(updates[0].Translations) != 1 {
		t.Fatal("missing initial progress")
	}
	if !updates[3].Pending || len(updates[3].Translations) != 1 || updates[3].Translations[0].SourceText != "already\nuntouched\nadded" {
		t.Fatal("cached lines included in progress")
	}
	last := updates[len(updates)-1]
	if last.Pending || len(last.Translations) != 1 {
		t.Fatalf("missing cached results: %+v", last)
	}
}

func Test_ClientRestoresResultsIntoNewServerWithoutInferenceOnOpen(t *testing.T) {
	calls := 0
	saved := runCacheSession(t, &translationCache{}, func(_ context.Context, input agentInput) (string, error) {
		calls++
		return translationReply(t, input, []string{"訳文の前半\n訳文の後半"}), nil
	}, initializeEnglish, openUnchanged, translateUnchanged)
	if calls != 1 {
		t.Fatalf("runs = %d", calls)
	}
	initialParams, err := json.Marshal(map[string]any{"initializationOptions": map[string]any{"initialTranslations": saved}})
	if err != nil {
		t.Fatal(err)
	}
	initialized, err := json.Marshal(request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize", Params: initialParams})
	if err != nil {
		t.Fatal(err)
	}
	updates := runCacheSession(t, &translationCache{}, func(_ context.Context, input agentInput) (string, error) {
		t.Fatal("client-supplied cached results must not invoke inference")
		return "", nil
	}, string(initialized), openUnchanged, translateUnchanged)
	if len(updates) != 2 || !updates[0].Restored || len(updates[0].Translations) != 1 {
		t.Fatalf("restore = %+v", updates)
	}
	if updates[0].Translations[0].Text != "訳文の前半\n訳文の後半" {
		t.Fatal("empty translation lost")
	}
	// With no client-supplied state, another process has no saved results to read.
	calls = 0
	runCacheSession(t, &translationCache{}, func(_ context.Context, input agentInput) (string, error) {
		calls++
		return translationReply(t, input, []string{"訳文の前半\n訳文の後半"}), nil
	}, initializeEnglish, openUnchanged, translateUnchanged)
	if calls != 1 {
		t.Fatal("server cache unexpectedly shared across process lifetimes")
	}
}

func Test_OnlySuccessfulTranslationsAreCachedAndFailuresRetryOnRequest(t *testing.T) {
	calls := 0
	updates := runCacheSession(t, &translationCache{}, func(_ context.Context, input agentInput) (string, error) {
		calls++
		if calls == 1 {
			return "", fmt.Errorf("temporary failure")
		}
		return translationReply(t, input, []string{"one\ntwo"}), nil
	}, initializeEnglish, openUnchanged, translateUnchanged, translateUnchanged, translateUnchanged)
	if calls != 2 {
		t.Fatalf("runs = %d", calls)
	}
	if updates[1].Translations[0].Error == "" || updates[len(updates)-1].Translations[0].Error != "" {
		t.Fatal("failure retry failed")
	}
}

func Test_LegacyInitializationImportsTranslationsWithoutOverwritingNewerCache(t *testing.T) {
	cache := &translationCache{}
	cache.remember("file:///a.md", "English", "already", "newer")
	updates := runCacheSession(t, cache, func(_ context.Context, input agentInput) (string, error) {
		t.Fatal("migrated results must not invoke the agent")
		return "", nil
	}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"initialTranslations":[{"uri":"file:/a.md","targetLanguage":"English","translations":[{"sourceText":"already","text":"old"},{"sourceText":"untouched","text":"migrated"}]}]}}}`,
		strings.Replace(openUnchanged, `already\nuntouched`, `already\n\nuntouched`, 1), translateSnapshot(1, "already\n\nuntouched"))
	if len(updates) != 2 || updates[0].Translations[0].Text != "newer" || updates[0].Translations[1].Text != "migrated" {
		t.Fatalf("migration = %+v", updates)
	}

}

func Test_CacheIsSeparatedByFileAndTargetLanguage(t *testing.T) {
	cache := &translationCache{}
	cache.remember("file:///a.md", "English", "source", "translation")
	if _, missing := cache.selectUnits("file:/a.md", "English", "source"); len(missing) != 0 {
		t.Fatal("equivalent URI not reused")
	}
	for _, tc := range []struct{ uri, language string }{{"file:///b.md", "English"}, {"file:///a.md", "French"}} {
		if _, missing := cache.selectUnits(tc.uri, tc.language, "source"); len(missing) != 1 {
			t.Fatal("cache leaked between file or language")
		}
	}
}

func Test_LatestLegacyResultWinsAndFailedOrPendingResultsDoNotBecomeCached(t *testing.T) {
	cache := &translationCache{}
	updates := runCacheSession(t, cache, func(_ context.Context, input agentInput) (string, error) {
		t.Fatal("initialization and open must not run inference")
		return "", nil
	}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"initialTranslations":[{"uri":"file:///a.md","targetLanguage":"English","translations":[{"sourceText":"already","text":"old"}]},{"uri":"file:///a.md","targetLanguage":"English","translations":[{"sourceText":"already","text":"latest"},{"sourceText":"untouched","error":"failed"}]},{"uri":"file:///a.md","targetLanguage":"English","pending":true,"translations":[{"sourceText":"untouched","text":""}]}]}}}`,
		strings.Replace(openUnchanged, `already\nuntouched`, `already\n\nuntouched`, 1))
	if len(updates) != 1 || len(updates[0].Translations) != 1 || updates[0].Translations[0].Text != "latest" {
		t.Fatalf("migration = %+v", updates)
	}
	_, missing := cache.selectUnits("file:///a.md", "English", "already\n\nuntouched")
	if len(missing) != 1 || missing[0].Text != "untouched" {
		t.Fatalf("failed or pending result cached: %+v", missing)
	}
}

func Test_LegacyParagraphCacheInvalidatesWhenExtended(t *testing.T) {
	cache := &translationCache{}
	cache.importTranslation("file:///a.md", "English", "first\nsecond", "paragraph")
	cached, missing := cache.selectUnits("file:///a.md", "English", "first\nsecond\nthird")
	if len(cached) != 0 || len(missing) != 1 || missing[0].Text != "first\nsecond\nthird" {
		t.Fatalf("cached=%+v missing=%+v", cached, missing)
	}
}

func Test_ViewportTranslationIncludesWholeIntersectingBlocks(t *testing.T) {
	var calls [][]translationLine
	run := func(_ context.Context, request agentInput) (string, error) {
		var params translationParams
		if err := json.Unmarshal([]byte(request.Text), &params); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, params.Lines)
		var texts []string
		for _, line := range params.Lines {
			texts = append(texts, strings.ToUpper(line.Text))
		}
		return translationReply(t, request, texts), nil
	}
	request := func(id, version, start, end int, text string) string {
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "honnyaku/translateVisible", "params": map[string]any{
			"textDocument": map[string]any{"uri": "file:///a.md", "version": version, "text": text}, "startLine": start, "endLine": end,
		}})
		return string(data)
	}
	updates := runCacheSession(t, &translationCache{}, run,
		initializeEnglish,
		openUnchanged, saveNotification,
		request(2, 1, 1, 2, "already\nuntouched"), // viewport starts in the middle of the block
		request(3, 1, 0, 1, "already\nuntouched"),
		request(4, 1, 0, 2, "already\nuntouched"),
		request(5, 2, 0, 1, "edited\nuntouched"),
		request(6, 1, 0, 2, "already\nuntouched"), // stale snapshot must not replace v2
		saveNotification,
	)
	if !reflect.DeepEqual(calls, [][]translationLine{{{Line: 0, Text: "already\nuntouched"}}, {{Line: 0, Text: "edited\nuntouched"}}}) {
		t.Fatalf("calls: %+v", calls)
	}
	var completed []translationUpdate
	for _, update := range updates {
		if !update.Pending {
			completed = append(completed, update)
		}
	}
	if len(completed) != 4 {
		t.Fatalf("unexpected completions: %+v", completed)
	}
	if got := completed[1].Translations; len(got) != 1 || got[0].Range.End.Line != 1 {
		t.Fatalf("cached lines or source ranges lost: %+v", got)
	}
	if got := completed[3]; got.Version != 2 || len(got.Translations) != 1 || got.Translations[0].Text != "EDITED\nUNTOUCHED" {
		t.Fatalf("edited snapshot: %+v", got)
	}
}

func Test_ViewportTranslationRejectsInvalidWindows(t *testing.T) {
	for _, window := range []string{`"startLine":-1,"endLine":2`, `"startLine":2,"endLine":2`, `"startLine":4,"endLine":1`} {
		runCacheSession(t, &translationCache{}, func(_ context.Context, input agentInput) (string, error) {
			t.Fatal("invalid window invoked inference")
			return "", nil
		},
			initializeEnglish, openUnchanged,
			`{"jsonrpc":"2.0","id":2,"method":"honnyaku/translateVisible","params":{"textDocument":{"uri":"file:///a.md","version":1,"text":"already\nuntouched"},`+window+`}}`)
	}
}

func Test_ClearTranslationCache(t *testing.T) {
	var input, output bytes.Buffer
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"targetLanguage":"English","initialTranslations":[{"uri":"file:///a.md","targetLanguage":"English","translations":[{"sourceText":"source","text":"old"}]},{"uri":"file:///a.md","targetLanguage":"French","translations":[{"sourceText":"source","text":"fr"}]},{"uri":"file:///b.md","targetLanguage":"English","translations":[{"sourceText":"source","text":"other"}]}]}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.md","languageId":"markdown","version":1,"text":"source"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"honnyaku/clearTranslationCache","params":{"uri":"file:/a.md","targetLanguage":"French"}}`,
		translateSnapshot(1, "source"),
		`{"jsonrpc":"2.0","id":3,"method":"honnyaku/clearTranslationCache","params":{"uri":"file:/a.md","targetLanguage":"English"}}`,
		translateSnapshot(1, "source"),
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///b.md","languageId":"markdown","version":1,"text":"source"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"honnyaku/translateVisible","params":{"textDocument":{"uri":"file:///b.md","version":1,"text":"source"},"startLine":0,"endLine":1}}`,
		`{"jsonrpc":"2.0","id":5,"method":"honnyaku/clearTranslationCache","params":{"uri":"file:///a.md"}}`,
	} {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	calls := 0
	_, err := serveWithAgent(&input, &output, func(_ context.Context, in agentInput) (string, error) {
		calls++
		if in.DocumentURI != "file:///a.md" {
			t.Fatalf("unexpected document: %s", in.DocumentURI)
		}
		return translationReply(t, in, []string{"new"}), nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("serve error = %v, calls = %d", err, calls)
	}
	if !strings.Contains(output.String(), `"text":"new"`) || !strings.Contains(output.String(), `"text":"other"`) ||
		!strings.Contains(output.String(), `"code":-32602`) {
		t.Fatalf("unexpected output: %s", &output)
	}
}

func Test_ServerStreamsValidatedLinesButDoesNotCacheFailedResponse(t *testing.T) {
	cache := &translationCache{}
	updates := runCacheSession(t, cache, func(_ context.Context, input agentInput) (string, error) {
		if input.OnTextDelta != nil {
			input.OnTextDelta(`{"lines":[{"line":0,"character":0,"text":"first\nsecond"},`)
		}
		return "", context.DeadlineExceeded
	}, initializeEnglish, openUnchanged, translateUnchanged)
	if len(updates) != 3 || !updates[0].Pending || !updates[1].Partial || updates[1].Translations[0].Text != "first\nsecond" || updates[2].Partial || updates[2].Translations[0].Error == "" {
		t.Fatalf("unexpected updates: %+v", updates)
	}
	if len(cache.entries("file:///a.md", "English")) != 0 {
		t.Fatal("failed turn cached")
	}
}

func runCacheSession(t *testing.T, cache *translationCache, run agent, messages ...string) []translationUpdate {
	t.Helper()
	var input, output bytes.Buffer
	for _, message := range messages {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	code, err := serveWithCache(&input, &output, run, cache)
	if err != nil || code != 0 {
		t.Fatalf("serve = %d, %v", code, err)
	}
	var updates []translationUpdate
	reader := bufio.NewReader(&output)
	for {
		body, err := readMessage(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var result notification[translationUpdate]
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		if result.Method == "honnyaku/translations" {
			updates = append(updates, result.Params)
		}
	}
	return updates
}

const initializeEnglish = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
const openUnchanged = `{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.md","languageId":"markdown","version":1,"text":"already\nuntouched"}}}`
const saveNotification = `{"jsonrpc":"2.0","method":"textDocument/didSave","params":{"textDocument":{"uri":"file:///a.md"}}}`

var translateUnchanged = translateSnapshot(1, "already\nuntouched")

func translateSnapshot(version int, text string) string {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 100 + version, "method": "honnyaku/translateVisible", "params": map[string]any{
		"textDocument": map[string]any{"uri": "file:///a.md", "version": version, "text": text},
		"startLine":    0, "endLine": len(strings.Split(text, "\n")),
	}})
	return string(data)
}

func Test_InvalidLayoutStopsUntilSourceChangesOrRetranslate(t *testing.T) {
	for _, ranged := range []bool{false, true} {
		t.Run(fmt.Sprint(ranged), func(t *testing.T) {
			request := func(version, start, end int, text string) string {
				var m map[string]any
				json.Unmarshal([]byte(translateSnapshot(version, text)), &m)
				p := m["params"].(map[string]any)
				p["startLine"], p["endLine"] = start, end
				if ranged {
					p["ranges"] = []textRange{{position{0, 0}, position{1, len(strings.Split(text, "\n")[1])}}}
				}
				b, _ := json.Marshal(m)
				return string(b)
			}
			calls := 0
			cache := &translationCache{}
			runCacheSession(t, cache, func(_ context.Context, in agentInput) (string, error) {
				calls++
				return translationReply(t, in, []string{"collapsed"}), nil
			}, initializeEnglish, openUnchanged,
				request(1, 0, 1, "already\nuntouched"),
				request(1, 1, 2, "already\nuntouched"),
				request(2, 0, 2, "edited\nuntouched"),
				request(2, 1, 2, "edited\nuntouched"),
				`{"jsonrpc":"2.0","id":99,"method":"honnyaku/clearTranslationCache","params":{"uri":"file:///a.md","targetLanguage":"English"}}`,
				request(2, 0, 2, "edited\nuntouched"),
			)
			if calls != 6 {
				t.Fatalf("expected two attempts each for original, edit, manual retranslation; got %d", calls)
			}
			if len(cache.entries("file:///a.md", "English")) != 0 {
				t.Fatal("invalid output cached as success")
			}
			if cache.failed("file:///other.md", "English", "edited\nuntouched") != "" || cache.failed("file:///a.md", "French", "edited\nuntouched") != "" {
				t.Fatal("failure leaked across files/languages")
			}
		})
	}
}

func TestReadThreadResponses(t *testing.T) {
	var requests bytes.Buffer
	reply := `{"id":1,"result":{"thread":{"id":"selected","turns":[{"items":[{"type":"userMessage","text":"prompt"},{"type":"agentMessage","text":"one"},{"type":"commandExecution","text":"output"}]},{"items":[{"type":"agentMessage","text":"two"}]}]}}}`
	client := codexClient{initialized: true, encoder: json.NewEncoder(&requests), decoder: json.NewDecoder(strings.NewReader(reply))}
	var messages []string
	_, err := client.exchange(agentInput{ReadThreadID: "selected", OnResponses: func(result []string) { messages = result }})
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

func Test_ChangingTranslationInstructionsInvalidatesCache(t *testing.T) {
	const text = "first\n\nsecond"
	const instructions = "Translate quoted passages."
	request := func(id, start, end int, instruction string, force bool) string {
		var message map[string]any
		if err := json.Unmarshal([]byte(translateSnapshot(1, text)), &message); err != nil {
			t.Fatal(err)
		}
		message["id"] = id
		params := message["params"].(map[string]any)
		params["startLine"], params["endLine"] = start, end
		params["instructions"], params["force"] = instruction, force
		data, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var calls []translationParams
	run := func(_ context.Context, input agentInput) (string, error) {
		var params translationParams
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, params)
		var texts []string
		for _, line := range params.Lines {
			texts = append(texts, strings.ToUpper(line.Text))
		}
		return translationReply(t, input, texts), nil
	}
	updates := runCacheSession(t, &translationCache{}, run, initializeEnglish, openUnchanged,
		request(2, 0, 3, "", false),
		request(3, 0, 3, instructions, false),
		request(4, 0, 3, instructions, false),
		request(5, 2, 3, instructions, true),
		request(6, 0, 3, "", false),
		request(7, 0, 1, instructions, false),
	)
	if len(calls) != 5 || calls[0].Instructions != "" || calls[1].Instructions != instructions ||
		len(calls[1].Lines) != 2 || calls[2].Instructions != instructions ||
		len(calls[2].Lines) != 1 || calls[2].Lines[0].Text != "second" ||
		calls[3].Instructions != "" || len(calls[3].Lines) != 2 ||
		calls[4].Instructions != instructions || len(calls[4].Lines) != 1 || calls[4].Lines[0].Text != "first" {
		t.Fatalf("unexpected requests to agent: %+v", calls)
	}
	if last := updates[len(updates)-1]; last.InstructionKey == "" || len(last.Translations) != 1 {
		t.Fatalf("previous instruction results leaked into current cache: %+v", last)
	}
	if updates[len(updates)-3].InstructionKey != "" {
		t.Fatalf("unexpected instruction keys: %+v", updates)
	}
}
