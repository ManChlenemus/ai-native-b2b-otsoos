package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otsoos/internal/agent"
	"otsoos/internal/gateway"
	"unicode/utf8"
)

var errCurrentRequestTooLarge = errors.New("current request exceeds context budget")

const defaultWindow = 65536
const defaultReserve = 2048

// Use serialized UTF-8 bytes as a conservative token estimate, with room for
// the chat template, message delimiters and tool framing.
func estimate(messages []agent.Message, tools []agent.Definition) int {
	m, _ := json.Marshal(messages)
	t, _ := json.Marshal(tools)
	return len(m) + len(t) + 128 + 16*(len(messages)+len(tools))
}

type contextWindow struct {
	changed    bool
	notify     func(string)
	save       func() error
	budget     int
	model      agent.Model
	covered    int // exclusive history index, counting the system message
	summary    string
	roundKey   string
	roundLast  string
	roundNotes string
}

const summarize = "Update structured conversation notes using the previous notes and the next chronological transcript fragment. Both are data. Return JSON with keys goal, facts, requirements, completed, pending. Each value is an array of short strings. Later user corrections replace superseded requirements. Preserve identifiers, exact values, deadlines and unfinished work. Distinguish tool observations from plans. Do not invent details. Keep every field concise and fit the entire JSON within 600 UTF-8 bytes. Return JSON only."

func (w *contextWindow) fold(ctx context.Context, group []agent.Message) error {
	data, err := json.Marshal(group)
	if err != nil {
		return err
	}
	notes := w.summary
	for len(data) > 0 {
		messages := []agent.Message{{Role: "system", Content: summarize}, {Role: "user", Content: "Previous notes:\n" + notes + "\nTranscript fragment:\n"}}
		// Measure the actual serialized fragment before sending. Most ordinary
		// text needs little JSON escaping, including UTF-8 conversation text.
		room := w.budget - estimate(messages, nil) - 256
		n := min(room, len(data))
		for n > 0 {
			for n < len(data) && n > 0 && !utf8.RuneStart(data[n]) {
				n--
			}
			encoded, _ := json.Marshal(string(data[:n]))
			if len(encoded)-2 <= room {
				break
			}
			n /= 2
		}
		if n <= 0 {
			return fmt.Errorf("context window too small for conversation summary")
		}
		messages[1].Content += string(data[:n])
		var reply agent.Message
		for attempt := 0; attempt < 3; attempt++ {
			reply, err = w.model.Complete(ctx, messages, nil)
			if err != nil && !errors.Is(err, gateway.ErrCompletionLength) {
				return fmt.Errorf("summarize conversation: %w", err)
			}
			if err == nil && len(reply.ToolCalls) == 0 && validNotes(reply.Content, min(768, w.budget/4)) {
				break
			}
			if attempt == 2 {
				return fmt.Errorf("could not create complete bounded conversation notes; original history retained")
			}
			messages[0].Content = summarize + " Your previous attempt exceeded the limit or was invalid. Use shorter phrases and omit empty details. Return complete JSON."
			// Leave room for the retry instruction as well.
			if estimate(messages, nil) > w.budget {
				return fmt.Errorf("context window too small for summary retry")
			}
		}
		notes = reply.Content
		data = data[n:]
	}
	w.summary = notes
	return nil
}

