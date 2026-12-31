package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

func Test_MissingTranslationUnits(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                []string
	}{
		{"unchanged", "first\n\nsecond", "first\n\nsecond", nil},
		{"edit", "first\n\nsecond", "first edited\n\nsecond", []string{"first edited"}},
		{"separate edits", "a\n\nb\n\nc", "A\n\nb\n\nC", []string{"A", "C"}},
		{"insert", "a\n\nb", "new\n\na\n\nb", []string{"new"}},
		{"delete", "a\n\nb", "b", nil},
		{"duplicate", "a", "a\n\na", nil},
		{"merge", "a\n\nb", "a\nb", []string{"a\nb"}},
		{"split", "a\nb", "a\n\nb", []string{"a", "b"}},
		{"append line", "既訳", "既訳\n新規行", []string{"既訳\n新規行"}},
		{"insert line", "既訳一\n既訳二", "既訳一\n追加\n既訳二", []string{"既訳一\n追加\n既訳二"}},
		{"edit line", "既訳一\n既訳二", "既訳一\n変更", []string{"既訳一\n変更"}},
		{"blank line", "既訳", "既訳\n", nil},
		{"line endings", "a\r\n\r\nb", "a\n\nb", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &translationCache{}
			for _, unit := range translation.GroupUnits(translation.Units(tc.before)) {
				cache.remember("file:///a.md", "English", unit.Text, "cached")
			}
			_, missing := cache.selectUnits("file:///a.md", "English", tc.after)
			var got []string
			for _, p := range missing {
				got = append(got, p.Text)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	p := translation.Units("\r\n日本語\r\n😀!\r\n\r\nnext")[0]
	if p.Range != (translation.Range{Start: translation.Position{Line: 1, Character: 0}, End: translation.Position{Line: 1, Character: 3}}) {
		t.Fatalf("UTF-16 range: %+v", p.Range)
	}
}

func Test_AutoTranslationKeepsOneTargetAcrossViewports(t *testing.T) {
	var input, output bytes.Buffer
	const uri = "file:///auto.md"
	const source = `Hidden first.\n\n日本語の文章です。\n\nEnglish visible.\n\nHidden last.`
	visibleRequest := func(id, start, end int) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"honnyaku/translateVisible","params":{"textDocument":{"uri":"%s","version":1,"text":"%s"},"startLine":%d,"endLine":%d}}`, id, uri, source, start, end)
	}
	messages := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"targetLanguage":"auto:ja"}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"` + uri + `","languageId":"markdown","version":1,"text":"` + source + `"}}}`,
		visibleRequest(2, 2, 5), visibleRequest(3, 2, 5), visibleRequest(4, 6, 7),
	}
	for _, message := range messages {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	cache := &translationCache{}
	cache.remember(uri, "ja", "日本語の文章です。", "fixed-target cache")
	calls := 0
	code, err := serveWithCache(&input, &output, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		var params translation.Params
		if err := json.Unmarshal([]byte(in.Text), &params); err != nil {
			t.Fatal(err)
		}
		if params.TargetLanguage != "auto:ja" {
			t.Fatalf("target policy = %q", params.TargetLanguage)
		}
		if calls == 1 {
			want := []translation.Line{{Line: 2, Text: "日本語の文章です。"}, {Line: 4, Text: "English visible."}}
			if params.ResolvedTargetLanguage != "" || !reflect.DeepEqual(params.Lines, want) ||
				!strings.Contains(in.Instructions, "use one language for all input blocks") {
				t.Fatalf("initial request: %+v", params)
			}
			return `{"targetLanguage":"en","lines":[{"line":2,"character":0,"text":"A Japanese sentence."},{"line":4,"character":0,"text":"English visible."}]}`, nil
		}
		if params.ResolvedTargetLanguage != "en" || !reflect.DeepEqual(params.Lines, []translation.Line{{Line: 6, Text: "Hidden last."}}) {
			t.Fatalf("next viewport: %+v", params)
		}
		return `{"lines":[{"line":6,"character":0,"text":"Hidden last."}]}`, nil
	}, cache)
	if err != nil || code != 0 || calls != 2 {
		t.Fatalf("serve = %d, %v, calls=%d", code, err, calls)
	}
	if cache.autoTargets[cacheKey(uri, "auto:ja")] != "en" || cache.entries(uri, "auto:ja")["日本語の文章です。"] != "A Japanese sentence." ||
		cache.entries(uri, "ja")["日本語の文章です。"] != "fixed-target cache" ||
		strings.Contains(output.String(), "fixed-target cache") || !strings.Contains(output.String(), `"resolvedTargetLanguage":"en"`) {
		t.Fatal("Auto must retain its resolved target and separate cache")
	}
}

