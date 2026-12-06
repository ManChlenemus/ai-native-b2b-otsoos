package webtool

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchAndPageExtraction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" || r.URL.Query().Get("q") != "Go JSON" {
			t.Error("wrong search query")
		}
		w.Write([]byte("{\"results\":[{\"title\":\"JSON\",\"url\":\"https://go.dev/\",\"content\":\"<b>Docs</b> &amp; examples\"}]}"))
	}))
	defer server.Close()
	result, err := (Tool{name: "web_search", searchURL: server.URL}).Execute(context.Background(), json.RawMessage("{\"query\":\"Go JSON\"}"))
	var data struct{ Results []struct{ Snippet string } }
	if err != nil || json.Unmarshal([]byte(result), &data) != nil || len(data.Results) != 1 || data.Results[0].Snippet != "Docs & examples" {
		t.Fatalf("%s %v", result, err)
	}

	text, err := pageText([]byte("<html><script>SECRET</script><nav>MENU</nav><main>Hello <b>world</b></main></html>"))
	if err != nil || text != "Hello world" {
		t.Fatalf("%s %v", text, err)
	}
}
func TestReaderRejectsPrivateNetworks(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "::1", "10.0.0.1", "169.254.169.254", "224.0.0.1"} {
		if publicAddress(net.ParseIP(address)) {
			t.Fatal(address)
		}
	}
	_, err := (Tool{name: "read_web_page"}).Execute(context.Background(), json.RawMessage("{\"url\":\"http://127.0.0.1/\"}"))
	if err == nil {
		t.Fatal("private address accepted")
	}
}
