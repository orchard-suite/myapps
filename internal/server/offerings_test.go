package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orchard-suite/myapps/internal/catalog"
	"github.com/orchard-suite/myapps/internal/vantage"
)

// fakeVantage is an issuer, a hub's event door, and its list of items: it
// keeps each event's data and each list's query, and answers what the
// test sets.
type fakeVantage struct {
	filed  []map[string]any
	status int
	// listed is each query a list asked, and rows what it answers.
	listed []string
	rows   string
}

func (f *fakeVantage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/token" {
		_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/items" {
		f.listed = append(f.listed, r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`{"rows":` + cmp.Or(f.rows, "[]") + `}`))
		return
	}
	var event struct {
		Data map[string]any `json:"data"`
	}
	_ = json.NewDecoder(r.Body).Decode(&event)
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(`{"error":"no"}`))
		return
	}
	f.filed = append(f.filed, event.Data)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"status":"done","line":"filed","key":"PREQ-12"}`))
}

// serviceCatalog is the platform department, which routes its own asks,
// and the people department, which takes the portal's.
func serviceCatalog(d *catalog.Directory) {
	d.Mappings = catalog.Mappings{catalog.MapOfferings: {Blueprint: "svc_offering"}}
	d.Departments = []catalog.Department{{Key: "platform", Name: "Platform", RequestKind: "PREQ", RequestScope: "platform"}, {Key: "people", Name: "People"}}
	d.Offerings = []catalog.Offering{
		{Key: "hosting", Title: "Hosting", Area: true, How: catalog.HowAsk, Stage: catalog.StageOffered, Department: "platform", Team: "it", Summary: "Run your app on the platform.", Page: "https://docs.example.com/hosting"},
		{Key: "deploys", Title: "Deploys", How: catalog.HowYourself, Action: "deploy_app", Department: "platform", Parent: "hosting"},
		{Key: "review", Title: "A design review", How: catalog.HowTalk, Department: "platform", Parent: "hosting", Cost: "quoted"},
		{Key: "agents", Title: "Agents", How: catalog.HowAsk, Stage: catalog.StagePlanned, Department: "platform"},
		{Key: "fax", Title: "Fax", How: catalog.HowAsk, Stage: catalog.StageRetired, Department: "platform"},
		{Key: "laptop", Title: "A laptop", How: catalog.HowAsk, Department: "people", Audience: []string{"new starters"}},
	}
}

// withVantage is a harness with a service catalog and a fake hub, whose
// portal route is REQ, filed under the estate.
func withVantage(t *testing.T) (*harness, *fakeVantage) {
	t.Helper()
	hub := &fakeVantage{}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "assertion")
	if err := os.WriteFile(file, []byte("assertion"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarnessWith(t, "", func(c *Config, p *Parts) {
		client, err := vantage.New(vantage.Config{URL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "myapps", Scope: "api://hub/.default", AssertionFile: file}, p.Metrics.VantageCall)
		if err != nil {
			t.Fatal(err)
		}
		p.Asks = client
		c.Requests = catalog.RequestRoute{Kind: "REQ", Scope: "estate"}
	})
	h.src.more = serviceCatalog
	return h, hub
}

func TestTheServicesPageListsWhatEachDepartmentOffers(t *testing.T) {
	h, _ := withVantage(t)
	rec := h.as(http.MethodGet, "/offerings", "user@example.com", "", nil, "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("the page answered %d", rec.Code)
	}
	for _, want := range []string{
		`<a href="/offerings" aria-current="page">`, `{"title":"Services","url":"/offerings"}`,
		`<h2 id="d-people">People<span class="dim">1</span></h2>`, `<h2 id="d-platform">Platform<span class="dim">1</span></h2>`,
		`<li class="svc area">`, `<h3>Hosting <span class="chip">Area</span></h3>`, `<p class="svcsum">Run your app on the platform.</p>`, `<span>From IT Operations</span>`,
		`<a class="button ghost small" href="https://docs.example.com/hosting" target="_blank" rel="noopener">Read more</a>`,
		`<ol class="svcext" aria-label="Extends it">`, `<a class="button small" href="https://hub.example.org/actions/deploy_app" data-action>Do it yourself</a>`,
		`<form method="post" action="/offerings/hosting/ask">`, `<summary>Talk to us</summary>`, `<span>Quoted</span>`, `<span>For new starters</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("the page lacks %q: %s", want, body)
		}
	}
	if strings.Index(body, `id="d-people"`) > strings.Index(body, `id="d-platform"`) {
		t.Fatal("departments go by name")
	}
	for _, never := range []string{"Agents", "Fax", `action="/offerings/deploys/ask"`} {
		if strings.Contains(body, never) {
			t.Fatalf("a person sees %q", never)
		}
	}
	// Only someone Orrery lets run the action gets the button.
	if body := h.as(http.MethodGet, "/offerings", "other@example.com", "", nil, "").Body.String(); strings.Contains(body, "Do it yourself</a>") {
		t.Fatal("someone who may not run the action is offered it")
	}
	// An admin sees what is planned, marked, and never what is retired.
	admin := h.as(http.MethodGet, "/offerings", "admin@example.com", "Admin", nil, "").Body.String()
	if !strings.Contains(admin, `<h3>Agents <span class="chip stage">Planned</span></h3>`) || strings.Contains(admin, "Fax") || strings.Contains(admin, `action="/offerings/agents/ask"`) {
		t.Fatal("an admin sees a planned offering, marked, with no ask")
	}
}