func Test_AutoRestoresTheSourceTargetWithItsCache(t *testing.T) {
	var input, output bytes.Buffer
	const uri = "file:///restored.md"
	messages := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"initializationOptions":{"targetLanguage":"auto:ja","initialTranslations":[` +
			`{"uri":"` + uri + `","targetLanguage":"auto:ja","resolvedTargetLanguage":"ja","translations":[{"sourceText":"Old target","text":"old"}]},` +
			`{"uri":"` + uri + `","targetLanguage":"auto:ja","resolvedTargetLanguage":"en","translations":[{"sourceText":"日本語","text":"Japanese"}]}]}}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"` + uri + `","languageId":"markdown","version":1,"text":"日本語\n\nMore text"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"honnyaku/translateVisible","params":{"textDocument":{"uri":"` + uri + `","version":1,"text":"日本語\n\nMore text"},"startLine":0,"endLine":3}}`,
	}
	for _, message := range messages {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(message), message)
	}
	cache := &translationCache{}
	calls := 0
	code, err := serveWithCache(&input, &output, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		var params translation.Params
		if err := json.Unmarshal([]byte(in.Text), &params); err != nil {
			t.Fatal(err)
		}
		if params.ResolvedTargetLanguage != "en" || !reflect.DeepEqual(params.Lines, []translation.Line{{Line: 2, Text: "More text"}}) {
			t.Fatalf("restored request: %+v", params)
		}
		return `{"lines":[{"line":2,"character":0,"text":"More text"}]}`, nil
	}, cache)
	if err != nil || code != 0 || calls != 1 || cache.entries(uri, "auto:ja")["Old target"] != "" {
		t.Fatalf("restore = %d, %v, calls=%d", code, err, calls)
	}
	cache.clear(cacheKey(uri, "auto:ja"))
	if cache.autoTargets[cacheKey(uri, "auto:ja")] != "" {
		t.Fatal("retranslation must clear the previous automatic target")
	}
}

func Test_RangeProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, selection string
		want            []string
		invalid         bool
	}{
		{"omitted", "", []string{"code // hello"}, false},
		{"empty", `,"ranges":[]`, nil, false},
		{"comment", `,"ranges":[{"start":{"line":0,"character":5},"end":{"line":0,"character":13}}]`, []string{"// hello"}, false},
		{"invalid", `,"ranges":[{"start":{"line":0,"character":5},"end":{"line":0,"character":99}}]`, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input, output bytes.Buffer
			messages := []string{
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
				`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///a.go","languageId":"go","version":1,"text":"code // hello"}}}`,
				`{"jsonrpc":"2.0","id":2,"method":"honnyaku/translateVisible","params":{"textDocument":{"uri":"file:///a.go","version":1,"text":"code // hello"},"startLine":0,"endLine":1` + tc.selection + `}}`,
			}
			for _, m := range messages {
				fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(m), m)
			}
			var got []string
			cache := &translationCache{}
			if tc.name == "comment" || tc.name == "empty" {
				cache.remember("file:///a.go", "English", "code // hello", "cached whole line")
			}
			code, err := serveWithCache(&input, &output, func(_ context.Context, in codex.Input) (string, error) {
				var params translation.Params
				if err := json.Unmarshal([]byte(in.Text), &params); err != nil {
					t.Fatal(err)
				}
				for _, line := range params.Lines {
					got = append(got, line.Text)
				}
				data, err := json.Marshal(map[string]any{"lines": params.Lines})
				if err != nil {
					t.Fatal(err)
				}
				return string(data), nil
			}, cache)
			if code != 0 || err != nil {
				t.Fatalf("serve = %d, %v", code, err)
			}
			if (tc.name == "comment" || tc.name == "empty") && strings.Contains(output.String(), "cached whole line") {
				t.Fatal("cached text outside requested ranges leaked")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("translated %v, want %v", got, tc.want)
			}
			if strings.Contains(output.String(), `"code":-32602`) != tc.invalid {
				t.Fatalf("responses: %s", output.String())
			}
		})
	}
}

func Test_RedistributedBlockCacheInvalidatesTogether(t *testing.T) {
	cache := &translationCache{}
	cache.importTranslation("file:///a", "ja", "first\nsecond", "全文の訳\n")
	cached, missing := cache.selectUnits("file:///a", "ja", "first\nsecond")
	if len(cached) != 1 || len(missing) != 0 || cached[0].Text != "全文の訳\n" {
		t.Fatalf("lost block: %+v %+v", cached, missing)
	}
	cached, missing = cache.selectUnits("file:///a", "ja", "first\nchanged")
	if len(cached) != 0 || len(missing) != 1 || missing[0].Text != "first\nchanged" {
		t.Fatalf("stale fragment reused: %+v %+v", cached, missing)
	}
	cached, missing = cache.selectUnits("file:///a", "ja", "first\n\nsecond")
	if len(cached) != 0 || len(missing) != 2 {
		t.Fatalf("redistributed cache split: %+v %+v", cached, missing)
	}
}
