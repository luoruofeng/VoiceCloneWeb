// Package translate provides stateless batch subtitle translation and optional
// source grammar normalization via a pluggable provider (mock or OpenAI-compatible LLM).
package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Line is a single indexed subtitle line.
type Line struct {
	Index int    `json:"index"`
	Text  string `json:"text"`
}

// Request is the stateless batch translation payload.
type Request struct {
	SourceLang      string   `json:"source_lang"`
	TargetLangs     []string `json:"target_langs"`
	Lines           []Line   `json:"lines"`
	NormalizeSource bool     `json:"normalize_source"`
	Mode            string   `json:"mode"` // "fast" | "llm"
}

// TargetTranslation holds translated lines and empty count for one target language.
type TargetTranslation struct {
	Lines      []Line `json:"lines"`
	EmptyCount int    `json:"empty_count"`
}

// Response returns optional normalized source lines and per-language translations.
type Response struct {
	NormalizedSourceLines []Line                       `json:"normalized_source_lines,omitempty"`
	Translations          map[string]TargetTranslation `json:"translations"`
}

// Provider executes translation and normalization.
type Provider interface {
	Translate(ctx context.Context, req Request) (Response, error)
}

var fillerPattern = regexp.MustCompile(`(?i)\b(um+|uh+|erm+|like,)\b\s*`)

// NormalizeLine cleans up filler words and adds terminal punctuation when missing.
func NormalizeLine(text, lang string) string {
	s := strings.TrimSpace(fillerPattern.ReplaceAllString(text, ""))
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	last := s[len(s)-1]
	if lang == "zh" || lang == "ja" {
		if !strings.HasSuffix(s, "。") && !strings.HasSuffix(s, "！") && !strings.HasSuffix(s, "？") &&
			!strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
			s += "。"
		}
	} else if last != '.' && last != '!' && last != '?' {
		s += "."
	}
	return s
}

// MockProvider performs deterministic fast local translation for dev & tests.
type MockProvider struct{}

func (MockProvider) Translate(_ context.Context, req Request) (Response, error) {
	sourceLines := make([]Line, len(req.Lines))
	for i, l := range req.Lines {
		txt := strings.TrimSpace(l.Text)
		if req.NormalizeSource {
			txt = NormalizeLine(txt, req.SourceLang)
		}
		sourceLines[i] = Line{Index: l.Index, Text: txt}
	}

	resp := Response{
		Translations: make(map[string]TargetTranslation, len(req.TargetLangs)),
	}
	if req.NormalizeSource {
		resp.NormalizedSourceLines = sourceLines
	}

	for _, lang := range req.TargetLangs {
		out := make([]Line, len(sourceLines))
		emptyCount := 0
		for i, l := range sourceLines {
			if l.Text == "" {
				emptyCount++
				out[i] = Line{Index: l.Index, Text: ""}
				continue
			}
			out[i] = Line{
				Index: l.Index,
				Text:  mockTranslateText(l.Text, lang),
			}
		}
		resp.Translations[lang] = TargetTranslation{
			Lines:      out,
			EmptyCount: emptyCount,
		}
	}
	return resp, nil
}

func mockTranslateText(text, lang string) string {
	switch strings.ToLower(lang) {
	case "en":
		return "[EN] " + text
	case "zh":
		return "【中】" + text
	case "ja":
		return "【日】" + text
	case "ko":
		return "[KO] " + text
	default:
		return "[" + strings.ToUpper(lang) + "] " + text
	}
}

// OpenAIProvider calls an OpenAI-compatible chat completions endpoint.
type OpenAIProvider struct {
	APIURL string
	APIKey string
	Model  string
	Client *http.Client
}

// NewFromEnv builds an OpenAIProvider if VC_TRANSLATE_API_URL is set, otherwise MockProvider.
func NewFromEnv() Provider {
	url := strings.TrimSpace(os.Getenv("VC_TRANSLATE_API_URL"))
	if url == "" {
		return MockProvider{}
	}
	model := strings.TrimSpace(os.Getenv("VC_TRANSLATE_MODEL"))
	if model == "" {
		model = "gpt-4o-mini"
	}
	return &OpenAIProvider{
		APIURL: url,
		APIKey: strings.TrimSpace(os.Getenv("VC_TRANSLATE_API_KEY")),
		Model:  model,
		Client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (p *OpenAIProvider) Translate(ctx context.Context, req Request) (Response, error) {
	sourceLines := make([]Line, len(req.Lines))
	for i, l := range req.Lines {
		txt := strings.TrimSpace(l.Text)
		if req.NormalizeSource {
			txt = NormalizeLine(txt, req.SourceLang)
		}
		sourceLines[i] = Line{Index: l.Index, Text: txt}
	}

	resp := Response{
		Translations: make(map[string]TargetTranslation, len(req.TargetLangs)),
	}
	if req.NormalizeSource {
		resp.NormalizedSourceLines = sourceLines
	}

	for _, lang := range req.TargetLangs {
		translated, err := p.translateOneLanguage(ctx, req.SourceLang, lang, sourceLines)
		if err != nil {
			return Response{}, err
		}
		empty := 0
		for _, l := range translated {
			if strings.TrimSpace(l.Text) == "" {
				empty++
			}
		}
		resp.Translations[lang] = TargetTranslation{Lines: translated, EmptyCount: empty}
	}
	return resp, nil
}

func (p *OpenAIProvider) translateOneLanguage(ctx context.Context, srcLang, dstLang string, lines []Line) ([]Line, error) {
	inputJSON, _ := json.Marshal(lines)
	payload := map[string]any{
		"model": p.Model,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": fmt.Sprintf("Translate subtitle lines from %s to %s. Preserve exact JSON array length and index values. Return JSON array of {index, text} only.", srcLang, dstLang),
			},
			{"role": "user", "content": string(inputJSON)},
		},
		"temperature": 0.2,
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.APIURL, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	httpResp, err := p.Client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode >= 300 {
		return nil, fmt.Errorf("translate provider returned %d", httpResp.StatusCode)
	}
	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&chatResp); err != nil {
		return nil, err
	}
	if len(chatResp.Choices) == 0 {
		return nil, fmt.Errorf("translate provider returned empty choices")
	}
	content := strings.TrimSpace(chatResp.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	var out []Line
	if err := json.Unmarshal([]byte(strings.TrimSpace(content)), &out); err != nil {
		return nil, fmt.Errorf("parse translated lines: %w", err)
	}
	if len(out) != len(lines) {
		return nil, fmt.Errorf("translated line count %d != input %d", len(out), len(lines))
	}
	return out, nil
}
