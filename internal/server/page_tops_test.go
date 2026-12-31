package server

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/orchard-suite/platformkit/v3/pagetops"
)

// What each page is for starts at its top, and stays there (ORC-4030).
// PAGE_TOPS=write saves page-tops.json, and PAGE_TOPS_SHOTS=<folder> keeps a
// picture of each page.
func TestPageTops(t *testing.T) {
	apps := httptest.NewServer(withProducts(t).session)
	defer apps.Close()
	h, hub := withRequests(t)
	hub.rows = `[{"key":"REQ-4","title":"Portal: The page stays blank","state":"doing","url":"https://hub.example.com/REQ-4"}]`
	services := httptest.NewServer(h.session)
	defer services.Close()
	pagetops.Check(t, pagetops.Config{
		Base:    apps.URL,
		Bases:   map[string]string{"services": services.URL},
		File:    "page-tops.json",
		Headers: map[string]string{"X-Forwarded-Email": "admin@example.com", "X-Forwarded-Groups": "Admin,Platform"},
		Routes:  append(pagetops.MustNames(t, "server.go", `mux\.Handle\("(GET /[^"]*)", s\.(?:gate|platform|admin)\.Func\(s\.page`), "GET "+offeringsPath, "GET "+requestsPath),
		Write:   os.Getenv("PAGE_TOPS") == "write",
		Shots:   os.Getenv("PAGE_TOPS_SHOTS"),
		Chrome:  os.Getenv("CHROME_PATH"),
	})
}
