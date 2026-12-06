package googlecalendar

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testCalendarURL = "https://www.googleapis.com/calendar/v3/calendars/primary/events"
	testReadScope   = "https://www.googleapis.com/auth/calendar.events.owned.readonly"
)

func TestConnectAuthorizesOnceAndReusesRefreshGrant(t *testing.T) {
	credentialsPath, tokenPath := oauthPaths(t)
	var browserMu sync.Mutex
	var challenge, redirectURI string
	var grants []string
	var authorizations []string
	transport := oauthTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == testCalendarURL {
			authorizations = append(authorizations, r.Header.Get("Authorization"))
			return oauthTestResponse(http.StatusOK, `{}`), nil
		}
		if r.Method != http.MethodPost || r.URL.String() != "https://oauth2.googleapis.com/token" {
			return nil, fmt.Errorf("unexpected OAuth request")
		}
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		if r.PostForm.Get("client_id") != "desktop-client" || r.PostForm.Get("client_secret") != "desktop-secret" {
			t.Errorf("token exchange omitted desktop credentials")
		}
		grant := r.PostForm.Get("grant_type")
		grants = append(grants, grant)
		switch grant {
		case "authorization_code":
			browserMu.Lock()
			defer browserMu.Unlock()
			verifier := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if challenge != base64.RawURLEncoding.EncodeToString(verifier[:]) || r.PostForm.Get("code") != "valid-code" || r.PostForm.Get("redirect_uri") != redirectURI {
				t.Errorf("token exchange omitted the callback parameters or PKCE verifier")
			}
			return oauthTestResponse(http.StatusOK, `{"access_token":"first-access","expires_in":3600,"refresh_token":"saved-grant","scope":"`+testReadScope+`","token_type":"Bearer"}`), nil
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "saved-grant" {
				t.Errorf("token exchange omitted the saved refresh grant")
			}
			return oauthTestResponse(http.StatusOK, `{"access_token":"second-access","expires_in":3600,"token_type":"Bearer"}`), nil
		default:
			return nil, fmt.Errorf("unexpected grant type")
		}
	})
	startup, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := connect(startup, credentialsPath, tokenPath, func(rawURL string) error {
		authorizeURL, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		query := authorizeURL.Query()
		if authorizeURL.Scheme != "https" || authorizeURL.Host != "accounts.google.com" || authorizeURL.Path != "/o/oauth2/v2/auth" || query.Get("scope") != testReadScope || query.Get("access_type") != "offline" || query.Get("response_type") != "code" || query.Get("client_id") != "desktop-client" || query.Get("code_challenge_method") != "S256" {
			t.Errorf("unexpected authorization request")
		}
		if query.Has("client_secret") {
			t.Error("authorization URL included the client secret")
		}
		callbackURI := query.Get("redirect_uri")
		browserMu.Lock()
		challenge = query.Get("code_challenge")
		redirectURI = callbackURI
		browserMu.Unlock()
		redirect, err := url.Parse(callbackURI)
		if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Port() == "" || query.Get("state") == "" {
			return fmt.Errorf("missing OAuth loopback redirect or state")
		}
		if err := sendOAuthCallback(callbackURI, "a-wrong-state", "wrong-state-code", http.StatusBadRequest); err != nil {
			return err
		}
		return sendOAuthCallback(callbackURI, query.Get("state"), "valid-code", http.StatusOK)
	}, transport)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	requestCalendar(t, first)

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 2 || saved["refresh_token"] != "saved-grant" || saved["client_id"] != "desktop-client" {
		t.Error("expected only the client ID and refresh token in the cache")
	}
	if runtime.GOOS != "windows" {
		checkMode(t, filepath.Dir(tokenPath), 0o700)
		checkMode(t, tokenPath, 0o600)
	}

	second, err := connect(context.Background(), credentialsPath, tokenPath, func(string) error {
		return fmt.Errorf("unexpected browser launch when reusing grant")
	}, transport)
	if err != nil {
		t.Fatal(err)
	}
	requestCalendar(t, second)
	if got := strings.Join(grants, ","); got != "authorization_code,refresh_token" {
		t.Errorf("token grants = %q", got)
	}
	if got := strings.Join(authorizations, ","); got != "Bearer first-access,Bearer second-access" {
		t.Errorf("Calendar authorization headers = %q", got)
	}
}

