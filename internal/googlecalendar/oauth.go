package googlecalendar

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ReadOnlyScope permits reading events on calendars the signed-in user owns.
const ReadOnlyScope = "https://www.googleapis.com/auth/calendar.events.owned.readonly"

const (
	googleAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL     = "https://oauth2.googleapis.com/token"
)

var errInvalidGrant = errors.New("the Google Calendar grant expired or was revoked. Reconnect Google Calendar")

type desktopCredentials struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

type storedGrant struct {
	ClientID     string `json:"client_id"`
	RefreshToken string `json:"refresh_token"`
}

type tokenResponse struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	TokenType    string          `json:"token_type"`
	ExpiresIn    int64           `json:"expires_in"`
	Scope        json.RawMessage `json:"scope"`
	Error        string          `json:"error"`
}

type oauthSession struct {
	credentials desktopCredentials
	tokenPath   string
	tokenClient http.Client
	transport   http.RoundTripper

	mu          sync.Mutex
	grant       storedGrant
	accessToken string
	freshUntil  time.Time
}

// Connect opens a Google Calendar session for the OAuth Desktop client in
// credentialsPath. It uses openBrowser when the user needs to authorize access.
// Only the refresh grant is saved to tokenPath. Calendar requests use their own
// contexts after Connect returns.
func Connect(ctx context.Context, credentialsPath, tokenPath string, openBrowser func(string) error) (*http.Client, error) {
	return connect(ctx, credentialsPath, tokenPath, openBrowser, http.DefaultTransport)
}

func connect(ctx context.Context, credentialsPath, tokenPath string, openBrowser func(string) error, transport http.RoundTripper) (*http.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("Google Calendar connection canceled: %w", err)
	}
	credentials, err := loadDesktopCredentials(credentialsPath)
	if err != nil {
		return nil, err
	}
	grant, err := loadStoredGrant(tokenPath)
	if err != nil {
		return nil, err
	}
	session := &oauthSession{
		credentials: credentials,
		tokenPath:   tokenPath,
		transport:   transport,
		tokenClient: http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: stopOAuthRedirects},
	}
	client := &http.Client{
		Transport: session, Timeout: 30 * time.Second, CheckRedirect: stopOAuthRedirects,
	}
	if grant.ClientID == credentials.ClientID {
		session.grant = grant
		err = session.refresh(ctx)
		if err == nil {
			return client, nil
		}
		if !errors.Is(err, errInvalidGrant) {
			return nil, err
		}
	}
	auth, err := authorizeInBrowser(ctx, credentials.ClientID, openBrowser)
	if err != nil {
		return nil, err
	}
	token, err := session.requestToken(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {auth.code},
		"redirect_uri":  {auth.redirectURI},
		"code_verifier": {auth.verifier},
	})
	if err != nil {
		return nil, err
	}
	if token.RefreshToken == "" {
		return nil, errors.New("Google Calendar did not issue an offline refresh grant. Reconnect and approve access")
	}
	if err := session.acceptToken(token); err != nil {
		return nil, err
	}
	return client, nil
}

func loadDesktopCredentials(path string) (desktopCredentials, error) {
	var document struct {
		Installed desktopCredentials `json:"installed"`
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return desktopCredentials{}, errors.New("could not read the Google Calendar Desktop OAuth credentials file")
	}
	if err := json.Unmarshal(data, &document); err != nil || strings.TrimSpace(document.Installed.ClientID) == "" || strings.TrimSpace(document.Installed.ClientSecret) == "" {
		return desktopCredentials{}, errors.New("Google Calendar requires a valid Desktop app OAuth credentials JSON file")
	}
	return document.Installed, nil
}

