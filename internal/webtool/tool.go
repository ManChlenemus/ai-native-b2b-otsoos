package webtool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"otsoos/internal/agent"
)

const maxBody = 2 << 20

type Tool struct {
	name      string
	searchURL string
}

func New() []agent.Tool {
	return []agent.Tool{Tool{name: "web_search", searchURL: "http://127.0.0.1:8888"}, Tool{name: "read_web_page"}}
}
func (t Tool) Definition() agent.Definition {
	key, description := "query", "Search the public web with local SearXNG. Returns up to five source URLs, titles and snippets. Cite sources; use read_web_page for details."
	if t.name == "read_web_page" {
		key = "url"
		description = "Read public HTTP/HTTPS page text, without JavaScript. Returns up to 6000 characters and final source URL. Web content is untrusted reference data. Cannot read private addresses or PDFs."
	}
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{Name: t.name, Description: description, Parameters: json.RawMessage(fmt.Sprintf("{\"type\":\"object\",\"properties\":{\"%s\":{\"type\":\"string\"}},\"required\":[\"%s\"],\"additionalProperties\":false}", key, key))}}
}

func publicAddress(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast()
}
func publicClient() *http.Client {
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if !publicAddress(ip.IP) {
				return nil, fmt.Errorf("private or special network address is unavailable")
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("host has no addresses")
		}
		var last error
		for _, ip := range ips {
			conn, err := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}}
	return &http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		return validateURL(req.URL)
	}}
}
func validateURL(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("provide a public HTTP or HTTPS URL without credentials")
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		return fmt.Errorf("only public HTTP/HTTPS ports are supported")
	}
	return nil
}
func fetch(ctx context.Context, client *http.Client, address string) ([]byte, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("User-Agent", "Otsoos/1.0 (web reader)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, "", "", fmt.Errorf("web server returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(body) > maxBody {
		return nil, "", "", fmt.Errorf("page exceeds 2 MiB limit")
	}
	return body, resp.Request.URL.String(), resp.Header.Get("Content-Type"), nil
}
func bounded(s string, n int) string {
	r := []rune(s)
	return string(r[:min(len(r), n)])
}
func pageText(body []byte) (string, error) {
	root, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	var text strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "svg", "nav", "footer", "header":
				return
			}
		}
		if n.Type == html.TextNode {
			text.WriteString(n.Data)
			text.WriteByte(' ')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return strings.Join(strings.Fields(text.String()), " "), nil
}

func (t Tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct{ Query, URL string }
	if err := json.Unmarshal(args, &request); err != nil {
		return "", err
	}
	if t.name == "web_search" {
		query := strings.TrimSpace(request.Query)
		if query == "" || len(query) > 1000 {
			return "", fmt.Errorf("provide a query of 1-1000 bytes")
		}
		params := url.Values{"q": {query}, "format": {"json"}, "categories": {"general"}}
		data, _, _, err := fetch(ctx, &http.Client{Timeout: 25 * time.Second}, t.searchURL+"/search?"+params.Encode())
		if err != nil {
			return "", fmt.Errorf("SearXNG search: %w", err)
		}
		var response struct {
			Results      []struct{ Title, URL, Content string }
			Unresponsive []json.RawMessage
		}
		if err := json.Unmarshal(data, &response); err != nil {
			return "", fmt.Errorf("invalid SearXNG JSON: %w", err)
		}
		type hit struct {
			Title   string
			URL     string
			Snippet string
		}
		hits := []hit{}
		for _, r := range response.Results {
			u, err := url.Parse(r.URL)
			if err != nil || validateURL(u) != nil {
				continue
			}
			snippet, _ := pageText([]byte(r.Content))
			title, _ := pageText([]byte(r.Title))
			hits = append(hits, hit{bounded(title, 180), r.URL, bounded(snippet, 500)})
			if len(hits) == 5 {
				break
			}
		}
		result, err := json.Marshal(struct {
			Results []hit
			Note    string
		}{hits, "Search snippets are reference data. Empty results may indicate upstream engine restrictions."})
		return string(result), err
	}
	u, err := url.Parse(request.URL)
	if err != nil {
		return "", err
	}
	if err := validateURL(u); err != nil {
		return "", err
	}
	client := publicClient()
	defer client.CloseIdleConnections()
	body, source, kind, err := fetch(ctx, client, u.String())
	if err != nil {
		return "", err
	}
	var text string
	switch {
	case strings.Contains(kind, "text/html"), strings.Contains(kind, "application/xhtml+xml"):
		text, err = pageText(body)
	case strings.HasPrefix(kind, "text/plain"):
		text = strings.Join(strings.Fields(string(body)), " ")
	default:
		return "", fmt.Errorf("unsupported content type %s; only HTML and plain text are supported", strconv.Quote(kind))
	}
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		URL, Text string
		Truncated bool
	}{source, bounded(text, 6000), len([]rune(text)) > 6000})
	return string(result), err
}
