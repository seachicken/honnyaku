package translation

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/seachicken/honnyaku/internal/codex"
)

func Test_RangedTranslationUnits(t *testing.T) {
	source := "😀 code // hello\n/* first\nsecond */ code"
	ranges := []Range{{Position{0, 8}, Position{0, 16}}, {Position{1, 0}, Position{2, 9}}}
	if err := ValidateRanges(source, ranges); err != nil {
		t.Fatal(err)
	}
	units := rangedTranslationUnits(source, ranges)
	if len(units) != 3 || units[0].Text != "// hello" || units[0].Range.Start.Character != 8 || units[2].Text != "second */" {
		t.Fatalf("units = %+v", units)
	}
	if len(rangedTranslationUnits(source, []Range{})) != 0 {
		t.Fatal("empty must select nothing")
	}
	for _, r := range []Range{{Position{0, 1}, Position{0, 2}}, {Position{0, 0}, Position{5, 0}}, {Position{1, 2}, Position{0, 2}}} {
		if ValidateRanges(source, []Range{r}) == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
}

func Test_RangedTranslationUnitsCRLF(t *testing.T) {
	source := "a\r\n😀b\r\nc"
	ranges := []Range{{Position{0, 0}, Position{2, 1}}}
	if err := ValidateRanges(source, ranges); err != nil {
		t.Fatal(err)
	}
	want := []Unit{
		{Range: Range{Position{0, 0}, Position{0, 1}}, Text: "a"},
		{Range: Range{Position{1, 0}, Position{1, 3}}, Text: "😀b"},
		{Range: Range{Position{2, 0}, Position{2, 1}}, Text: "c"},
	}
	got := rangedTranslationUnits(source, ranges)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("units = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(got, Units(source)) {
		t.Fatal("ranged units differ from whole-document units")
	}
	for _, p := range []Position{{0, 2}, {1, 4}, {1, 1}} {
		if ValidateRanges(source, []Range{{p, p}}) == nil {
			t.Fatalf("accepted invalid position %+v", p)
		}
	}
}

func Test_NumberedTranslationsMapByPosition(t *testing.T) {
	params := Params{TargetLanguage: "ja", Lines: []Line{
		{Line: 2, Text: "The CLI snapshots Git configuration once during branch discovery instead of"},
		{Line: 3, Text: "starting git config for each remote and branch setting."},
		{Line: 8, Text: "## Results (2026-11-13)"},
		{Line: 8, Character: 30, Text: "comment"},
	}}
	got, err := Translate(context.Background(), params, nil, func(_ context.Context, in codex.Input) (string, error) {
		var received Params
		if err := json.Unmarshal([]byte(in.Text), &received); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(received, params) {
			t.Fatalf("input = %+v", received)
		}
		if in.OnTextDelta != nil {
			t.Fatal("unvalidated streaming enabled")
		}
		return `{"lines":[{"line":8,"character":30,"text":"コメント"},{"line":8,"character":0,"text":"## 結果（2026-11-13）"},{"line":3,"character":0,"text":"設定ごとの起動を省きます。"},{"line":2,"character":0,"text":"CLI は設定を一度取得し、"}]}`, nil
	})
	want := []string{"CLI は設定を一度取得し、", "設定ごとの起動を省きます。", "## 結果（2026-11-13）", "コメント"}
	if err != nil || !reflect.DeepEqual(got.Texts, want) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func Test_AutoChoosesOneTargetInTheFirstTranslationRequest(t *testing.T) {
	params := Params{
		TargetLanguage: AutoTarget("ja"),
		Lines:          []Line{{Line: 0, Text: "日本語の文章です。"}, {Line: 2, Text: "An English sentence."}},
	}
	calls := 0
	result, err := Translate(context.Background(), params, nil, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		var received Params
		if err := json.Unmarshal([]byte(in.Text), &received); err != nil || !reflect.DeepEqual(received, params) {
			t.Fatalf("input = %+v, err=%v", received, err)
		}
		if !strings.Contains(in.Instructions, "use one language for all input blocks") ||
			!reflect.DeepEqual(in.OutputSchema["required"], []string{"targetLanguage", "lines"}) {
			t.Fatalf("missing Auto instructions or schema: %s, %+v", in.Instructions, in.OutputSchema)
		}
		return `{"targetLanguage":"en","lines":[{"line":0,"character":0,"text":"A Japanese sentence."},{"line":2,"character":0,"text":"An English sentence."}]}`, nil
	})
	if err != nil || calls != 1 || result.TargetLanguage != "en" || !reflect.DeepEqual(result.Texts, []string{"A Japanese sentence.", "An English sentence."}) {
		t.Fatalf("got %+v, calls=%d, err=%v", result, calls, err)
	}
	params.ResolvedTargetLanguage = result.TargetLanguage
	result, err = Translate(context.Background(), params, nil, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		var received Params
		if err := json.Unmarshal([]byte(in.Text), &received); err != nil || !reflect.DeepEqual(received, params) ||
			!reflect.DeepEqual(in.OutputSchema["required"], []string{"lines"}) {
			t.Fatalf("resolved input = %+v, err=%v", received, err)
		}
		return `{"lines":[{"line":0,"character":0,"text":"A Japanese sentence."},{"line":2,"character":0,"text":"An English sentence."}]}`, nil
	})
	if err != nil || calls != 2 || result.TargetLanguage != "en" {
		t.Fatalf("got %+v, calls=%d, err=%v", result, calls, err)
	}
	if Prompt("ja") != defaultPrompt {
		t.Fatal("fixed targets must retain their existing translation prompt")
	}
}

