package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/orchard-suite/platformkit/v3/door"

	"github.com/orchard-suite/myapps/internal/catalog"
	"github.com/orchard-suite/myapps/internal/vantage"
)

// A signed-in person reports a problem with an application, or asks for a
// change to it, and sees what became of everything they sent. Each report
// is a request in Vantage, filed for them in the portal's request kind and
// scope; the people and agents there shape it, decide it, and tell them.
// This page only hands the hub the person's words and reads their requests
// back. The person is always the one the front door signed in: nothing the
// browser sends names them.

const requestsPath = "/requests"

// maxRequestForm bounds the form a send carries: the longest words,
// form-encoded, with room to spare.
const maxRequestForm = 128 << 10

// The bounds of a report's words.
const (
	minRequestText = 10
	maxRequestText = 16000
)

// maxUserAgent is how much of a browser's name is passed on.
const maxUserAgent = 300

// requestsOn says whether reports can be filed: a hub, the portal's own
// request kind and scope, and the portal's own origin to tell its pages
// from another site's.
func (s *Server) requestsOn() bool { return s.asksOn() && s.cfg.Requests.Complete() }

// requestForm is the form as it is drawn again after a send that did not
// go: what was picked, what was written, and why it did not go.
type requestForm struct {
	App, Text, Error string
}

// reportable are the person's tiles: the applications they may report on.
func (s *Server) reportable(r *http.Request) []catalog.App {
	_, apps := s.visible(r)
	return apps
}

func (s *Server) pageRequests(w http.ResponseWriter, r *http.Request) {
	s.drawRequests(w, r, http.StatusOK, requestForm{App: r.URL.Query().Get("app")})
}

// drawRequests draws the form and the person's requests. A view as someone
// else draws neither: the hub is only ever asked about the person the
// front door signed in.
func (s *Server) drawRequests(w http.ResponseWriter, r *http.Request, status int, form requestForm) {
	data := map[string]any{"Form": form, "Sent": r.Method == http.MethodGet && r.URL.Query().Get("sent") != ""}
	if _, viewing := viewingFrom(r.Context()); viewing {
		data["Viewing"] = true
		s.render(w, r, status, "requests", data)
		return
	}
	mine, err := s.asks.Mine(r.Context(), door.From(r.Context()).Email, s.cfg.Requests.Kind)
	if err != nil {
		s.log.WarnContext(r.Context(), "requests read failed", "error", err)
		data["ListFailed"] = true
	}
	data["Apps"] = s.reportable(r)
	data["Mine"] = mine
	s.render(w, r, status, "requests", data)
}

// sendRequest files the person's words about one of their applications.
// The form names the application and carries the words, and nothing else
// in it is read. The title is the start of their words; the body carries
// the words, then which app it is about and the browser it came from.
func (s *Server) sendRequest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestForm)
	if err := r.ParseForm(); err != nil {
		s.drawRequests(w, r, http.StatusBadRequest, requestForm{Error: "The form could not be read. It may be too long."})
		return
	}
	form := requestForm{App: r.PostForm.Get("app"), Text: strings.TrimSpace(r.PostForm.Get("text"))}
	apps := s.reportable(r)
	i := slices.IndexFunc(apps, func(a catalog.App) bool { return a.Key == form.App })
	switch {
	case i < 0:
		s.log.WarnContext(r.Context(), "request refused: not an app this person may report on")
		form.Error = "Pick one of your apps."
	case utf8.RuneCountInString(form.Text) < minRequestText:
		form.Error = "Say a little more: what you did, what you saw, and what you expected."
	case utf8.RuneCountInString(form.Text) > maxRequestText:
		form.Error = "Say it in under 16,000 characters."
	}
	if form.Error != "" {
		s.drawRequests(w, r, http.StatusBadRequest, form)
		return
	}
	app := apps[i]
	agent := r.UserAgent()
	if len(agent) > maxUserAgent {
		agent = agent[:maxUserAgent]
	}
	filed, err := s.asks.File(r.Context(), vantage.Ask{
		Asker: door.From(r.Context()).Email,
		Title: requestTitle(app, form.Text),
		Body:  requestBody(app, form.Text, agent),
		Kind:  s.cfg.Requests.Kind,
		Scope: s.cfg.Requests.Scope,
	})
	if errors.Is(err, vantage.ErrUnknownAsker) {
		s.log.InfoContext(r.Context(), "request refused: the hub holds no such person", "app", app.Key)
		form.Error = "Vantage does not know you yet. Sign in to Vantage once, then send this again."
		s.drawRequests(w, r, http.StatusUnprocessableEntity, form)
		return
	}
	if err != nil {
		s.log.ErrorContext(r.Context(), "request send failed", "app", app.Key, "error", err)
		form.Error = "Your request could not be filed, so nothing was sent. Your words are still here. Try again in a minute."
		s.drawRequests(w, r, http.StatusBadGateway, form)
		return
	}
	s.log.InfoContext(r.Context(), "request sent", "app", app.Key, "item", filed)
	http.Redirect(w, r, requestsPath+"?sent=1#mine", http.StatusSeeOther)
}

// titleRunes is how much of a person's words stand in for a title.
const titleRunes = 80

// requestTitle is the app's name and the first line of the words.
func requestTitle(app catalog.App, text string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if runes := []rune(line); len(runes) > titleRunes {
		line = strings.TrimSpace(string(runes[:titleRunes])) + "..."
	}
	return app.Title + ": " + line
}

// requestBody is the person's words, then what it is about.
func requestBody(app catalog.App, text, agent string) string {
	var b strings.Builder
	b.WriteString(text)
	b.WriteString("\n\n---\n\n")
	fmt.Fprintf(&b, "- App: %s", app.Title)
	if app.URL != "" {
		fmt.Fprintf(&b, " (%s)", app.URL)
	}
	if app.Repository != "" {
		fmt.Fprintf(&b, "\n- Repository: %s", app.Repository)
	}
	if agent != "" {
		fmt.Fprintf(&b, "\n- Browser: %s", agent)
	}
	b.WriteString("\n- Sent from My Apps.\n")
	return b.String()
}
