package main

import (
	"errors"
	"fmt"
	"github.com/joho/godotenv"

	"os"
)

const localGateway = "http://127.0.0.1:4000/v1"

type connections struct{ gatewayURL, gatewayKey string }

func loadConnections() (connections, error) {
	file, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return connections{}, fmt.Errorf("cannot parse .env; check its syntax and permissions")
	}
	get := func(key string) string {
		if value, ok := os.LookupEnv(key); ok {
			return value
		}
		return file[key]
	}
	c := connections{gatewayURL: get("LLM_GATEWAY_URL"), gatewayKey: get("LLM_GATEWAY_KEY")}
	if c.gatewayURL == "" {
		c.gatewayURL = localGateway
	}
	if c.gatewayKey == "" && c.gatewayURL == localGateway {
		c.gatewayKey = get("LITELLM_MASTER_KEY")
	}
	if c.gatewayKey == "" {
		return c, fmt.Errorf("configure LLM_GATEWAY_KEY, or LITELLM_MASTER_KEY for the local Compose gateway")
	}
	return c, nil
}