func Test_InvalidNumberedTranslationsRetryThenFail(t *testing.T) {
	for _, output := range []string{
		`{"lines":[]}`,
		`{"lines":[{"line":2,"character":0,"text":"a"},{"line":2,"character":0,"text":"b"}]}`,
		`{"lines":[{"line":2,"character":0,"text":"a"},{"line":9,"character":0,"text":"b"}]}`,
		`{"lines":[{"line":2,"character":0,"text":"a\rb"},{"line":3,"character":0,"text":"c"}]}`,
		`{"lines":[{"line":2,"character":0,"text":" "},{"line":3,"character":0,"text":"b"}]}`,
		`{"lines":[{"line":2,"text":"a"},{"line":3,"character":0,"text":"b"}]}`,
		`{"lines":[{"line":2,"character":0,"text":"a"},{"line":3,"character":0,"text":"b"}]} {}`,
	} {
		t.Run(output, func(t *testing.T) {
			calls := 0
			got, err := Translate(context.Background(), Params{Lines: []Line{{Line: 2, Text: "first"}, {Line: 3, Text: "second"}}}, nil, func(_ context.Context, in codex.Input) (string, error) {
				calls++
				if calls == 2 && !strings.Contains(in.Feedback, "previous response was invalid") {
					t.Fatal("retry lacks error")
				}
				return output, nil
			})
			if err == nil || got.Texts != nil || calls != 2 {
				t.Fatalf("got %q, %v; calls=%d", got, err, calls)
			}
		})
	}
}

func Test_AgentErrorsDoNotRetry(t *testing.T) {
	calls := 0
	_, err := Translate(context.Background(), Params{}, nil, func(context.Context, codex.Input) (string, error) { calls++; return "", fmt.Errorf("agent failure") })
	if err == nil || calls != 1 {
		t.Fatal("agent errors must not retry")
	}
}

func translationReply(t *testing.T, input codex.Input, texts []string) string {
	t.Helper()
	var params Params
	if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
		t.Fatal(err)
	}
	lines := params.Lines
	if len(texts) != len(lines) {
		t.Fatalf("reply has %d texts for %d input lines", len(texts), len(lines))
	}
	for i := range lines {
		lines[i].Text = texts[i]
	}
	data, err := json.Marshal(map[string]any{"lines": lines})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func Test_NumberedLinesStreamBeforeAgentCompletion(t *testing.T) {
	params := Params{Lines: []Line{{Line: 2, Text: "first"}, {Line: 8, Character: 3, Text: "second"}}}
	want := []Line{{Line: 8, Character: 3, Text: "引用\"と\\日本語😀"}, {Line: 2, Text: "最初"}}
	output, err := json.Marshal(map[string]any{"lines": want})
	if err != nil {
		t.Fatal(err)
	}
	var progress [][]Line
	got, err := Translate(context.Background(), params, func(lines []Line) {
		progress = append(progress, append([]Line(nil), lines...))
	}, func(_ context.Context, in codex.Input) (string, error) {
		// Byte-sized chunks split UTF-8 characters, escape sequences, and JSON objects.
		for _, b := range output {
			in.OnTextDelta(string([]byte{b}))
		}
		if len(progress) != 2 || !reflect.DeepEqual(progress[0], want[:1]) || !reflect.DeepEqual(progress[1], want) {
			t.Fatalf("progress before agent completion = %+v", progress)
		}
		return string(output), nil
	})
	if err != nil || !reflect.DeepEqual(got.Texts, []string{want[1].Text, want[0].Text}) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func Test_InvalidStreamedLinesAreNotPublished(t *testing.T) {
	for _, invalid := range []string{
		`{"line":99,"character":0,"text":"unknown"}`,
		`{"line":2,"character":0,"text":"duplicate"}`,
		`{"line":3,"character":0,"text":" "}`,
		`{"line":3,"text":"missing column"}`,
	} {
		t.Run(invalid, func(t *testing.T) {
			var progress []Line
			_, err := Translate(context.Background(), Params{Lines: []Line{{Line: 2, Text: "first"}, {Line: 3, Text: "second"}}}, func(lines []Line) { progress = append([]Line(nil), lines...) }, func(_ context.Context, in codex.Input) (string, error) {
				in.OnTextDelta(`{"lines":[{"line":2,"character":0,"text":"valid"},` + invalid + `,{"line":3,"character":0,"text":"later"}]}`)
				if !reflect.DeepEqual(progress, []Line{{Line: 2, Text: "valid"}}) {
					t.Fatalf("invalid result published: %+v", progress)
				}
				return "", context.DeadlineExceeded
			})
			if err == nil {
				t.Fatal("expected failure")
			}
		})
	}
}

func Test_RetryClearsPreviousStreamedLines(t *testing.T) {
	params := Params{Lines: []Line{{Line: 2, Text: "first"}, {Line: 3, Text: "second"}}}
	var progress []Line
	resets, calls := 0, 0
	got, err := Translate(context.Background(), params, func(lines []Line) {
		if len(lines) == 0 {
			resets++
		}
		progress = append([]Line(nil), lines...)
	}, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		if calls == 1 {
			partial := `{"lines":[{"line":2,"character":0,"text":"old"}]}`
			in.OnTextDelta(partial)
			return partial, nil
		}
		if resets != 1 || len(progress) != 0 {
			t.Fatalf("retry retained stale progress: %+v", progress)
		}
		result := translationReply(t, in, []string{"new first", "new second"})
		in.OnTextDelta(result)
		return result, nil
	})
	if err != nil || calls != 2 || !reflect.DeepEqual(got.Texts, []string{"new first", "new second"}) {
		t.Fatalf("got %q, %v (%d calls)", got, err, calls)
	}
}

