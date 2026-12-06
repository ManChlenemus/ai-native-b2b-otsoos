package sandbox

import (
	"context"
	"errors"
	"fmt"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"slices"
	"sync"
	"time"
)

// ErrImageNotFound identifies a missing local image during container creation.
var ErrImageNotFound = errors.New("sandbox image not found")

type Session struct {
	docker     *client.Client
	id         string
	mu         sync.Mutex
	config     Config
	ownsClient bool
	closeMu    sync.Mutex
	closed     bool
}

// Create starts one sandbox and owns its Docker connection until Close.
func Create(ctx context.Context, cfg Config) (*Session, error) {
	docker, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	session, err := OpenWithConfig(ctx, docker, cfg)
	if err != nil {
		_ = docker.Close()
		return nil, err
	}
	session.ownsClient = true
	return session, nil
}
func Open(ctx context.Context, docker *client.Client) (*Session, error) {
	return OpenWithConfig(ctx, docker, DefaultConfig())
}
func OpenWithConfig(ctx context.Context, docker *client.Client, cfg Config) (*Session, error) {
	cfg, err := cfg.Resolve()
	if err != nil {
		return nil, err
	}
	cfg.Shell = slices.Clone(cfg.Shell)
	tmpfs := map[string]string{"/tmp": fmt.Sprintf("rw,size=%dm,mode=1777", cfg.TempMiB)}
	var mounts []mount.Mount
	if cfg.WorkspaceDir == "" {
		tmpfs["/workspace"] = fmt.Sprintf("rw,size=%dm,uid=10001,gid=10001,mode=0700", cfg.WorkspaceMiB)
	} else {
		mounts = []mount.Mount{{Type: mount.TypeBind, Source: cfg.WorkspaceDir, Target: "/workspace"}}
	}
	sandbox, err := docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      cfg.Image,
			User:       "10001:10001",
			WorkingDir: "/workspace",
			Env:        []string{"HOME=/workspace", "POWERSHELL_TELEMETRY_OPTOUT=1"},
			Entrypoint: []string{"tail"}, Cmd: []string{"-f", "/dev/null"},
		},
		HostConfig: &container.HostConfig{
			ReadonlyRootfs: true,
			Tmpfs:          tmpfs, Mounts: mounts,
			NetworkMode: "none",
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			Resources: container.Resources{
				Memory:   int64(cfg.MemoryMiB) << 20,
				NanoCPUs: int64(cfg.CPUs * 1e9),
			},
		},
	})
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, fmt.Errorf("create sandbox: %w (%q): %w", ErrImageNotFound, cfg.Image, err)
		}
		return nil, fmt.Errorf("create sandbox: %w", err)
	}
	s := &Session{docker: docker, id: sandbox.ID, config: cfg}
	if _, err := docker.ContainerStart(ctx, s.id, client.ContainerStartOptions{}); err != nil {
		startErr := fmt.Errorf("start sandbox: %w", err)
		if cleanupErr := s.Close(context.WithoutCancel(ctx)); cleanupErr != nil {
			return nil, errors.Join(startErr, fmt.Errorf("remove sandbox %s after startup failure: %w", s.id, cleanupErr))
		}
		return nil, startErr
	}
	return s, nil
}

func (s *Session) Close(ctx context.Context) error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := s.docker.ContainerRemove(ctx, s.id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !errors.Is(err, errdefs.ErrNotFound) {
		return err
	}
	s.closed = true
	if s.ownsClient {
		return s.docker.Close()
	}
	return nil
}

// ShellName identifies the configured shell inside the running container.
func (s *Session) ShellName() string { return s.config.Shell[0] }

// ID identifies the Docker container owned by the session.
func (s *Session) ID() string { return s.id }
