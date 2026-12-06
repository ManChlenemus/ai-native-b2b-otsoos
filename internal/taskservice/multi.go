package taskservice

import (
	"context"
	"net/http"
	"strings"
)

type Multi struct{ services map[string]*Service }

func NewMulti() *Multi                              { return &Multi{services: map[string]*Service{}} }
func (m *Multi) Add(token string, service *Service) { m.services["Bearer "+token] = service }
func (m *Multi) Run(ctx context.Context) {
	for _, service := range m.services {
		go service.Run(ctx)
	}
}
func (m *Multi) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.Header.Get("Authorization"))
	service := m.services[token]
	if service == nil {
		fail(w, 401, "unauthorized", "Недействительный токен.")
		return
	}
	service.ServeHTTP(w, r)
}
