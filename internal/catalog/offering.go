package catalog

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/orchard-suite/platformkit/v3/orrery"
)

// A service offering is something a department or a team offers the rest
// of the organization: an area, or an offering that extends one. The estate
// keeps them in its own blueprint, which the offerings mapping names, and
// says which department owns each. My Apps lists them and lets a person
// ask for one; it decides nothing about them.

// How is how a person gets an offering.
type How string

const (
	HowYourself How = "do_it_yourself"
	HowAsk      How = "ask_us"
	HowTalk     How = "talk_to_us"
)

// Stage is where an offering is in its life.
type Stage string

const (
	StagePlanned  Stage = "planned"
	StagePilot    Stage = "pilot"
	StageOffered  Stage = "offered"
	StageRetiring Stage = "retiring"
	StageRetired  Stage = "retired"
)

// Offering is one service offering, read through the offerings mapping.
type Offering struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// Area is true for an area, which offerings extend.
	Area       bool     `json:"area,omitempty"`
	How        How      `json:"how,omitempty"`
	Stage      Stage    `json:"stage,omitempty"`
	Audience   []string `json:"audience,omitempty"`
	TargetTime string   `json:"targetTime,omitempty"`
	Cost       string   `json:"cost,omitempty"`
	Page       string   `json:"page,omitempty"`
	// Action is the Orrery action that does it, for do it yourself.
	Action     string `json:"action,omitempty"`
	Department string `json:"department,omitempty"`
	Team       string `json:"team,omitempty"`
	Parent     string `json:"parent,omitempty"`
}

// Offerings reads the offerings mapping's records, in My Apps' names.
func Offerings(records []orrery.Record) []Offering {
	out := make([]Offering, 0, len(records))
	for _, r := range records {
		if r.Hidden || r.Key == "" {
			continue
		}
		o := Offering{
			Key:        r.Key,
			Title:      cmp.Or(strings.TrimSpace(r.Title), r.Key),
			Summary:    strings.TrimSpace(r.String("summary")),
			Area:       r.String("level") == "area",
			How:        How(r.String("how")),
			Stage:      Stage(r.String("stage")),
			Audience:   wordsOf(r.Fields["audience"]),
			TargetTime: strings.TrimSpace(r.String("target_time")),
			Cost:       r.String("cost_to_you"),
			Page:       webAddress(r.String("page")),
			Action:     strings.TrimSpace(r.String("action")),
		}
		if ref, ok := r.Related("department"); ok {
			o.Department = ref.Key
		}
		if ref, ok := r.Related("team"); ok {
			o.Team = ref.Key
		}
		if ref, ok := r.Related("parent"); ok && ref.Key != r.Key {
			o.Parent = ref.Key
		}
		out = append(out, o)
	}
	return out
}

// wordsOf reads a list of plain words: an array, or one comma separated
// string.
func wordsOf(raw json.RawMessage) []string {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil
		}
		list = strings.Split(one, ",")
	}
	var out []string
	for _, w := range list {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// webAddress is an address a page may link: http or https only.
func webAddress(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	return ""
}

// Shown says whether a viewer sees the offering: never a retired one, and
// a planned one only for an admin.
func (o Offering) Shown(admin bool) bool {
	switch o.Stage {
	case StageRetired:
		return false
	case StagePlanned:
		return admin
	}
	return true
}

// Askable says whether a person may ask for it: one people ask or talk to
// a team for, that is offered today.
func (o Offering) Askable() bool {
	return (o.How == HowAsk || o.How == HowTalk) && o.Stage != StagePlanned && o.Stage != StageRetired
}

// HowWords is how a person gets it, in words.
func (o Offering) HowWords() string {
	switch o.How {
	case HowYourself:
		return "Do it yourself"
	case HowAsk:
		return "Ask us"
	case HowTalk:
		return "Talk to us"
	}
	return ""
}

// CostWords is what it costs the person, in words.
func (o Offering) CostWords() string {
	switch o.Cost {
	case "free":
		return "Free"
	case "charged_to_program":
		return "Charged to your program"
	case "quoted":
		return "Quoted"
	}
	return ""
}

// StageWords marks a stage that is not plainly offered.
func (o Offering) StageWords() string {
	switch o.Stage {
	case StagePlanned:
		return "Planned"
	case StagePilot:
		return "Pilot"
	case StageRetiring:
		return "Retiring"
	}
	return ""
}

// AudienceWords is who it is for, as one line.
func (o Offering) AudienceWords() string { return strings.Join(o.Audience, ", ") }

// Department is a department that owns offerings, and where asks about
// them go when it says.
type Department struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// RequestKind and RequestScope are the Vantage request kind and scope
	// its asks go to; empty takes the portal's own.
	RequestKind  string `json:"requestKind,omitempty"`
	RequestScope string `json:"requestScope,omitempty"`
}

