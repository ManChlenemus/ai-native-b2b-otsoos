package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
)

type configuredServer struct {
	ID      string
	Image   string
	Command []string
}

var serverIDPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]*$")

func loadServerConfig(filename string) ([]configuredServer, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("конфигурация MCP: %w", err)
	}
	defer file.Close()

	var config struct {
		Servers []struct {
			ID      string    `json:"id"`
			Image   string    `json:"image"`
			Command []*string `json:"command"`
		} `json:"servers"`
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("конфигурация MCP %q, JSON: %w", filename, err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("конфигурация MCP %q: ожидался ровно один JSON-объект", filename)
	}
	if len(config.Servers) == 0 {
		return nil, fmt.Errorf("конфигурация MCP %q: servers должен быть непустым списком", filename)
	}

	servers := make([]configuredServer, 0, len(config.Servers))
	seen := make(map[string]bool, len(config.Servers))
	for index, server := range config.Servers {
		switch {
		case !serverIDPattern.MatchString(server.ID):
			return nil, fmt.Errorf("конфигурация MCP %q: servers[%d].id %q не соответствует %s", filename, index, server.ID, serverIDPattern)
		case seen[server.ID]:
			return nil, fmt.Errorf("конфигурация MCP %q: servers[%d].id %q уже используется", filename, index, server.ID)
		case strings.TrimSpace(server.Image) == "":
			return nil, fmt.Errorf("конфигурация MCP %q: сервер %q требует непустое поле image", filename, server.ID)
		case len(server.Command) == 0 || server.Command[0] == nil || !path.IsAbs(*server.Command[0]):
			return nil, fmt.Errorf("конфигурация MCP %q: сервер %q требует абсолютный путь в command[0]", filename, server.ID)
		}
		command := make([]string, 0, len(server.Command))
		for argIndex, arg := range server.Command {
			if arg == nil || strings.ContainsRune(*arg, 0) {
				return nil, fmt.Errorf("конфигурация MCP %q: сервер %q требует строку без NUL в command[%d]", filename, server.ID, argIndex)
			}
			command = append(command, *arg)
		}
		servers = append(servers, configuredServer{ID: server.ID, Image: server.Image, Command: command})
		seen[server.ID] = true
	}
	return servers, nil
}

func parseCallArguments(value string) (json.RawMessage, error) {
	data := json.RawMessage(strings.TrimSpace(value))
	if !json.Valid(data) || data[0] != '{' {
		return nil, errors.New("--args ожидает один корректный JSON-объект")
	}
	return data, nil
}