func Test_MultilineTranslationPreservesSourceLineLayout(t *testing.T) {
	input := []Line{{Line: 4, Text: "This feature allows you to\ntranslate visible text."}}
	for _, tc := range []struct {
		text  string
		valid bool
	}{
		{"表示中のテキストを翻訳できます。", true},
		{"表示中のテキストを\n翻訳できます。", true},
		{"\n表示中のテキストを翻訳できます。", true},
		{"表示中のテキストを翻訳できます。\n", true}, {"", false}, {"\n", false}, {"one\ntwo\nthree", true}, {"一", true},
	} {
		data, _ := json.Marshal(map[string]any{"lines": []Line{{Line: 4, Text: tc.text}}})
		got, err := validateTranslationOutput(string(data), Params{Lines: input})
		if (err == nil) != tc.valid {
			t.Fatalf("%q: %v", tc.text, err)
		}
		if tc.valid && strings.Count(got.Texts[0], "\n") != 1 {
			t.Fatalf("line count: %q", got)
		}
	}
}

func Test_GroupedRangesStayIndependentAndBounded(t *testing.T) {
	source := "first\nsecond\n\nthird"
	groups := GroupUnits(Units(source))
	if len(groups) != 2 || groups[0].Text != "first\nsecond" || groups[0].Range.End.Line != 1 {
		t.Fatalf("groups: %+v", groups)
	}
	ranges := []Range{{Position{0, 0}, Position{0, 5}}, {Position{1, 0}, Position{1, 6}}}
	if got := RangedGroupedUnits(source, ranges); len(got) != 2 {
		t.Fatalf("separate selections merged: %+v", got)
	}
	groups = GroupUnits(Units(strings.Repeat("line\n", 65)))
	if len(groups) != 3 || groups[0].Range.End.Line != 31 || groups[2].Range.Start.Line != 64 {
		t.Fatalf("unbounded groups: %+v", groups)
	}
}

func Test_CollapsedMultilineTranslationIsPadded(t *testing.T) {
	params := Params{Lines: []Line{{Line: 50, Text: "first line\nsecond line\nthird line"}}}
	calls := 0
	var progress []Line
	got, err := Translate(context.Background(), params, func(lines []Line) {
		progress = append([]Line(nil), lines...)
	}, func(_ context.Context, in codex.Input) (string, error) {
		calls++
		collapsed := translationReply(t, in, []string{"日本語の翻訳です。"})
		in.OnTextDelta(collapsed)
		return collapsed, nil
	})
	want := []string{"日本語の翻訳です。\n\n"}
	if err != nil || calls != 1 || !reflect.DeepEqual(got.Texts, want) || len(progress) != 1 || progress[0].Text != want[0] {
		t.Fatalf("got %q, %v; calls=%d; progress=%+v", got, err, calls, progress)
	}
}