// Departments reads the departments mapping's records.
func Departments(records []orrery.Record) []Department {
	out := make([]Department, 0, len(records))
	for _, r := range records {
		if r.Hidden || r.Key == "" {
			continue
		}
		out = append(out, Department{
			Key:          r.Key,
			Name:         cmp.Or(strings.TrimSpace(r.Title), r.Key),
			RequestKind:  strings.ToUpper(strings.TrimSpace(r.String("request_kind"))),
			RequestScope: strings.TrimSpace(r.String("request_scope")),
		})
	}
	return out
}

// RequestRoute is where an ask goes in Vantage: a request kind and a scope.
type RequestRoute struct {
	Kind, Scope string
}

// Complete says the route names both.
func (r RequestRoute) Complete() bool { return r.Kind != "" && r.Scope != "" }

// RouteOf is where an ask about an offering goes: its department's kind
// and scope, each falling back to the portal's own.
func RouteOf(o Offering, departments []Department, fallback RequestRoute) RequestRoute {
	route := fallback
	if i := slices.IndexFunc(departments, func(d Department) bool { return d.Key == o.Department }); i >= 0 {
		route.Kind = cmp.Or(departments[i].RequestKind, route.Kind)
		route.Scope = cmp.Or(departments[i].RequestScope, route.Scope)
	}
	return route
}

// OfferingEntry is one offering at the top of a department, with the
// offerings that extend it.
type OfferingEntry struct {
	Offering
	Extends []Offering
}

// OfferingGroup is one department's offerings.
type OfferingGroup struct {
	Department Department
	Entries    []OfferingEntry
}

// ServiceCatalog lays the offerings a viewer sees out by department: each
// top offering, areas first, with every offering that extends it, however
// deep, under it. An offering whose parent the viewer does not see stands
// at the top, and so does each offering in a loop of parents. A department
// the hub does not hold goes under Other, last.
func ServiceCatalog(offerings []Offering, departments []Department, admin bool) []OfferingGroup {
	shown := map[string]Offering{}
	for _, o := range offerings {
		if o.Shown(admin) {
			shown[o.Key] = o
		}
	}
	// top is the offering an offering stands under: its furthest shown
	// ancestor, or itself when a loop of parents leaves it none.
	top := func(o Offering) string {
		at := o
		for seen := map[string]bool{at.Key: true}; ; {
			p, ok := shown[at.Parent]
			if !ok {
				return at.Key
			}
			if seen[p.Key] {
				return o.Key
			}
			seen[p.Key] = true
			at = p
		}
	}
	entries := map[string]*OfferingEntry{}
	var order []string
	for _, o := range offerings {
		if _, ok := shown[o.Key]; ok && top(o) == o.Key {
			entries[o.Key] = &OfferingEntry{Offering: o}
			order = append(order, o.Key)
		}
	}
	for _, o := range offerings {
		if _, ok := shown[o.Key]; !ok {
			continue
		}
		if t := top(o); t != o.Key {
			entries[t].Extends = append(entries[t].Extends, o)
		}
	}
	known := map[string]Department{}
	for _, d := range departments {
		known[d.Key] = d
	}
	other := Department{Key: OtherKey, Name: "Other offerings"}
	groups := map[string]*OfferingGroup{}
	for _, key := range order {
		e := entries[key]
		slices.SortFunc(e.Extends, byTitle)
		d, ok := known[e.Department]
		if !ok {
			d = other
		}
		g := groups[d.Key]
		if g == nil {
			g = &OfferingGroup{Department: d}
			groups[d.Key] = g
		}
		g.Entries = append(g.Entries, *e)
	}
	out := make([]OfferingGroup, 0, len(groups))
	for _, g := range groups {
		slices.SortFunc(g.Entries, func(x, y OfferingEntry) int {
			if x.Area != y.Area {
				if x.Area {
					return -1
				}
				return 1
			}
			return byTitle(x.Offering, y.Offering)
		})
		out = append(out, *g)
	}
	slices.SortFunc(out, func(x, y OfferingGroup) int {
		if (x.Department.Key == OtherKey) != (y.Department.Key == OtherKey) {
			if x.Department.Key == OtherKey {
				return 1
			}
			return -1
		}
		return cmp.Compare(strings.ToLower(x.Department.Name), strings.ToLower(y.Department.Name))
	})
	return out
}

func byTitle(x, y Offering) int {
	return cmp.Or(cmp.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title)), cmp.Compare(x.Key, y.Key))
}

// OfferingOf is the offering with this key, among those a viewer sees.
func OfferingOf(offerings []Offering, key string, admin bool) (Offering, bool) {
	i := slices.IndexFunc(offerings, func(o Offering) bool { return o.Key == key && o.Shown(admin) })
	if i < 0 {
		return Offering{}, false
	}
	return offerings[i], true
}