func TestAnAskIsFiledForTheFrontDoorsPersonWhereItsDepartmentSays(t *testing.T) {
	h, hub := withVantage(t)
	form := url.Values{"title": {"  Host the shop  "}, "body": {"A small app."},
		// Everything below is a browser trying to say more than its words.
		"asker": {"other@example.com"}, "kind": {"SW"}, "scope": {"elsewhere"}, "way": {"ask_us"}, "offering": {"laptop"}}
	rec := h.as(http.MethodPost, "/offerings/review/ask", "user@example.com", "", form, own)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/offerings?asked=PREQ-12#o-review" {
		t.Fatalf("an ask answered %d to %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	got := hub.filed[0]
	labels, _ := got["labels"].(map[string]any)
	if got["asker"] != "user@example.com" || got["title"] != "Host the shop" || got["body"] != "A small app." || got["kind"] != "PREQ" || got["scope"] != "platform" || labels["offering"] != "review" || labels["way"] != "talk_to_us" {
		t.Fatalf("the hub got %v", got)
	}
	// People take the portal's own route.
	if rec := h.as(http.MethodPost, "/offerings/laptop/ask", "user@example.com", "", url.Values{"title": {"A laptop for a new starter"}}, own); rec.Code != http.StatusSeeOther || hub.filed[1]["kind"] != "REQ" || hub.filed[1]["scope"] != "estate" {
		t.Fatalf("a people ask answered %d and filed %v", rec.Code, hub.filed[1])
	}
	if body := h.as(http.MethodGet, "/offerings?asked=PREQ-12", "user@example.com", "", nil, "").Body.String(); !strings.Contains(body, "<strong>Sent as PREQ-12.</strong>") {
		t.Fatal("the page says what was filed")
	}
	if body := h.as(http.MethodGet, "/offerings?asked=<b>x</b>", "user@example.com", "", nil, "").Body.String(); strings.Contains(body, "Sent as") {
		t.Fatal("only an item key is said back")
	}
}

func TestAnAskIsOnlyForAnOfferingThatTakesOneFromThePortalsOwnPage(t *testing.T) {
	h, hub := withVantage(t)
	ask := url.Values{"title": {"Please"}}
	for _, key := range []string{"deploys", "agents", "fax", "nope"} {
		if rec := h.as(http.MethodPost, "/offerings/"+key+"/ask", "admin@example.com", "Admin", ask, own); rec.Code != http.StatusNotFound {
			t.Fatalf("an ask about %s answered %d", key, rec.Code)
		}
	}
	if rec := h.as(http.MethodPost, "/offerings/hosting/ask", "user@example.com", "", ask, "https://elsewhere.example.com"); rec.Code != http.StatusForbidden {
		t.Fatalf("an ask from another site answered %d", rec.Code)
	}
	if rec := h.asViewing(http.MethodPost, "/offerings/hosting/ask", "admin@example.com", "Admin", "user@example.com", ask); rec.Code != http.StatusForbidden {
		t.Fatalf("an ask while viewing answered %d", rec.Code)
	}
	if body := h.asViewing(http.MethodGet, "/offerings", "admin@example.com", "Admin", "user@example.com", nil).Body.String(); strings.Contains(body, `action="/offerings/hosting/ask"`) || !strings.Contains(body, "You cannot ask while you view as someone else.") {
		t.Fatal("a view as someone offers no ask")
	}
	rec := h.as(http.MethodPost, "/offerings/hosting/ask", "user@example.com", "", url.Values{"title": {"x"}, "body": {"kept words"}}, own)
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, "Give your ask a short title.") || !strings.Contains(body, "kept words</textarea>") || !strings.Contains(body, `<details class="card reqform svcask" open>`) {
		t.Fatalf("a short title answered %d: %s", rec.Code, body)
	}
	if len(hub.filed) != 0 {
		t.Fatalf("the hub got %d refused asks", len(hub.filed))
	}
}

func TestTheHubsWordsAreNeverThePersons(t *testing.T) {
	h, hub := withVantage(t)
	hub.status = http.StatusUnprocessableEntity
	rec := h.as(http.MethodPost, "/offerings/hosting/ask", "user@example.com", "", url.Values{"title": {"Host the shop"}}, own)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Vantage does not know you yet.") {
		t.Fatalf("an unknown asker answered %d", rec.Code)
	}
	hub.status = http.StatusBadRequest
	rec = h.as(http.MethodPost, "/offerings/hosting/ask", "user@example.com", "", url.Values{"title": {"Host the shop"}}, own)
	if body := rec.Body.String(); rec.Code != http.StatusBadGateway || !strings.Contains(body, "could not be filed") || !strings.Contains(body, `value="Host the shop"`) {
		t.Fatalf("a refusal of the estate's setup answered %d: %s", rec.Code, body)
	}
}

func TestServicesFollowTheMapping(t *testing.T) {
	// Unmapped, there is no page and no link to it.
	h := newHarness(t, "")
	if rec := h.as(http.MethodGet, "/offerings", "user@example.com", "", nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("an unmapped catalog answered %d", rec.Code)
	}
	if body := h.as(http.MethodGet, "/", "user@example.com", "", nil, "").Body.String(); strings.Contains(body, `href="/offerings"`) {
		t.Fatal("the nav links an unmapped catalog")
	}
	// Mapped with no hub to ask, it lists and offers no ask.
	h.src.more = serviceCatalog
	h.srv.cache.Invalidate()
	body := h.as(http.MethodGet, "/offerings", "user@example.com", "", nil, "").Body.String()
	if !strings.Contains(body, "<h3>Hosting") || strings.Contains(body, "/ask\"") {
		t.Fatalf("with no hub the page lists and offers no ask: %s", body)
	}
	if rec := h.as(http.MethodPost, "/offerings/hosting/ask", "user@example.com", "", url.Values{"title": {"Host the shop"}}, own); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("an ask with no hub answered %d", rec.Code)
	}
}