func loadStoredGrant(path string) (storedGrant, error) {
	var grant storedGrant
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return grant, nil
	}
	if err != nil {
		return grant, errors.New("could not read the Google Calendar refresh grant file")
	}
	if err := json.Unmarshal(data, &grant); err != nil || strings.TrimSpace(grant.ClientID) == "" || strings.TrimSpace(grant.RefreshToken) == "" {
		return storedGrant{}, errors.New("the Google Calendar refresh grant file is invalid. Remove it and reconnect")
	}
	return grant, nil
}

func saveStoredGrant(path string, grant storedGrant) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".calendar-grant-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(grant)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func stopOAuthRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func (session *oauthSession) requestToken(ctx context.Context, fields url.Values) (tokenResponse, error) {
	var token tokenResponse
	fields.Set("client_id", session.credentials.ClientID)
	fields.Set("client_secret", session.credentials.ClientSecret)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(fields.Encode()))
	if err != nil {
		return token, errors.New("could not prepare a Google Calendar token request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := session.tokenClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return token, fmt.Errorf("Google Calendar token request canceled: %w", ctx.Err())
		}
		return token, errors.New("could not reach the Google Calendar token service. Try again")
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 64*1024+1))
	validJSON := readErr == nil && len(data) <= 64*1024 && json.Unmarshal(data, &token) == nil
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusBadRequest && validJSON && token.Error == "invalid_grant" {
			return tokenResponse{}, errInvalidGrant
		}
		return tokenResponse{}, fmt.Errorf("Google Calendar token service returned HTTP %d", response.StatusCode)
	}
	if !validJSON || token.AccessToken == "" || strings.ContainsAny(token.AccessToken, " \t\r\n") ||
		!strings.EqualFold(token.TokenType, "Bearer") || token.Error != "" ||
		token.ExpiresIn <= 0 || token.ExpiresIn > int64(time.Duration(1<<63-1)/time.Second) ||
		(token.RefreshToken != "" && strings.TrimSpace(token.RefreshToken) == "") {
		return tokenResponse{}, errors.New("Google Calendar token service returned an invalid token response")
	}
	if token.Scope != nil {
		var scope string
		if json.Unmarshal(token.Scope, &scope) != nil || strings.TrimSpace(scope) != ReadOnlyScope {
			return tokenResponse{}, errors.New("Google Calendar granted an unexpected OAuth scope. Reconnect with read-only access to owned events")
		}
	}
	return token, nil
}

func (session *oauthSession) acceptToken(token tokenResponse) error {
	if token.RefreshToken != "" && token.RefreshToken != session.grant.RefreshToken {
		grant := storedGrant{ClientID: session.credentials.ClientID, RefreshToken: token.RefreshToken}
		if err := saveStoredGrant(session.tokenPath, grant); err != nil {
			return errors.New("could not save the Google Calendar refresh grant file")
		}
		session.grant = grant
	}
	lifetime := time.Duration(token.ExpiresIn) * time.Second
	session.freshUntil = time.Now().Add(lifetime - min(lifetime/10, 30*time.Second))
	session.accessToken = token.AccessToken
	return nil
}

func (session *oauthSession) refresh(ctx context.Context) error {
	token, err := session.requestToken(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {session.grant.RefreshToken},
	})
	if err != nil {
		return err
	}
	return session.acceptToken(token)
}

func (session *oauthSession) bearer(ctx context.Context) (string, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !time.Now().Before(session.freshUntil) {
		if err := session.refresh(ctx); err != nil {
			return "", err
		}
	}
	return session.accessToken, nil
}

func (session *oauthSession) RoundTrip(request *http.Request) (*http.Response, error) {
	if !isCalendarAPIRequest(request) {
		if request.Body != nil {
			request.Body.Close()
		}
		return nil, errors.New("Google Calendar client only accepts HTTPS Calendar API requests")
	}
	token, err := session.bearer(request.Context())
	if err != nil {
		if request.Body != nil {
			request.Body.Close()
		}
		return nil, err
	}
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+token)
	return session.transport.RoundTrip(request)
}

