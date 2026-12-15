package vantage

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Request is one request a person filed, as the hub lists it to My Apps.
type Request struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// State is the request's state on the hub's request lifecycle.
	State string `json:"state"`
	// Workspace is the slug of the space that holds it, for its link.
	Workspace string `json:"workspace"`
	// Updated is the day it last changed, as YYYY-MM-DD in the hub's time
	// zone.
	Updated string `json:"updated"`
	// Link is its page on the hub, which its asker may open.
	Link string `json:"-"`
}

// The tones a status is drawn in.
const (
	ToneWorking = "working"
	ToneWaiting = "waiting"
	ToneDone    = "done"
	ToneStopped = "stopped"
)

// Status is a request's state in plain words, and the tone to draw it in.
type Status struct {
	Words string
	Tone  string
}

// statuses are the states of the hub's request lifecycle as a person reads
// them. A request is accepted once it is work on a plan; the hub tells its
// asker again when that work is done.
var statuses = map[string]Status{
	"new":       {"Received", ToneWorking},
	"triaging":  {"Being looked at", ToneWorking},
	"triaged":   {"Waiting for someone to decide", ToneWaiting},
	"accepted":  {"Accepted: it is planned work now", ToneDone},
	"declined":  {"Declined", ToneStopped},
	"duplicate": {"Already asked by someone else", ToneDone},
}

// Status is the request's state in plain words. A state this version does
// not know reads as being worked on.
func (r Request) Status() Status {
	if s, ok := statuses[r.State]; ok {
		return s
	}
	return Status{"Being worked on", ToneWorking}
}

// mineLimit is how many of a person's requests are listed, newest first.
const mineLimit = 50

// Mine lists the requests one person filed in one request kind, newest
// first. My Apps reads only the kinds the hub lets its module app work.
func (c *Client) Mine(ctx context.Context, asker, kind string) ([]Request, error) {
	token, err := c.signIn(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{
		"query":  {fmt.Sprintf("kind: %s asker: %s limit: %d", kind, asker, mineLimit)},
		"fields": {"key,title,state,workspace,updated"},
	}
	var out struct {
		Rows []Request `json:"rows"`
	}
	if err := c.call(ctx, "list", http.MethodGet, c.cfg.URL+"/api/v1/items?"+q.Encode(), token, nil, &out); err != nil {
		return nil, err
	}
	for i := range out.Rows {
		out.Rows[i].Link = c.cfg.URL + "/w/" + url.PathEscape(out.Rows[i].Workspace) + "/work/" + url.PathEscape(out.Rows[i].Key)
	}
	slices.SortStableFunc(out.Rows, func(a, b Request) int { return strings.Compare(b.Updated, a.Updated) })
	return out.Rows, nil
}

// Day is the day it last changed, as a person reads it, or nothing when
// the hub sent no day.
func (r Request) Day() string {
	d, err := time.Parse(time.DateOnly, r.Updated)
	if err != nil {
		return ""
	}
	return d.Format("2 Jan 2006")
}

// Heading is the request's title, never empty.
func (r Request) Heading() string {
	if t := strings.TrimSpace(r.Title); t != "" {
		return t
	}
	return r.Key
}
