package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func TestOpenWithConfigFailures(t *testing.T) {
	t.Run("missing image", func(t *testing.T) {
		docker := testDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1.57/containers/create" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"image missing"}`)
		})

		session, err := OpenWithConfig(context.Background(), docker, DefaultConfig())
		if session != nil || !errors.Is(err, ErrImageNotFound) || !errdefs.IsNotFound(err) {
			t.Fatalf("session = %v, err = %v, want marked Docker 404", session, err)
		}
	})

	t.Run("failed startup and rollback", func(t *testing.T) {
		docker := testDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /v1.57/containers/create":
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"Id":"test-container"}`)
			case "POST /v1.57/containers/test-container/start":
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"message":"start failed"}`)
			case "DELETE /v1.57/containers/test-container":
				if r.URL.Query().Get("force") != "1" && r.URL.Query().Get("force") != "true" {
					t.Errorf("expected forced rollback, query = %s", r.URL.RawQuery)
				}
				if r.URL.Query().Get("v") != "1" && r.URL.Query().Get("v") != "true" {
					t.Errorf("rollback must remove anonymous volumes, query = %s", r.URL.RawQuery)
				}
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"message":"remove failed"}`)
			default:
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		})

		session, err := OpenWithConfig(context.Background(), docker, DefaultConfig())
		if session != nil || err == nil || !strings.Contains(err.Error(), "start failed") || !strings.Contains(err.Error(), "remove failed") ||
			!strings.Contains(err.Error(), "test-container") {
			t.Fatalf("session = %v, err = %v, want start and cleanup errors", session, err)
		}
	})
}

func testDockerClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	host := "tcp://" + strings.TrimPrefix(server.URL, "http://")
	docker, err := client.New(client.WithHost(host), client.WithAPIVersion("1.57"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	return docker
}
