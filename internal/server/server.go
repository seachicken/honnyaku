package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

type document struct {
	text    string
	version int
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (e *rpcError) Error() string { return e.Message }

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type initializeResult struct {
	Capabilities serverCapabilities `json:"capabilities"`
	ServerInfo   serverInfo         `json:"serverInfo"`
}

type serverCapabilities struct {
	TextDocumentSync textDocumentSyncOptions `json:"textDocumentSync"`
	Experimental     map[string]bool         `json:"experimental,omitempty"`
}

type textDocumentSyncOptions struct {
	OpenClose bool `json:"openClose"`
	Change    int  `json:"change"`
}

type initializationParams struct {
	InitializationOptions struct {
		TargetLanguage         string              `json:"targetLanguage"`
		Model                  string              `json:"model"`
		InitialTranslations    []translationUpdate `json:"initialTranslations"`
		InstructedTranslations []translationUpdate `json:"instructedTranslations"`
	} `json:"initializationOptions"`
}

type serverInfo struct {
	Name string `json:"name"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func Serve(input io.Reader, output io.Writer) (int, error) {
	client := codex.NewClient(nil)
	defer client.Close()
	return serveWithAgent(input, output, client.Run, client.ListModels)
}

func serveWithAgent(input io.Reader, output io.Writer, run codex.Agent, catalog ...func(context.Context) ([]codex.Model, error)) (int, error) {
	return serveWithCache(input, output, run, &translationCache{}, catalog...)
}

func serveWithCache(input io.Reader, output io.Writer, run codex.Agent, cache *translationCache, catalog ...func(context.Context) ([]codex.Model, error)) (int, error) {
	reader := bufio.NewReader(input)
	initialized, shutdown := false, false
	docs := make(map[string]*document)
	targetLanguage := "English"
	model := ""
	var knownModels []codex.Model
	catalogLoaded := false
	refreshCatalog := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		models, err := catalog[0](ctx)
		update := modelListUpdate{Models: []codex.Model{}}
		if err != nil {
			update.Error = err.Error()
		} else {
			catalogLoaded = true
			knownModels = models
			update.Models = models
			if model == "" {
				for _, available := range models {
					if available.Model != "" && !available.Hidden && available.SupportsLow() {
						if model == "" || available.IsDefault {
							model = available.Model
						}
						if available.IsDefault {
							break
						}
					}
				}
			}
		}
		return writeMessage(output, notification[modelListUpdate]{"2.0", "honnyaku/models", update})
	}

	instructionKeys := make(map[string]string)
	translateVisible := func(uri string, doc *document, params visibleTranslationParams) error {
		instructions := params.Instructions
		key := ""
		if instructions != "" {
			key = fmt.Sprintf("%x", sha256.Sum256([]byte(instructions)))
		}
		source := cacheKey(uri, "").uri
		if instructionKeys[source] != key {
			cache.clearSource(source)
			if key == "" {
				delete(instructionKeys, source)
			} else {
				instructionKeys[source] = key
			}
		}
		var candidates []translation.Unit
		if params.Ranges == nil {
			candidates = translation.GroupUnits(translation.Units(doc.text))
		} else {
			candidates = translation.RangedGroupedUnits(doc.text, *params.Ranges)
		}
		cached := []unitTranslation{}
		var units []translation.Unit
		entries := cache.entries(uri, targetLanguage)
		for _, unit := range candidates {
			inWindow := unit.Range.End.Line >= params.StartLine && unit.Range.Start.Line < params.EndLine
			if params.Force && inWindow {
				units = append(units, unit)
			} else if text, ok := entries[unit.Text]; ok {
				cached = append(cached, unitTranslation{Range: unit.Range, SourceText: unit.Text, Text: text})
			} else if message := cache.failed(uri, targetLanguage, unit.Text); message != "" {
				cached = append(cached, unitTranslation{Range: unit.Range, SourceText: unit.Text, Error: message})
			} else if inWindow {
				units = append(units, unit)
			}
		}

		if len(catalog) > 0 && !catalogLoaded {
			if err := refreshCatalog(); err != nil {
				return err
			}
		}
		resolved := cache.autoTargets[cacheKey(uri, targetLanguage)]
		update := translationUpdate{URI: uri, Version: doc.version, TargetLanguage: targetLanguage, ResolvedTargetLanguage: resolved, InstructionKey: key, Translations: cached}
		var usageErr error
		withUsage := func(ctx context.Context, input codex.Input) (string, error) {
			if len(catalog) > 0 {
				supported := false
				for _, available := range knownModels {
					if available.Model == model && available.SupportsLow() {
						supported = true
						break
					}
				}
				if !supported {
					return "", fmt.Errorf("select an available model supporting low reasoning before translating")
				}
			}
			input.DocumentURI = uri
			input.Model = model
			input.OnReasoningEffort = func(effort *string) {
				if usageErr == nil {
					usageErr = writeMessage(output, notification[reasoningEffortUpdate]{"2.0", "honnyaku/reasoningEffort", reasoningEffortUpdate{URI: uri, ReasoningEffort: effort}})
				}
			}
			input.OnTokenUsage = func(usage codex.TokenUsage) {
				if usageErr == nil {
					usageErr = writeMessage(output, notification[codex.TokenUsage]{"2.0", "honnyaku/tokenUsage", usage})
				}
			}
			return run(ctx, input)
		}

		if len(units) > 0 {
			pending := update
			pending.Pending = true
			pending.Translations = make([]unitTranslation, 0, len(units))
			for _, unit := range units {
				pending.Translations = append(pending.Translations, unitTranslation{Range: unit.Range, SourceText: unit.Text})
			}
			if err := writeMessage(output, notification[translationUpdate]{"2.0", "honnyaku/translations", pending}); err != nil {
				return err
			}
			lines := make([]translation.Line, len(units))
			for i, unit := range units {
				lines[i] = translation.Line{Line: unit.Range.Start.Line, Character: unit.Range.Start.Character, Text: unit.Text}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			translated, err := translation.Translate(ctx, translation.Params{Lines: lines, TargetLanguage: targetLanguage, ResolvedTargetLanguage: resolved, Instructions: instructions}, func(lines []translation.Line) {
				if usageErr != nil {
					return
				}
				if len(lines) == 0 {
					// A retry discards the previous attempt's provisional text and restores its pending lines.
					usageErr = writeMessage(output, notification[translationUpdate]{"2.0", "honnyaku/translations", pending})
					if usageErr != nil {
						return
					}
				}
				progress := append([]unitTranslation{}, cached...)
				for _, line := range lines {
					for _, unit := range units {
						if unit.Range.Start.Line == line.Line && unit.Range.Start.Character == line.Character {
							progress = append(progress, unitTranslation{Range: unit.Range, SourceText: unit.Text, Text: line.Text})
							break
						}
					}
				}
				partial := update
				partial.Partial = true
				partial.Translations = progress
				usageErr = writeMessage(output, notification[translationUpdate]{"2.0", "honnyaku/translations", partial})
			}, withUsage)
			cancel()
			if usageErr != nil {
				return usageErr
			}
			if err == nil && translation.ValidAutoTarget(targetLanguage, translated.TargetLanguage) {
				cache.rememberAutoTarget(uri, targetLanguage, translated.TargetLanguage)
				update.ResolvedTargetLanguage = translated.TargetLanguage
			}
			for i, unit := range units {
				item := unitTranslation{Range: unit.Range, SourceText: unit.Text}
				if err != nil {
					item.Error = err.Error()
					var invalid *translation.ValidationError
					if errors.As(err, &invalid) {
						cache.reject(uri, targetLanguage, unit.Text, item.Error)
					}
				} else {
					item.Text = translated.Texts[i]
					cache.remember(uri, targetLanguage, item.SourceText, item.Text)
				}
				update.Translations = append(update.Translations, item)
			}
		}

		sort.SliceStable(update.Translations, func(i, j int) bool {
			return update.Translations[i].Range.Start.Line < update.Translations[j].Range.Start.Line
		})
		return writeMessage(output, notification[translationUpdate]{"2.0", "honnyaku/translations", update})
	}
messages:
	for {
		body, err := readMessage(reader)
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		if err != nil {
			return 1, err
		}
		var req request
		var result any
		var failure *rpcError
		if err := json.Unmarshal(body, &req); err != nil {
			req.ID = json.RawMessage("null")
			failure = &rpcError{-32700, "Parse error"}
		} else if req.JSONRPC != "2.0" || req.Method == "" {
			req.ID = json.RawMessage("null")
			failure = &rpcError{-32600, "Invalid request"}
		} else if req.Method == "exit" {
			if shutdown {
				return 0, nil
			}
			return 1, nil
		} else if len(req.ID) == 0 {
			if !initialized || shutdown {
				continue
			}
			if req.Method == "initialized" && len(catalog) > 0 && !catalogLoaded {
				if err := refreshCatalog(); err != nil {
					return 1, err
				}
				continue messages
			}

			switch req.Method {
			case "textDocument/didOpen", "textDocument/didChange", "textDocument/didClose":
			default:
				continue messages
			}
			var params documentParams
			if err := json.Unmarshal(req.Params, &params); err != nil || params.TextDocument.URI == "" {
				continue messages
			}
			uri := params.TextDocument.URI
			doc := docs[uri]
			switch req.Method {
			case "textDocument/didOpen":
				if params.TextDocument.LanguageID != "" {
					docs[uri] = &document{text: params.TextDocument.Text, version: params.TextDocument.Version}
					cached, _ := cache.selectUnits(uri, targetLanguage, params.TextDocument.Text)
					if len(cached) > 0 && (params.TextDocument.LanguageID == "markdown" || params.TextDocument.LanguageID == "plaintext") {
						update := translationUpdate{URI: uri, Version: params.TextDocument.Version, TargetLanguage: targetLanguage, ResolvedTargetLanguage: cache.autoTargets[cacheKey(uri, targetLanguage)], InstructionKey: instructionKeys[cacheKey(uri, "").uri], Translations: cached, Restored: true}
						if err := writeMessage(output, notification[translationUpdate]{"2.0", "honnyaku/translations", update}); err != nil {
							return 1, err
						}
					}
				}
			case "textDocument/didClose":
				delete(docs, uri)
			case "textDocument/didChange":
				if doc == nil || params.TextDocument.Version <= doc.version {
					continue messages
				}
				// Full synchronization was negotiated. Ignore unsupported incremental updates.
				for _, change := range params.ContentChanges {
					if change.Range != nil {
						continue messages
					}
				}
				for _, change := range params.ContentChanges {
					doc.text = change.Text
				}
				doc.version = params.TextDocument.Version
			}
			// Document synchronization does not trigger translation.
			continue
		} else if shutdown {
			failure = &rpcError{-32600, "Server has shut down"}
		} else if !initialized && req.Method != "initialize" {
			failure = &rpcError{-32002, "Server not initialized"}
		} else {
			switch req.Method {
			case "initialize":
				if initialized {
					failure = &rpcError{-32600, "Server already initialized"}
					break
				}
				var params initializationParams
				if len(req.Params) > 0 {
					if err := json.Unmarshal(req.Params, &params); err != nil {
						failure = &rpcError{-32602, "Invalid initialization parameters"}
						break
					}
				}
				if strings.TrimSpace(params.InitializationOptions.TargetLanguage) != "" {
					targetLanguage = params.InitializationOptions.TargetLanguage
				}
				model = strings.TrimSpace(params.InitializationOptions.Model)
				saved := append(params.InitializationOptions.InitialTranslations, params.InitializationOptions.InstructedTranslations...)
				importedKeys := make(map[string]string)
				for i := len(saved) - 1; i >= 0; i-- {
					update := saved[i]
					if update.Pending || update.Partial {
						continue
					}
					if _, auto := translation.AutoPreferred(update.TargetLanguage); auto {
						current := cache.autoTargets[cacheKey(update.URI, update.TargetLanguage)]
						if !translation.ValidAutoTarget(update.TargetLanguage, update.ResolvedTargetLanguage) ||
							(current != "" && current != update.ResolvedTargetLanguage) {
							continue
						}
					}
					source := cacheKey(update.URI, "").uri
					if key, exists := importedKeys[source]; exists && key != update.InstructionKey {
						continue
					}
					importedKeys[source] = update.InstructionKey
					if update.ResolvedTargetLanguage != "" {
						cache.rememberAutoTarget(update.URI, update.TargetLanguage, update.ResolvedTargetLanguage)
					}
					if update.InstructionKey != "" {
						instructionKeys[source] = update.InstructionKey
					}
					for j := len(update.Translations) - 1; j >= 0; j-- {
						item := update.Translations[j]
						if item.Error == "" {
							cache.importTranslation(update.URI, update.TargetLanguage, item.SourceText, item.Text)
						}
					}
				}
				initialized = true
				result = &initializeResult{
					ServerInfo:   serverInfo{Name: "Honnyaku"},
					Capabilities: serverCapabilities{Experimental: map[string]bool{"honnyakuTranslationInstructions": true, "honnyakuAutomaticTarget": true, "honnyakuThreadResponses": true, "honnyakuCacheDeletion": true, "honnyakuRangeTranslation": true, "honnyakuViewportTranslation": true, "honnyakuModelSelection": true, "honnyakuModelCatalog": true}, TextDocumentSync: textDocumentSyncOptions{OpenClose: true, Change: 1}},
				}
			case "honnyaku/readThreadResponses":
				var params struct{ ThreadID string }
				if json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.ThreadID) == "" {
					failure = &rpcError{-32602, "Missing thread ID"}
					break
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, err := run(ctx, codex.Input{ReadThreadID: params.ThreadID, OnResponses: func(messages []string) { result = messages }})
				cancel()
				if err != nil {
					failure = &rpcError{-32001, err.Error()}
				}
			case "honnyaku/clearTranslationCache":
				var params struct {
					URI            string `json:"uri"`
					TargetLanguage string `json:"targetLanguage"`
				}
				if err := json.Unmarshal(req.Params, &params); err != nil ||
					strings.TrimSpace(params.URI) == "" || strings.TrimSpace(params.TargetLanguage) == "" {
					failure = &rpcError{-32602, "Invalid cache deletion parameters"}
					break
				}
				cache.clear(cacheKey(params.URI, params.TargetLanguage))
			case "honnyaku/translateVisible":
				var params visibleTranslationParams
				if err := json.Unmarshal(req.Params, &params); err != nil ||
					params.TextDocument.URI == "" || params.StartLine < 0 || params.EndLine <= params.StartLine {
					failure = &rpcError{-32602, "Invalid visible translation parameters"}
					break
				}
				if params.Ranges != nil {
					if err := translation.ValidateRanges(params.TextDocument.Text, *params.Ranges); err != nil {
						failure = &rpcError{-32602, err.Error()}
						break
					}
				}
				uri := params.TextDocument.URI
				doc := docs[uri]
				if doc == nil || params.TextDocument.Version < doc.version {
					failure = &rpcError{-32801, "Document is closed or has changed"}
					break
				}
				// The request carries an atomic snapshot: document sync may still be queued
				// by the IDE when an edit and a viewport event arrive together.
				doc.text, doc.version = params.TextDocument.Text, params.TextDocument.Version
				if err := translateVisible(uri, doc, params); err != nil {
					return 1, err
				}
			case "shutdown":
				shutdown = true
			default:
				failure = &rpcError{-32601, "Method not found"}
			}
		}
		reply := response{JSONRPC: "2.0", ID: req.ID, Error: failure}
		if failure == nil {
			// A nil result encodes shutdown's required JSON null.
			reply.Result, err = json.Marshal(result)
			if err != nil {
				return 1, err
			}
		}
		if err := writeMessage(output, reply); err != nil {
			return 1, err
		}
	}
}

func readMessage(reader *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && (length >= 0 || len(line) > 0) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if line == "\r\n" {
			break
		}
		name, value, ok := strings.Cut(strings.TrimSuffix(line, "\r\n"), ":")
		if !ok {
			return nil, fmt.Errorf("invalid LSP header")
		}
		if strings.EqualFold(name, "Content-Length") {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 || length > 16<<20 {
				return nil, fmt.Errorf("invalid Content-Length (maximum 16 MiB)")
			}
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("missing Content-Length")
	}
	body := make([]byte, length)
	_, err := io.ReadFull(reader, body)
	return body, err
}

type unitTranslation struct {
	Range      translation.Range `json:"range"`
	SourceText string            `json:"sourceText"`
	Text       string            `json:"text"`
	Error      string            `json:"error,omitempty"`
}
type translationUpdate struct {
	URI                    string            `json:"uri"`
	Version                int               `json:"version"`
	TargetLanguage         string            `json:"targetLanguage"`
	ResolvedTargetLanguage string            `json:"resolvedTargetLanguage,omitempty"`
	InstructionKey         string            `json:"instructionKey,omitempty"`
	Translations           []unitTranslation `json:"translations"`
	Restored               bool              `json:"restored,omitempty"`
	Pending                bool              `json:"pending,omitempty"`
	Partial                bool              `json:"partial,omitempty"`
}
type notification[P any] struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  P      `json:"params"`
}
type documentParams struct {
	TextDocument struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Version    int    `json:"version"`
		Text       string `json:"text"`
	} `json:"textDocument"`
	ContentChanges []struct {
		Range *translation.Range `json:"range"`
		Text  string             `json:"text"`
	} `json:"contentChanges"`
}

func writeMessage(output io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

// A nil effort means Codex did not report a resolved value.
type reasoningEffortUpdate struct {
	URI             string  `json:"uri"`
	ReasoningEffort *string `json:"reasoningEffort"`
}

type modelListUpdate struct {
	Models []codex.Model `json:"models"`
	Error  string        `json:"error,omitempty"`
}

// The client owns persistence and seeds this per-process memory cache on initialization.
type translationCacheKey struct{ uri, language string }
type translationCache struct {
	files       map[translationCacheKey]map[string]string
	invalid     map[translationFailureKey]string
	autoTargets map[translationCacheKey]string
}

type translationFailureKey struct {
	translationCacheKey
	source string
}

func (c *translationCache) clear(key translationCacheKey) {
	delete(c.files, key)
	delete(c.autoTargets, key)
	for failed := range c.invalid {
		if failed.translationCacheKey == key {
			delete(c.invalid, failed)
		}
	}
}

func (c *translationCache) clearSource(uri string) {
	for key := range c.autoTargets {
		if key.uri == uri {
			delete(c.autoTargets, key)
		}
	}
	for key := range c.files {
		if key.uri == uri {
			delete(c.files, key)
		}
	}
	for failed := range c.invalid {
		if failed.uri == uri {
			delete(c.invalid, failed)
		}
	}
}

func (c *translationCache) rememberAutoTarget(uri, policy, target string) {
	if !translation.ValidAutoTarget(policy, target) {
		return
	}
	if c.autoTargets == nil {
		c.autoTargets = make(map[translationCacheKey]string)
	}
	c.autoTargets[cacheKey(uri, policy)] = target
}

func (c *translationCache) failed(uri, language, source string) string {
	return c.invalid[translationFailureKey{cacheKey(uri, language), source}]
}

func (c *translationCache) reject(uri, language, source, message string) {
	if c.invalid == nil {
		c.invalid = make(map[translationFailureKey]string)
	}
	c.invalid[translationFailureKey{cacheKey(uri, language), source}] = message
}

func cacheKey(uri, language string) translationCacheKey {
	if parsed, err := url.Parse(uri); err == nil {
		uri = strings.ToLower(parsed.Scheme) + "://" + parsed.Host + path.Clean(parsed.Path)
	}
	return translationCacheKey{uri: uri, language: language}
}

func (c *translationCache) entries(uri, language string) map[string]string {
	key := cacheKey(uri, language)
	if c.files == nil {
		c.files = make(map[translationCacheKey]map[string]string)
	}
	if c.files[key] == nil {
		c.files[key] = make(map[string]string)
	}
	return c.files[key]
}

func (c *translationCache) remember(uri, language, source, translated string) {
	c.entries(uri, language)[source] = translated
}

func (c *translationCache) importTranslation(uri, language, source, translated string) {
	if uri == "" || language == "" || strings.TrimSpace(source) == "" {
		return
	}
	if _, exists := c.entries(uri, language)[source]; !exists {
		c.remember(uri, language, source, translated)
	}
}

func (c *translationCache) selectUnits(uri, language, source string) ([]unitTranslation, []translation.Unit) {
	entries := c.entries(uri, language)
	all := translation.GroupUnits(translation.Units(source))
	cached := []unitTranslation{}
	var missing []translation.Unit
	for _, unit := range all {
		if text, ok := entries[unit.Text]; ok {
			cached = append(cached, unitTranslation{Range: unit.Range, SourceText: unit.Text, Text: text})
		} else if message := c.failed(uri, language, unit.Text); message != "" {
			cached = append(cached, unitTranslation{Range: unit.Range, SourceText: unit.Text, Error: message})
		} else {
			missing = append(missing, unit)
		}
	}
	return cached, missing
}

// EndLine is exclusive. The client owns viewport padding and request coalescing.
type lineWindow struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine"`
}
type visibleTranslationParams struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
		Text    string `json:"text"`
	} `json:"textDocument"`
	lineWindow
	Ranges       *[]translation.Range `json:"ranges"`
	Instructions string               `json:"instructions"`
	Force        bool                 `json:"force"`
}