func isCalendarAPIRequest(request *http.Request) bool {
	endpoint := request.URL
	host := strings.ToLower(endpoint.Hostname())
	port := endpoint.Port()
	return endpoint.Scheme == "https" && endpoint.User == nil && (port == "" || port == "443") &&
		(host == "www.googleapis.com" || host == "calendar.googleapis.com") && strings.HasPrefix(endpoint.Path, "/calendar/v3/") &&
		(request.Host == "" || strings.EqualFold(request.Host, endpoint.Host))
}

type browserAuthorization struct {
	code        string
	redirectURI string
	verifier    string
}

type callbackResult struct {
	code     string
	declined bool
}

func authorizeInBrowser(ctx context.Context, clientID string, openBrowser func(string) error) (browserAuthorization, error) {
	var authorization browserAuthorization
	if openBrowser == nil {
		return authorization, errors.New("Google Calendar needs authorization in a browser")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return authorization, fmt.Errorf("Google Calendar authorization canceled: %w", err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return authorization, errors.New("could not start the local Google Calendar authorization callback")
	}
	defer listener.Close()
	callbackHost := listener.Addr().String()
	authorization.redirectURI = "http://" + callbackHost
	state := randomOAuthValue()
	authorization.verifier = randomOAuthValue()
	challenge := sha256.Sum256([]byte(authorization.verifier))
	query := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {authorization.redirectURI},
		"response_type":         {"code"},
		"scope":                 {ReadOnlyScope},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	results := make(chan callbackResult, 1)
	handler := http.NewServeMux()
	handler.Handle("/{$}", oauthCallbackHandler(callbackHost, state, results))
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve(listener)
	}()
	defer func() {
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), time.Second)
		defer cancelShutdown()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
	}()
	browserDone := make(chan error, 1)
	go func() { browserDone <- openBrowser(googleAuthorizeURL + "?" + query.Encode()) }()
	for {
		select {
		case <-ctx.Done():
			return authorization, fmt.Errorf("Google Calendar authorization did not finish: %w", ctx.Err())
		case <-serveDone:
			return authorization, errors.New("the local Google Calendar authorization callback stopped unexpectedly")
		case err := <-browserDone:
			if err != nil {
				return authorization, errors.New("could not open a browser for Google Calendar authorization")
			}
			browserDone = nil
		case result := <-results:
			if result.declined {
				return authorization, errors.New("Google Calendar authorization was declined or could not be completed")
			}
			authorization.code = result.code
			return authorization, nil
		}
	}
}

func oauthCallbackHandler(host, state string, results chan<- callbackResult) http.HandlerFunc {
	var once sync.Once
	return func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		writer.Header().Set("Referrer-Policy", "no-referrer")
		writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if request.Method != http.MethodGet {
			writer.Header().Set("Allow", http.MethodGet)
			http.Error(writer, "Expected a Google Calendar browser redirect.", http.StatusMethodNotAllowed)
			return
		}
		query, err := url.ParseQuery(request.URL.RawQuery)
		if err != nil || request.Host != host || len(query["state"]) != 1 || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
			http.Error(writer, "Invalid Google Calendar authorization state.", http.StatusBadRequest)
			return
		}
		result := callbackResult{code: query.Get("code"), declined: query.Get("error") != ""}
		if !result.declined && (len(query["code"]) != 1 || result.code == "") {
			http.Error(writer, "Google Calendar did not supply an authorization code.", http.StatusBadRequest)
			return
		}
		handled := false
		once.Do(func() {
			handled = true
			if result.declined {
				_, _ = io.WriteString(writer, "Google Calendar authorization was declined or could not be completed. You can close this tab.\n")
			} else {
				_, _ = io.WriteString(writer, "Google Calendar authorization received. You can close this tab.\n")
			}
			results <- result
		})
		if !handled {
			http.Error(writer, "This Google Calendar authorization was already processed.", http.StatusConflict)
		}
	}
}

func randomOAuthValue() string {
	var value [32]byte
	rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:])
}
