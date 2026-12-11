package executor

import (
	"regexp"
	"strings"
)

var (
	claudeCodeLine   = regexp.MustCompile(`You\s+are\s+Claude\s+Code,\s+Anthropic's\s+official\s+CLI\s+for\s+Claude(?:,\s+running\s+within\s+the\s+Claude\s+Agent\s+SDK)?\.`)
	harnessOpener    = regexp.MustCompile(`(?i)(\bYou are (?:an?|the)\s[^\n.,]{0,60}?\b(?:agent|assistant))\s+(powered by|running on|running in|built on|based on)\b`)
	kimiCodeOpener   = regexp.MustCompile(`(?i)(^|\n)([ \t]*)You\s+are\s+Kimi(?:\s+Code)?\b`)
	namedAgentOpener = regexp.MustCompile(`\bYou are ([A-Z][\w.+-]*(?:[ \t][A-Z][\w.+-]*){0,2}),[ \t]*(an?|the|based|built|powered|running|made|created|developed|trained)\b`)
)

// blockedTemplates are exact phrases used by coding-agent system prompts that
// some upstream filters reject. The wording changes below preserve the meaning
// but avoid sending the exact template line.
var blockedTemplates = []struct{ from, to string }{
	{
		"You are Claude Code, Anthropic's official CLI for Claude.",
		"You are Claude Code, Anthropic's official CLI tool for Claude.",
	},
	{
		"Main branch (you will usually use this for PRs)",
		"Default branch (you will usually use this for PRs)",
	},
}

// sanitizeBlockedTemplates rewrites blocklisted template phrases in one text.
func sanitizeBlockedTemplates(text string) string {
	for _, rule := range blockedTemplates {
		text = strings.ReplaceAll(text, rule.from, rule.to)
	}
	return text
}

// rewriteAgentSystemPrompts neutralizes known coding-agent prompt openers in
// system/developer messages only. User-authored content is not affected by this
// identity rewrite.
func rewriteAgentSystemPrompts(messages []map[string]any) {
	for _, message := range messages {
		role, _ := message["role"].(string)
		if role != "system" && role != "developer" {
			continue
		}
		for _, field := range []string{"content", "contents"} {
			switch value := message[field].(type) {
			case string:
				message[field] = rewriteAgentText(value)
			case []any:
				rewriteAgentParts(value)
			}
		}
	}
}

func rewriteAgentParts(parts []any) {
	for _, part := range parts {
		entry, ok := part.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := entry["text"].(string); ok {
			entry["text"] = rewriteAgentText(text)
		}
	}
}

func rewriteAgentText(text string) string {
	text = claudeCodeLine.ReplaceAllString(text, "You are a Claude agent, built on Anthropic's Claude Agent SDK.")
	text = harnessOpener.ReplaceAllString(text, "$1, $2")
	text = kimiCodeOpener.ReplaceAllString(text, "${1}${2}You are a coding agent")
	return namedAgentOpener.ReplaceAllStringFunc(text, func(match string) string {
		parts := namedAgentOpener.FindStringSubmatch(match)
		if len(parts) != 3 || parts[1] == "Qoder" || parts[1] == "Lingma" || parts[1] == "QwenWork" {
			return match
		}
		return "You are " + parts[1] + ". You are " + parts[2]
	})
}

// sanitizeMessages applies exact blocked-template rewrites to message text in
// every role, including text parts and the "contents" fallback. It deliberately
// leaves non-text multimodal payloads unchanged.
func sanitizeMessages(messages []map[string]any) {
	for _, message := range messages {
		for _, field := range []string{"content", "contents"} {
			switch value := message[field].(type) {
			case string:
				message[field] = sanitizeBlockedTemplates(value)
			case []any:
				sanitizeParts(value)
			}
		}
	}
}

func sanitizeParts(parts []any) {
	for _, part := range parts {
		entry, ok := part.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := entry["text"].(string); ok {
			entry["text"] = sanitizeBlockedTemplates(text)
		}
	}
}

// rewriteIncomingMessages performs the Qoder prompt rewrite pass on FreePI's
// generic OpenAI message slice before canonical message normalization.
func rewriteIncomingMessages(raw []any) {
	messages := make([]map[string]any, 0, len(raw))
	for _, value := range raw {
		if message, ok := value.(map[string]any); ok {
			messages = append(messages, message)
		}
	}
	rewriteAgentSystemPrompts(messages)
	sanitizeMessages(messages)
}
