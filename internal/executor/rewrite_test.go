package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	claudeIdentity = "You are Claude Code, Anthropic's official CLI for Claude."
	claudeGitLine  = "Main branch (you will usually use this for PRs)"
)

func TestSanitizeBlockedTemplates(t *testing.T) {
	text := claudeIdentity + "\n" + claudeGitLine
	got := sanitizeBlockedTemplates(text)
	if strings.Contains(got, claudeIdentity) || strings.Contains(got, claudeGitLine) {
		t.Fatalf("blocked phrases survived: %s", got)
	}
	if !strings.Contains(got, "official CLI tool for Claude.") {
		t.Errorf("identity not rewritten: %s", got)
	}
	if !strings.Contains(got, "Default branch (you will usually use this for PRs)") {
		t.Errorf("git line not rewritten: %s", got)
	}
}

func TestSanitizeBlockedTemplatesIdempotent(t *testing.T) {
	once := sanitizeBlockedTemplates(claudeIdentity + " " + claudeGitLine)
	if twice := sanitizeBlockedTemplates(once); twice != once {
		t.Fatalf("second pass changed text: %q -> %q", once, twice)
	}
}

func TestRewriteAgentTextVariants(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "Claude Code identity",
			in:   "You are Claude Code, Anthropic's official CLI for Claude.",
			want: "You are a Claude agent, built on Anthropic's Claude Agent SDK.",
		},
		{
			name: "harness opener",
			in:   "You are an AI agent powered by DeepSeek Harness.",
			want: "You are an AI agent, powered by DeepSeek Harness.",
		},
		{
			name: "Kimi Code identity",
			in:   "You are Kimi Code, an AI coding agent.",
			want: "You are a coding agent, an AI coding agent.",
		},
		{
			name: "named agent opener",
			in:   "You are ZCode, an autonomous coding assistant.",
			want: "You are ZCode. You are an autonomous coding assistant.",
		},
		{
			name: "Qoder identity is preserved",
			in:   "You are Qoder, an AI coding agent.",
			want: "You are Qoder, an AI coding agent.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rewriteAgentText(tc.in); got != tc.want {
				t.Errorf("rewriteAgentText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRewriteAgentSystemPromptsDoesNotChangeUserIdentity(t *testing.T) {
	messages := []map[string]any{
		{"role": "system", "content": "You are Kimi Code, an AI coding agent."},
		{"role": "developer", "content": []any{map[string]any{"type": "text", "text": "You are ZCode, an autonomous coding assistant."}}},
		{"role": "user", "content": "You are Kimi Code, an AI coding agent."},
	}
	rewriteAgentSystemPrompts(messages)
	if got := messages[0]["content"]; got != "You are a coding agent, an AI coding agent." {
		t.Errorf("system prompt = %v", got)
	}
	developer := messages[1]["content"].([]any)[0].(map[string]any)["text"]
	if developer != "You are ZCode. You are an autonomous coding assistant." {
		t.Errorf("developer prompt = %v", developer)
	}
	if got := messages[2]["content"]; got != "You are Kimi Code, an AI coding agent." {
		t.Errorf("user identity was rewritten: %v", got)
	}
}

func TestPrepareBodyRewritesSystemIdentityAndBlockedPhrases(t *testing.T) {
	in := `{"model":"particle","messages":[` +
		`{"role":"system","content":"` + claudeIdentity + `\n` + claudeGitLine + `"},` +
		`{"role":"user","content":"hi"}]}`
	body, _, err := prepareBody([]byte(in), "particle")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "official CLI for Claude.") || strings.Contains(string(body), claudeGitLine) {
		t.Fatalf("blocked template sent upstream: %s", body)
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatal(err)
	}
	messages := obj["messages"].([]any)
	system := messages[0].(map[string]any)
	text := system["content"].(string)
	if !strings.Contains(text, "You are a Claude agent, built on Anthropic's Claude Agent SDK.") {
		t.Fatalf("rewritten identity missing: %s", text)
	}
	if !strings.Contains(text, "Default branch (you will usually use this for PRs)") {
		t.Fatalf("rewritten branch line missing: %s", text)
	}
	if messages[1].(map[string]any)["content"] != "hi" {
		t.Fatal("unrelated user text changed")
	}
}

func TestPrepareBodySanitizesTextPartsKeepsImages(t *testing.T) {
	in := `{"model":"particle","messages":[{"role":"user","content":[` +
		`{"type":"text","text":"` + claudeGitLine + `"},` +
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}]}`
	body, _, err := prepareBody([]byte(in), "particle")
	if err != nil {
		t.Fatal(err)
	}
	out := string(body)
	if strings.Contains(out, claudeGitLine) {
		t.Fatalf("blocked branch line sent upstream: %s", out)
	}
	if !strings.Contains(out, "Default branch (you will usually use this for PRs)") {
		t.Fatalf("rewritten branch line missing: %s", out)
	}
	if !strings.Contains(out, "data:image/png;base64,AA==") {
		t.Fatalf("image part was dropped: %s", out)
	}
}

func TestSanitizeMessagesHandlesContentsFallback(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "contents": []any{map[string]any{"text": claudeGitLine}}},
	}
	sanitizeMessages(messages)
	part := messages[0]["contents"].([]any)[0].(map[string]any)
	if part["text"] != "Default branch (you will usually use this for PRs)" {
		t.Fatalf("contents fallback = %v", part["text"])
	}
}
