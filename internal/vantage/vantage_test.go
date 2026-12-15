package vantage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHub is an issuer and a hub's event door in one: it hands out tokens
// for the right assertion, and keeps the events it is sent.
type fakeHub struct {
	tokens   int
	forms    []map[string]string
	events   []map[string]any
	bearers  []string
	status   int
	answered string
}

func (f *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/token":
		_ = r.ParseForm()
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		f.forms = append(f.forms, form)
		f.tokens++
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "token-" + string(rune('0'+f.tokens)), "expires_in": 3600})
	case "/api/v1/events":
		f.bearers = append(f.bearers, r.Header.Get("Authorization"))
		if r.Header.Get("Content-Type") != "application/cloudevents+json" {
			http.Error(w, "wrong type", http.StatusUnsupportedMediaType)
			return
		}
		var event map[string]any
		_ = json.NewDecoder(r.Body).Decode(&event)
		f.events = append(f.events, event)
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":"` + f.answered + `"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"done","line":"filed","key":"REQ-7"}`))
	case "/api/v1/items":
		_, _ = w.Write([]byte(`{"rows":[{"key":"REQ-1","title":"Older","state":"declined","workspace":"shop","updated":"2026-12-14"},{"key":"REQ-2","title":"Newer","state":"triaging","workspace":"shop","updated":"2026-12-15"}]}`))
	default:
		http.NotFound(w, r)
	}
}

func client(t *testing.T) (*Client, *fakeHub, *[]string) {
	t.Helper()
	hub := &fakeHub{}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "assertion")
	if err := os.WriteFile(file, []byte("federated-assertion\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	c, err := New(Config{URL: srv.URL + "/", TokenURL: srv.URL + "/token", ClientID: "myapps-client", Scope: "api://hub/.default", AssertionFile: file}, func(_ context.Context, op, outcome string) {
		calls = append(calls, op+":"+outcome)
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, hub, &calls
}

var ask = Ask{Asker: "user@example.com", Title: "A database for the shop", Body: "Postgres, small.", Kind: "PREQ", Scope: "platform", Offering: "db", Way: "ask_us"}

func TestAnAskIsFiledForThePersonWithItsLabels(t *testing.T) {
	c, hub, calls := client(t)
	key, err := c.File(context.Background(), ask)
	if err != nil || key != "REQ-7" {
		t.Fatalf("filed %q, %v", key, err)
	}
	form := hub.forms[0]
	if form["grant_type"] != "client_credentials" || form["client_id"] != "myapps-client" || form["scope"] != "api://hub/.default" || form["client_assertion"] != "federated-assertion" || form["client_assertion_type"] != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" {
		t.Fatalf("the issuer was asked %v", form)
	}
	if hub.bearers[0] != "Bearer token-1" {
		t.Fatalf("the hub got %q", hub.bearers[0])
	}
	e := hub.events[0]
	data, _ := e["data"].(map[string]any)
	labels, _ := data["labels"].(map[string]any)
	if e["specversion"] != "1.0" || e["type"] != "vantage.request.filed" || e["source"] != "app:myapps-client" || !strings.HasPrefix(e["id"].(string), "myapps-") {
		t.Fatalf("the envelope was %v", e)
	}
	if data["asker"] != "user@example.com" || data["title"] != ask.Title || data["body"] != ask.Body || data["kind"] != "PREQ" || data["scope"] != "platform" || labels["offering"] != "db" || labels["way"] != "ask_us" || len(labels) != 2 {
		t.Fatalf("the data was %v", data)
	}
	if strings.Join(*calls, ",") != "token:ok,file:ok" {
		t.Fatalf("the calls counted were %v", *calls)
	}
}

func TestMyRequestsReadTheDayTheHubSends(t *testing.T) {
	c, _, _ := client(t)
	mine, err := c.Mine(context.Background(), "user@example.com", "PREQ")
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 2 || mine[0].Key != "REQ-2" || mine[0].Day() != "15 Dec 2026" || mine[1].Key != "REQ-1" {
		t.Fatalf("listed %+v", mine)
	}
}

func TestTheTokenIsKeptAndTheSameAskIsTheSameEvent(t *testing.T) {
	c, hub, _ := client(t)
	for range 2 {
		if _, err := c.File(context.Background(), ask); err != nil {
			t.Fatal(err)
		}
	}
	if hub.tokens != 1 {
		t.Fatalf("the issuer was asked %d times", hub.tokens)
	}
	if hub.events[0]["id"] != hub.events[1]["id"] {
		t.Fatal("the same ask sent twice is one event")
	}
	other := ask
	other.Title = "Another database"
	if _, err := c.File(context.Background(), other); err != nil || hub.events[2]["id"] == hub.events[0]["id"] {
		t.Fatal("another ask is another event")
	}
	// A refused token is dropped, and the next ask signs in again.
	hub.status, hub.answered = http.StatusUnauthorized, "no"
	if _, err := c.File(context.Background(), ask); err == nil {
		t.Fatal("a refused token is an error")
	}
	hub.status = 0
	if _, err := c.File(context.Background(), ask); err != nil || hub.tokens != 2 || hub.bearers[len(hub.bearers)-1] != "Bearer token-2" {
		t.Fatalf("after a refusal the next ask signs in again: %d tokens, %v", hub.tokens, err)
	}
}

func TestTheHubsRefusalsStayOffThePage(t *testing.T) {
	c, hub, calls := client(t)
	hub.status, hub.answered = http.StatusUnprocessableEntity, "no person user@example.com in this organization"
	if _, err := c.File(context.Background(), ask); !errors.Is(err, ErrUnknownAsker) || strings.Contains(err.Error(), "user@example.com") {
		t.Fatalf("an asker the hub lacks is ErrUnknownAsker without the address, got %v", err)
	}
	hub.status, hub.answered = http.StatusBadRequest, "PREQ has no label way"
	_, err := c.File(context.Background(), ask)
	if err == nil || errors.Is(err, ErrUnknownAsker) || !strings.Contains(err.Error(), "PREQ has no label way") {
		t.Fatalf("the estate's setup is an error for the log, got %v", err)
	}
	if got := strings.Join(*calls, ","); got != "token:ok,file:refused,file:failed" {
		t.Fatalf("the calls counted were %s", got)
	}
}

func TestNewChecksItsConfig(t *testing.T) {
	good := Config{URL: "https://hub.example.com", TokenURL: "https://login.example.com/token", ClientID: "c", Scope: "s", AssertionFile: "/f"}
	if _, err := New(good, nil); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(*Config){
		"relative hub": func(c *Config) { c.URL = "hub.example.com" },
		"no token url": func(c *Config) { c.TokenURL = "" },
		"no client":    func(c *Config) { c.ClientID = "" },
		"no assertion": func(c *Config) { c.AssertionFile = "" },
		"no hub scope": func(c *Config) { c.Scope = "" },
	} {
		cfg := good
		bad(&cfg)
		if _, err := New(cfg, nil); err == nil {
			t.Fatalf("%s was taken", name)
		}
	}
}