func TestConnectOpensBrowserWhenCachedGrantIsRevokedOrBelongsToAnotherClient(t *testing.T) {
	for _, test := range []struct {
		name        string
		clientID    string
		wantRefresh bool
	}{
		{name: "revoked grant", clientID: "desktop-client", wantRefresh: true},
		{name: "different client", clientID: "other-client"},
	} {
		t.Run(test.name, func(t *testing.T) {
			credentialsPath, tokenPath := oauthPaths(t)
			seedOAuthGrant(t, tokenPath, test.clientID)
			var attempts []string
			transport := oauthTestTransport(func(r *http.Request) (*http.Response, error) {
				if err := r.ParseForm(); err != nil {
					return nil, err
				}
				grant := r.PostForm.Get("grant_type")
				attempts = append(attempts, grant)
				if grant == "refresh_token" {
					return oauthTestResponse(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"remote detail"}`), nil
				}
				return oauthTestResponse(http.StatusOK, `{"access_token":"new-access","expires_in":3600,"refresh_token":"new-grant","token_type":"Bearer"}`), nil
			})
			_, err := connect(context.Background(), credentialsPath, tokenPath, func(rawURL string) error {
				authorizeURL, err := url.Parse(rawURL)
				if err != nil {
					return err
				}
				return sendOAuthCallback(authorizeURL.Query().Get("redirect_uri"), authorizeURL.Query().Get("state"), "valid-code", http.StatusOK)
			}, transport)
			if err != nil {
				t.Fatal(err)
			}
			want := "authorization_code"
			if test.wantRefresh {
				want = "refresh_token," + want
			}
			if got := strings.Join(attempts, ","); got != want {
				t.Errorf("token requests = %q, want %q", got, want)
			}
			data, err := os.ReadFile(tokenPath)
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]string
			if err := json.Unmarshal(data, &saved); err != nil || saved["refresh_token"] != "new-grant" || saved["client_id"] != "desktop-client" {
				t.Fatal("replacement refresh grant was not stored with the correct client ID")
			}
		})
	}
}

func TestConnectRejectsUnexpectedScopeAndSanitizesTokenFailures(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "server error", status: http.StatusBadGateway, body: `{"error":"server_error","error_description":"private-token-detail"}`, want: "token service"},
		{name: "broader scope", status: http.StatusOK, body: `{"access_token":"private-token-detail","expires_in":3600,"scope":"` + testReadScope + ` https://www.googleapis.com/auth/calendar","token_type":"Bearer"}`, want: "scope"},
	} {
		t.Run(test.name, func(t *testing.T) {
			credentialsPath, tokenPath := oauthPaths(t)
			seedOAuthGrant(t, tokenPath, "desktop-client")
			browserLaunched := false
			_, err := connect(context.Background(), credentialsPath, tokenPath, func(string) error {
				browserLaunched = true
				return fmt.Errorf("unexpected browser launch")
			}, oauthTestTransport(func(*http.Request) (*http.Response, error) {
				return oauthTestResponse(test.status, test.body), nil
			}))
			if browserLaunched || err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "private-token-detail") {
				t.Fatalf("expected a sanitized %q error without opening the browser, got %v", test.want, err)
			}
		})
	}
}

func TestCalendarClientRefreshesExpiredAccessTokenUsingRequestContext(t *testing.T) {
	credentialsPath, tokenPath := oauthPaths(t)
	seedOAuthGrant(t, tokenPath, "desktop-client")
	transport := oauthTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == testCalendarURL {
			if r.Header.Get("Authorization") != "Bearer renewed-access" {
				t.Error("Calendar request did not use the renewed access token")
			}
			return oauthTestResponse(http.StatusOK, `{}`), nil
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		switch r.PostForm.Get("refresh_token") {
		case "saved-grant":
			return oauthTestResponse(http.StatusOK, `{"access_token":"old-access","expires_in":1,"refresh_token":"rotated-grant","token_type":"Bearer"}`), nil
		case "rotated-grant":
			return oauthTestResponse(http.StatusOK, `{"access_token":"renewed-access","expires_in":3600,"token_type":"Bearer"}`), nil
		default:
			return nil, fmt.Errorf("unexpected refresh grant")
		}
	})
	startup, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := connect(startup, credentialsPath, tokenPath, nil, transport)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(time.Second)
	requestCalendar(t, client)
	data, err := os.ReadFile(tokenPath)
	if err != nil || !strings.Contains(string(data), `"rotated-grant"`) {
		t.Fatal("rotated refresh grant was not stored")
	}
}

func oauthPaths(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	credentialsPath := filepath.Join(root, "desktop.json")
	if err := os.WriteFile(credentialsPath, []byte(`{"installed":{"client_id":"desktop-client","client_secret":"desktop-secret","auth_uri":"https://wrong.example/auth","token_uri":"https://wrong.example/token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return credentialsPath, filepath.Join(root, "private", "token.json")
}

func seedOAuthGrant(t *testing.T, tokenPath, clientID string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(fmt.Sprintf(`{"client_id":%q,"refresh_token":"saved-grant"}`, clientID))
	if err := os.WriteFile(tokenPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func sendOAuthCallback(redirectURI, state, code string, expectedStatus int) error {
	browser := &http.Client{Timeout: 3 * time.Second}
	query := url.Values{"state": {state}, "code": {code}}
	response, err := browser.Get(redirectURI + "?" + query.Encode())
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != expectedStatus {
		return fmt.Errorf("callback returned HTTP %d, want %d", response.StatusCode, expectedStatus)
	}
	return nil
}

func requestCalendar(t *testing.T, client *http.Client) {
	t.Helper()
	response, err := client.Get(testCalendarURL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Calendar returned HTTP %d", response.StatusCode)
	}
}

func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("permissions for %s = %o, want %o", filepath.Base(path), got, want)
	}
}

type oauthTestTransport func(*http.Request) (*http.Response, error)

func (transport oauthTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func oauthTestResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
