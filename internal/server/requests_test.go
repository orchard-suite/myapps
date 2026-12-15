package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/orchard-suite/myapps/internal/catalog"
)

// requestApps are tiles: the ledger is only for Finance.
var requestApps = []catalog.App{
	{Key: "portal", Title: "Portal", URL: "https://portal.example.com", Repository: "acme/portal", Status: catalog.Green},
	{Key: "ledger", Title: "Ledger", URL: "https://ledger.example.com", Repository: "acme/ledger", Audience: []string{"Finance"}, Status: catalog.Green},
}

// withRequests is a harness wired to a fake hub, whose portal route is
// REQ, filed under the estate.
func withRequests(t *testing.T) (*harness, *fakeVantage) {
	t.Helper()
	h, hub := withVantage(t)
	h.src.apps = requestApps
	return h, hub
}

const problem = "The page stays blank after I sign in."

func TestAReportIsFiledAndListedForTheFrontDoorsPersonNeverTheForms(t *testing.T) {
	h, hub := withRequests(t)
	form := url.Values{
		"app": {"portal"}, "text": {"  " + problem + "  "},
		// Everything below is a browser trying to say more than its words.
		"asker": {"other@example.com"}, "person": {"other@example.com"}, "kind": {"OTHER"}, "scope": {"elsewhere"}, "labels": {"x"},
	}
	rec := h.as(http.MethodPost, "/requests?asker=other@example.com", "user@example.com", "", form, own)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/requests?sent=1#mine" {
		t.Fatalf("a send answered %d to %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if len(hub.filed) != 1 {
		t.Fatalf("the hub got %d requests", len(hub.filed))
	}
	got := hub.filed[0]
	body, _ := got["body"].(string)
	if got["asker"] != "user@example.com" || got["kind"] != "REQ" || got["scope"] != "estate" || got["title"] != "Portal: "+problem || !strings.HasPrefix(body, problem+"\n") || !strings.Contains(body, "https://portal.example.com") {
		t.Fatalf("the hub got %v", got)
	}
	if _, has := got["labels"]; has {
		t.Fatalf("a report carries no labels: %v", got)
	}
	h.as(http.MethodGet, "/requests?asker=other@example.com", "user@example.com", "", nil, "")
	if len(hub.listed) == 0 || hub.listed[len(hub.listed)-1] != "kind: REQ asker: user@example.com limit: 50" {
		t.Fatalf("the list asked %q", hub.listed)
	}
}

func TestASendMustBeForOneOfThePersonsAppsFromThePortalsOwnPage(t *testing.T) {
	h, hub := withRequests(t)
	for _, app := range []string{"ledger", "nope", ""} {
		rec := h.as(http.MethodPost, "/requests", "user@example.com", "", url.Values{"app": {app}, "text": {problem}}, own)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Pick one of your apps.") {
			t.Fatalf("a send about %q answered %d", app, rec.Code)
		}
	}
	if rec := h.as(http.MethodPost, "/requests", "user@example.com", "", url.Values{"app": {"portal"}, "text": {problem}}, "https://elsewhere.example.com"); rec.Code != http.StatusForbidden {
		t.Fatalf("a send from another site answered %d", rec.Code)
	}
	if len(hub.filed) != 0 {
		t.Fatalf("the hub heard %d refused sends", len(hub.filed))
	}
	// Finance may report on the ledger.
	if rec := h.as(http.MethodPost, "/requests", "finance@example.com", "Finance", url.Values{"app": {"ledger"}, "text": {problem}}, own); rec.Code != http.StatusSeeOther || len(hub.filed) != 1 || !strings.HasPrefix(hub.filed[0]["title"].(string), "Ledger: ") {
		t.Fatalf("finance's send answered %d, the hub got %v", rec.Code, hub.filed)
	}
}

func TestAViewAsSomeoneNeverAsksTheHub(t *testing.T) {
	h, hub := withRequests(t)
	rec := h.asViewing(http.MethodGet, "/requests", "admin@example.com", "Admin", "user@example.com", nil)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, "not shown while you view as someone else") || strings.Contains(body, "<form method=\"post\" action=\"/requests\">") {
		t.Fatalf("a view answered %d: %s", rec.Code, body)
	}
	if rec := h.asViewing(http.MethodPost, "/requests", "admin@example.com", "Admin", "user@example.com", url.Values{"app": {"portal"}, "text": {problem}}); rec.Code != http.StatusForbidden {
		t.Fatalf("a send while viewing answered %d", rec.Code)
	}
	if len(hub.listed) != 0 || len(hub.filed) != 0 {
		t.Fatalf("the hub was asked %v and sent %v", hub.listed, hub.filed)
	}
}
