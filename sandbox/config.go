package sandbox

import (
	"fmt"
	"math"
	"strings"

	"otsoos/shell"
)

type Config struct {
	WorkspaceDir   string         `json:"-"`
	Profile        string         `json:"profile"`
	Image          string         `json:"image"`
	Shell          shell.Launcher `json:"shell"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	OutputBytes    int            `json:"output_bytes_per_stream"`
	MemoryMiB      int            `json:"memory_mib"`
	CPUs           float64        `json:"cpus"`
	WorkspaceMiB   int            `json:"workspace_mib"`
	TempMiB        int            `json:"temp_mib"`
}

func DefaultConfig() Config {
	return Config{Profile: "posix", TimeoutSeconds: 60, OutputBytes: 65536, MemoryMiB: 128, CPUs: 0.5, WorkspaceMiB: 32, TempMiB: 16}
}

// Resolve selects the image and launcher, preserving explicit config overrides.
func (c Config) Resolve() (Config, error) {
	var image string
	var launcher shell.Launcher
	switch c.Profile {
	case "", "posix":
		image = "alpine:3.22"
		launcher = shell.POSIX()
	case "powershell":
		image = "mcr.microsoft.com/powershell:7.4-ubuntu-22.04"
		launcher = shell.PowerShell()
	default:
		return c, fmt.Errorf("unknown sandbox profile %q (expected posix or powershell)", c.Profile)
	}
	if c.Image == "" {
		c.Image = image
	}
	if c.Shell == nil {
		c.Shell = launcher
	}
	return c, c.validate()
}
func (c Config) validate() error {
	if strings.TrimSpace(c.Image) == "" || len(c.Shell) == 0 || strings.TrimSpace(c.Shell[0]) == "" {
		return fmt.Errorf("image and shell executable are required")
	}
	if c.TimeoutSeconds <= 0 || int64(c.TimeoutSeconds) > math.MaxInt64/1000000000 || c.OutputBytes <= 0 || c.MemoryMiB <= 0 || int64(c.MemoryMiB) > math.MaxInt64>>20 || c.CPUs < 1e-9 || c.CPUs >= float64(math.MaxInt64)/1e9 || math.IsNaN(c.CPUs) || c.WorkspaceMiB <= 0 || c.TempMiB <= 0 {
		return fmt.Errorf("invalid sandbox limits: check timeout, output, memory, CPU and tmpfs sizes")
	}
	return nil
}