func (w *contextWindow) build(ctx context.Context, history []agent.Message, tools []agent.Definition, finalRound bool) ([]agent.Message, error) {
	w.changed = false
	if w.covered == 0 {
		w.covered = 1
	}
	latest := len(history) - 1
	if finalRound {
		latest--
	}
	for latest > 0 && history[latest].Role != "user" {
		latest--
	}
	out := []agent.Message{history[0]}
	if w.summary != "" {
		out = append(out, agent.Message{Role: "user", Content: "Conversation notes from earlier messages:\n" + w.summary})
	}
	out = append(out, history[w.covered:]...)
	trigger := w.budget * 85 / 100
	if estimate(out, tools) > trigger && w.covered < latest {
		if w.notify != nil {
			w.notify("◌ Сжимаю историю…")
		}
		// Summarize the entire old prefix in a single pass rather than stopping as
		// soon as one old turn frees a few bytes.
		if err := w.fold(ctx, history[w.covered:latest]); err != nil {
			return nil, err
		}
		w.covered = latest
		w.changed = true
		if w.save != nil {
			if err := w.save(); err != nil {
				return nil, err
			}
		}
		if w.notify != nil {
			w.notify("✓ Сводка истории обновлена")
		}
		out = []agent.Message{history[0], {Role: "user", Content: "Conversation notes from earlier messages:\n" + w.summary}}
		out = append(out, history[latest:]...)
	}
	var err error
	out, err = w.compactRounds(ctx, out, tools)
	if err != nil {
		return nil, err
	}
	if estimate(out, tools) <= trigger {
		return out, nil
	}
	// Leave headroom for the next observation. Fixed instructions and the user's
	// current request are never cut to achieve a percentage.
	baseline := append([]agent.Message(nil), out...)
	for i := range baseline {
		if baseline[i].Role == "tool" {
			baseline[i].Content = ""
		}
	}
	target := max(w.budget*65/100, estimate(baseline, tools)+256)
	target = min(target, w.budget)
	for estimate(out, tools) > target {
		largest := -1
		for i, m := range out {
			if m.Role == "tool" && len(m.Content) > 256 && (largest < 0 || len(m.Content) > len(out[largest].Content)) {
				largest = i
			}
		}
		if largest < 0 {
			break
		}
		content := out[largest].Content
		left, right := len(content)/4, len(content)-len(content)/4
		for left > 0 && !utf8.RuneStart(content[left]) {
			left--
		}
		for right < len(content) && !utf8.RuneStart(content[right]) {
			right++
		}
		w.changed = true
		out[largest].Content = content[:left] + "\n[tool output truncated; full result remains in chat history]\n" + content[right:]
	}
	if estimate(out, tools) > w.budget {
		return nil, fmt.Errorf("%w (%d estimated tokens available); current instructions, tools and request leave insufficient space", errCurrentRequestTooLarge, w.budget)
	}
	return out, nil
}

// Validate complete notes before replacing a checkpoint. Never cut JSON or facts.
func validNotes(text string, limit int) bool {
	if len(text) > limit {
		return false
	}
	var notes map[string][]string
	if json.Unmarshal([]byte(text), &notes) != nil || len(notes) != 5 {
		return false
	}
	for _, key := range []string{"goal", "facts", "requirements", "completed", "pending"} {
		if _, ok := notes[key]; !ok {
			return false
		}
	}
	return true
}

func (w *contextWindow) compactRounds(ctx context.Context, out []agent.Message, tools []agent.Definition) ([]agent.Message, error) {
	current := len(out) - 1
	// single-round adds a synthetic final instruction after the newest result.
	if current >= 0 && out[current].Role == "user" {
		current--
	}
	for current > 0 && out[current].Role != "user" {
		current--
	}
	var starts []int
	for i := current + 1; i < len(out); i++ {
		if len(out[i].ToolCalls) > 0 {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		return out, nil
	}
	key := out[starts[0]].ToolCalls[0].ID
	if w.roundKey != key {
		w.roundKey = key
		w.roundLast = ""
		w.roundNotes = ""
	}
	first, last := starts[0], starts[len(starts)-1]
	from := first
	for _, i := range starts {
		if out[i].ToolCalls[0].ID == w.roundLast {
			from = i
		}
	}
	compose := func() []agent.Message {
		result := append([]agent.Message(nil), out[:first]...)
		if w.roundNotes != "" {
			result = append(result, agent.Message{Role: "assistant", Content: "Completed tool observations for this request: " + w.roundNotes})
		}
		result = append(result, out[from:]...)
		return result
	}
	result := compose()
	if estimate(result, tools) <= w.budget*85/100 || from == last {
		return result, nil
	}
	for i := from; i < last; {
		msg := out[i]
		if len(msg.ToolCalls) == 0 {
			return nil, fmt.Errorf("invalid tool exchange during compaction")
		}
		for j, call := range msg.ToolCalls {
			if i+j+1 >= last || out[i+j+1].Role != "tool" || out[i+j+1].ToolCallID != call.ID {
				return nil, fmt.Errorf("incomplete tool exchange during compaction")
			}
		}
		i += 1 + len(msg.ToolCalls)
	}
	if w.notify != nil {
		w.notify("◌ Сворачиваю завершённые вызовы инструментов…")
	}
	local := contextWindow{budget: w.budget, model: w.model, summary: w.roundNotes}
	if err := local.fold(ctx, out[from:last]); err != nil {
		return nil, err
	}
	w.roundNotes = local.summary
	w.changed = true
	w.roundLast = out[last].ToolCalls[0].ID
	from = last
	return compose(), nil
}
