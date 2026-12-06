package gateway

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

const localURL = "http://127.0.0.1:4000/v1"

func NewFromEnv() (*Client, error) {
	base, key := os.Getenv("LLM_GATEWAY_URL"), os.Getenv("LLM_GATEWAY_KEY")
	if base == "" || key == "" {
		values, err := godotenv.Read(".env")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot read .env: check file syntax and permissions")
		}
		if base == "" {
			base = values["LLM_GATEWAY_URL"]
		}
		if base == "" {
			base = localURL
		}
		if key == "" {
			key = values["LLM_GATEWAY_KEY"]
		}
		if key == "" && strings.TrimRight(base, "/") == localURL {
			key = os.Getenv("LITELLM_MASTER_KEY")
			if key == "" {
				key = values["LITELLM_MASTER_KEY"]
			}
		}
	}
	if key == "" {
		return nil, fmt.Errorf("set LLM_GATEWAY_KEY in environment or .env (local gateway also accepts LITELLM_MASTER_KEY)")
	}
	return &Client{BaseURL: base, APIKey: key, Model: "assistant"}, nil
}
