package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"otsoos/internal/agent"
)

// Archive contains only the active chat's messages preceding the current turn.
type historySearch struct{ archive []agent.Message }

func (historySearch) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name: "search_chat_history", Description: "Find verbatim excerpts of earlier messages in this chat, including tool outputs omitted from conversation notes. Query using distinctive words from the source language. Returns up to three matches with message numbers.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Phrase or keywords to find"}},"required":["query"],"additionalProperties":false}`)}}
}

type historyHit struct {
	Message int    `json:"message"`
	Role    string `json:"role"`
	Excerpt string `json:"excerpt"`
	score   int
}

func (h historySearch) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct{ Query string }
	if err := json.Unmarshal(args, &request); err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	query := strings.TrimSpace(request.Query)
	words := terms(query)
	if len(words) == 0 || len(query) > 512 {
		return "", agent.InvalidToolArguments(fmt.Errorf("provide search words (at most 512 bytes)"))
	}
	hits := []historyHit{}
	searchResults := map[string]bool{}
	for _, msg := range h.archive {
		for _, call := range msg.ToolCalls {
			if call.Function.Name == "search_chat_history" {
				searchResults[call.ID] = true
			}
		}
	}
	for i, msg := range h.archive {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if msg.Role != "user" && msg.Role != "assistant" && msg.Role != "tool" {
			continue
		}
		if searchResults[msg.ToolCallID] {
			continue
		}
		content := []rune(msg.Content)
		// Rank overlapping excerpts so a late match in a long output remains visible.
		best := historyHit{Message: i + 1, Role: msg.Role}
		for start := 0; start < len(content); start += 240 {
			end := min(start+480, len(content))
			excerpt := string(content[start:end])
			tokens := strings.FieldsFunc(strings.ToLower(excerpt), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
			matched := map[string]bool{}
			for _, token := range tokens {
				if words[token] > 0 {
					matched[token] = true
				}
			}
			score := len(matched)
			if strings.Contains(strings.ToLower(excerpt), strings.ToLower(query)) {
				score += len(words) + 1
			}
			if score > best.score {
				best.score = score
				best.Excerpt = excerpt
			}
			if end == len(content) {
				break
			}
		}
		if best.score > 0 {
			hits = append(hits, best)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score == hits[j].score {
			return hits[i].Message > hits[j].Message
		}
		return hits[i].score > hits[j].score
	})
	data, err := json.Marshal(hits[:min(3, len(hits))])
	return string(data), err
}
