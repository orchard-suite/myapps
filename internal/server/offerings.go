package server

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/orchard-suite/platformkit/v3/door"

	"github.com/orchard-suite/myapps/internal/catalog"
	"github.com/orchard-suite/myapps/internal/vantage"
)

// The Services page: what each department offers, read from the estate's
// service catalog in Orrery, and the way to get each. Do it yourself opens
// the offering's Orrery action, as Things you can do does. Ask files a
// request in Vantage for the person the front door signed in, in the
// request kind and scope the offering's department names, or the portal's
// own. Nothing the browser sends names the person, the kind, or the scope.

const offeringsPath = "/offerings"

// Bounds of an ask, inside what the hub takes.
const (
	maxAskTitle = 200
	maxAskBody  = 16000
	maxAskForm  = 128 << 10
)

// itemKey is the shape of a Vantage item's key, the only thing a sent ask
// carries back to the page.
var itemKey = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,11}-[0-9]{1,9}$`)

// offeringsOn says whether the estate maps a service catalog.
func offeringsOn(d catalog.Directory) bool { return d.Mappings.Blueprint(catalog.MapOfferings) != "" }

// asksOn says whether asks can be filed: a hub to file them in, and the
// portal's own origin to tell its pages from another site's.
func (s *Server) asksOn() bool { return s.asks != nil && s.cfg.PublicURL != "" }

// askForm is an ask as it is drawn again after a send that did not go.
type askForm struct {
	Offering, Title, Body, Error string
}

// offeringView is one offering as the page draws it.
type offeringView struct {
	catalog.Offering
	TeamName string
	// DoURL opens its action, when the person may run it.
	DoURL string
	// CanAsk is true when an ask about it can be filed, and the page is
	// not a view as someone else.
	CanAsk bool
	// Form is an ask about it drawn again, with why it did not go.
	Form askForm
}

type entryView struct {
	Item    offeringView
	Extends []offeringView
}

type offeringGroupView struct {
	Department catalog.Department
	Entries    []entryView
}

// offeringViews lays the person's offerings out for the page.
func (s *Server) offeringViews(r *http.Request, d catalog.Directory, admin bool, form askForm) []offeringGroupView {
	_, viewing := viewingFrom(r.Context())
	teams := make(map[string]string, len(d.Teams))
	for _, t := range d.Teams {
		teams[t.Key] = t.Name
	}
	runnable := map[string]string{}
	for _, a := range s.actions.For(r.Context(), door.From(r.Context()).Email) {
		runnable[a.ID] = a.URL
	}
	view := func(o catalog.Offering) offeringView {
		v := offeringView{Offering: o, TeamName: teams[o.Team]}
		if o.How == catalog.HowYourself && o.Action != "" {
			v.DoURL = runnable[o.Action]
		}
		v.CanAsk = !viewing && s.asksOn() && o.Askable() && catalog.RouteOf(o, d.Departments, s.cfg.Requests).Complete()
		if form.Offering == o.Key {
			v.Form = form
		}
		return v
	}
	var out []offeringGroupView
	for _, g := range catalog.ServiceCatalog(d.Offerings, d.Departments, admin) {
		gv := offeringGroupView{Department: g.Department}
		for _, e := range g.Entries {
			ev := entryView{Item: view(e.Offering)}
			for _, x := range e.Extends {
				ev.Extends = append(ev.Extends, view(x))
			}
			gv.Entries = append(gv.Entries, ev)
		}
		out = append(out, gv)
	}
	return out
}

func (s *Server) pageOfferings(w http.ResponseWriter, r *http.Request) {
	asked := r.URL.Query().Get("asked")
	if !itemKey.MatchString(asked) {
		asked = ""
	}
	s.drawOfferings(w, r, http.StatusOK, askForm{}, asked)
}

func (s *Server) drawOfferings(w http.ResponseWriter, r *http.Request, status int, form askForm, asked string) {
	snap := s.cache.Get(r.Context())
	if !offeringsOn(snap.Value) {
		s.message(w, r, http.StatusNotFound, "No services listed", "This organization lists no services here yet.")
		return
	}
	_, viewing := viewingFrom(r.Context())
	groups := s.offeringViews(r, snap.Value, door.From(r.Context()).Has(AdminRole), form)
	count := 0
	for _, g := range groups {
		for _, e := range g.Entries {
			count += 1 + len(e.Extends)
		}
	}
	s.render(w, r, status, "offerings", map[string]any{
		"Groups":  groups,
		"Count":   count,
		"Asked":   asked,
		"Viewing": viewing,
		"Catalog": catalogState(snap),
	})
}

// askOffering files the person's ask about one offering. The path names the
// offering, the form carries the title and the words, and nothing else in
// it is read.
func (s *Server) askOffering(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	r.Body = http.MaxBytesReader(w, r.Body, maxAskForm)
	if err := r.ParseForm(); err != nil {
		s.drawOfferings(w, r, http.StatusBadRequest, askForm{Offering: key, Error: "The form could not be read. It may be too long."}, "")
		return
	}
	form := askForm{Offering: key, Title: strings.TrimSpace(r.PostForm.Get("title")), Body: strings.TrimSpace(r.PostForm.Get("body"))}
	d := s.cache.Get(r.Context()).Value
	o, ok := catalog.OfferingOf(d.Offerings, key, door.From(r.Context()).Has(AdminRole))
	route := catalog.RouteOf(o, d.Departments, s.cfg.Requests)
	if !ok || !offeringsOn(d) || !o.Askable() || !route.Complete() {
		s.log.WarnContext(r.Context(), "ask refused: not an offering this person may ask for", "offering", key)
		s.message(w, r, http.StatusNotFound, "No such service", "There is no service by that name that you may ask for.")
		return
	}
	switch {
	case utf8.RuneCountInString(form.Title) < 3:
		form.Error = "Give your ask a short title."
	case utf8.RuneCountInString(form.Title) > maxAskTitle:
		form.Error = "Keep the title under 200 characters."
	case utf8.RuneCountInString(form.Body) > maxAskBody:
		form.Error = "Say it in under 16,000 characters."
	}
	if form.Error != "" {
		s.drawOfferings(w, r, http.StatusBadRequest, form, "")
		return
	}
	filed, err := s.asks.File(r.Context(), vantage.Ask{
		Asker:    door.From(r.Context()).Email,
		Title:    form.Title,
		Body:     form.Body,
		Kind:     route.Kind,
		Scope:    route.Scope,
		Offering: o.Key,
		Way:      string(o.How),
	})
	if errors.Is(err, vantage.ErrUnknownAsker) {
		s.log.InfoContext(r.Context(), "ask refused: the hub holds no such person", "offering", o.Key)
		form.Error = "Vantage does not know you yet. Sign in to Vantage once, then send this again."
		s.drawOfferings(w, r, http.StatusUnprocessableEntity, form, "")
		return
	}
	if err != nil {
		s.log.ErrorContext(r.Context(), "ask failed", "offering", o.Key, "kind", route.Kind, "error", err)
		form.Error = "Your ask could not be filed, so nothing was sent. Your words are still here. Try again in a minute."
		s.drawOfferings(w, r, http.StatusBadGateway, form, "")
		return
	}
	s.log.InfoContext(r.Context(), "ask filed", "offering", o.Key, "kind", route.Kind, "way", o.How, "item", filed)
	http.Redirect(w, r, offeringsPath+"?asked="+url.QueryEscape(filed)+"#o-"+url.PathEscape(o.Key), http.StatusSeeOther)
}
