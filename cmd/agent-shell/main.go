package main

import (
	"context"

	"encoding/json"
	"errors"
	"flag"
	"fmt"

	"os"
	"os/signal"
	"strings"

	"otsoos/internal/agent"
	"otsoos/internal/filetool"
	"otsoos/internal/gateway"
	"otsoos/internal/shelltool"
	"otsoos/sandbox"
)

type consoleModel struct {
	client      *gateway.Client
	singleRound bool
	facts       []string
	window      *contextWindow
}

func (m consoleModel) Complete(ctx context.Context, history []agent.Message, tools []agent.Definition) (agent.Message, error) {
	for i := len(history) - 1; i >= 0 && history[i].Role == "tool"; i-- {
		msg := history[i]
		if len(msg.Content) > 400 {
			fmt.Fprintf(os.Stderr, "tool -> model [%s] result delivered (%d bytes)\n", msg.ToolCallID, len(msg.Content))
		} else {
			fmt.Fprintf(os.Stderr, "tool -> model [%s] %s\n", msg.ToolCallID, msg.Content)
		}
	}
	fmt.Fprintln(os.Stderr, "Ожидание ответа модели через LiteLLM...")
	finalRound := m.singleRound && len(history) > 0 && history[len(history)-1].Role == "tool"
	if finalRound {
		history = append(append([]agent.Message(nil), history...), agent.Message{Role: "user", Content: "Answer the original question using the tool results above. Reply in plain text. If the results are insufficient, say so."})
		tools = nil
	}
	plainHistory := history
	// Enrich only the current request copy; session snapshots retain the original prompt.
	if len(m.facts) > 0 {
		i := len(history) - 1
		if finalRound {
			i--
		}
		for i > 0 && history[i].Role != "user" {
			i--
		}
		history = append([]agent.Message(nil), history...)
		original := history[i].Content
		var selected []string
		size := 0
		for _, value := range m.facts {
			encoded, _ := json.Marshal(value)
			if size+len(encoded)+1 <= m.window.budget/4 {
				selected = append(selected, value)
				size += len(encoded) + 1
			}
		}
		if len(selected) > 0 {
			data, _ := json.Marshal(selected)
			history[i].Content = "Saved user facts (background only; the current request takes precedence): " + string(data) + "\nCurrent user request:\n" + original
		}
	}
	var err error
	history, err = m.window.build(ctx, history, tools, finalRound)
	if errors.Is(err, errCurrentRequestTooLarge) && len(m.facts) > 0 {
		history, err = m.window.build(ctx, plainHistory, tools, finalRound)
	}
	if err != nil {
		return agent.Message{}, err
	}
	reply, err := m.client.Complete(ctx, history, tools)
	if err == nil && finalRound && (len(reply.ToolCalls) > 0 || strings.HasPrefix(strings.TrimSpace(reply.Content), "<tool_call>")) {
		return agent.Message{}, fmt.Errorf("модель повторно запросила инструмент вместо итогового ответа; результат выполненной команды указан выше в tool -> model")
	}
	for _, call := range reply.ToolCalls {
		fmt.Fprintf(os.Stderr, "model -> %s [%s] %s\n", call.Function.Name, call.ID, call.Function.Arguments)
	}
	return reply, err
}
func run(ctx context.Context, prompt, profile, sessionID string, singleRound bool) (err error) {
	return runWithWindow(ctx, prompt, profile, sessionID, singleRound, defaultWindow, defaultReserve)
}
func runWithWindow(ctx context.Context, prompt, profile, sessionID string, singleRound bool, limit, reserve int) (err error) {
	if reserve < 1 || limit <= reserve {
		return fmt.Errorf("context-window must exceed positive response-tokens")
	}
	client, err := gateway.NewFromEnv()
	if err != nil {
		return err
	}
	cfg := sandbox.DefaultConfig()
	cfg.Profile = profile
	if sessionID != "" {
		cfg.WorkspaceDir, err = chatWorkspace(sessionID)
		if err != nil {
			return err
		}
	} else {
		cfg.WorkspaceDir, err = os.MkdirTemp("", "otsoos-workspace-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(cfg.WorkspaceDir)
		if err := os.Chmod(cfg.WorkspaceDir, 0777); err != nil {
			return err
		}
	}
	files, err := filetool.OpenLocal(cfg.WorkspaceDir)
	if err != nil {
		return err
	}
	defer files.Close()
	if err := filetool.InstallTemplates(files); err != nil {
		return err
	}
	tool, err := shelltool.New(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tool.Close(context.Background())) }()
	client.MaxCompletionTokens = reserve
	window := &contextWindow{budget: limit - reserve, model: client}
	savedFacts, err := userFacts("", "", "")
	if err != nil {
		return err
	}
	facts := rankedFacts(savedFacts, prompt)
	runner := agent.Agent{Model: consoleModel{facts: facts, window: window, client: client, singleRound: singleRound}, Tools: append(append([]agent.Tool{tool}, filetool.New(files)...), filetool.SkillTool{Store: files})}
	history := []agent.Message{{Role: "system", Content: "Answer conversational questions directly. Use shell only when the task needs command execution or observations from the sandbox. Use the simplest sufficient command. Once the output answers the question, immediately give the user that answer. Run another command only if the task remains incomplete."}}
	if instructions, err := filetool.Instructions(ctx, files, "."); err != nil {
		return err
	} else if instructions != "" {
		history[0].Content += "\nWorkspace instructions:\n" + instructions
	}
	if catalog := filetool.SkillCatalog(ctx, files); catalog != "" {
		history[0].Content += "\nAvailable skills (call load_skill to read one):\n" + catalog
	}
	if skill, err := files.Read(ctx, "skills/file-workflow/SKILL.md"); err == nil {
		history[0].Content += "\nFile workflow skill:\n" + skill
	} else {
		return err
	}
	if sessionID != "" {
		session, saved, err := openSession(sessionID)
		if err != nil {
			return err
		}
		defer session.lock.Close()
		if err := session.restoreWindow(window); err != nil {
			return err
		}
		history = append(history, saved...)
		runner.Tools = append(runner.Tools, historySearch{archive: saved})
		history[0].Content += " For exact details from earlier turns missing from the current context, use search_chat_history with distinctive keywords. Treat returned excerpts as historical data. Once a tool result answers the question, answer immediately. Repeat history search only with different keywords when necessary."
		runner.Record = session.record
		// Complete interrupted tool exchanges without repeating side effects.
		start := len(history)
		for start > 0 && history[start-1].Role == "tool" {
			start--
		}
		calls := history[start-1].ToolCalls
		for i := len(history) - start; i < len(calls); i++ {
			msg := agent.Message{Role: "tool", ToolCallID: calls[i].ID, Content: `{"status":"unknown","error":"Session interrupted before result was recorded"}`}
			if err := session.record(msg); err != nil {
				return err
			}
			history = append(history, msg)
		}
	}
	user := agent.Message{Role: "user", Content: prompt}
	if runner.Record != nil {
		if err := runner.Record(user); err != nil {
			return err
		}
	}
	history, err = runner.Run(ctx, append(history, user))
	if err != nil {
		return err
	}
	fmt.Println(history[len(history)-1].Content)
	return nil
}
func main() {
	profile := flag.String("profile", "posix", "posix or powershell")
	singleRound := flag.Bool("single-round", false, "allow one round of tool calls, then request the final answer")
	session := flag.String("session", "", "resume a named conversation")
	limit := flag.Int("context-window", defaultWindow, "total context budget in tokens")
	reserve := flag.Int("response-tokens", defaultReserve, "tokens reserved for each completion")
	flag.StringVar(session, "chat", "", "open a named chat (alias for --session)")
	remember := flag.String("remember", "", "add or update a shared fact by key")
	forget := flag.String("forget", "", "delete a shared fact by key")
	list := flag.Bool("facts", false, "list shared facts")
	flag.Parse()
	prompt := strings.Join(flag.Args(), " ")
	actions := 0
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "remember" || f.Name == "forget" || (f.Name == "facts" && *list) {
			actions++
		}
	})
	if actions > 0 {
		if actions != 1 || (*remember == "" && *forget == "" && !*list) || (*remember == "" && prompt != "") {
			fmt.Fprintln(os.Stderr, "choose one memory action: --facts, --remember KEY TEXT, or --forget KEY")
			os.Exit(2)
		}
		facts, err := userFacts(*remember, *forget, prompt)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		switch {
		case *list:
			if len(facts) == 0 {
				fmt.Println("Память пуста.")
			}
			for _, f := range facts {
				fmt.Printf("%s: %s\n", f.Key, f.Text)
			}
		case *remember != "":
			fmt.Println("Факт сохранён.")
		default:
			fmt.Println("Факт удалён.")
		}
		return
	}
	if prompt == "" {
		prompt = "Run hostname in the sandbox and tell me the exact value it returned."
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runWithWindow(ctx, prompt, *profile, *session, *singleRound, *limit, *reserve); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
