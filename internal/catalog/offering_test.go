package catalog

import (
	"slices"
	"testing"
)

// An estate that keeps its offerings as svc_offering, calls how you get one
// way_in with its own words for it, and keeps its departments as org_unit
// with the request kind in desk_prefix.
func offeringMappings() Mappings {
	m := DefaultMappings()
	m[MapDepartments] = Mapping{Blueprint: "org_unit", Names: map[string]string{"request_kind": "desk_prefix", "request_scope": ""}}
	m[MapOfferings] = Mapping{Blueprint: "svc_offering", Names: map[string]string{"how": "way_in", "parent": "extends"}, Values: map[string]map[string]string{"how": {"do_it_yourself": "self", "ask_us": "ask"}}}
	return m
}

func TestOfferingsReadThroughTheirMapping(t *testing.T) {
	m := offeringMappings()
	got := Offerings(m.Normalize(MapOfferings, records(t, `[
		{"blueprint":"svc_offering","key":"hosting","title":"Hosting","fields":{"summary":" Run your app on the platform. ","level":"area","way_in":"ask","stage":"offered","audience":["developers","analysts"],"target_time":"two days","cost_to_you":"free","page":"https://docs.example.com/hosting"},"relations":{"department":[{"key":"platform"}],"team":[{"key":"it"}]}},
		{"blueprint":"svc_offering","key":"db","title":"A database","fields":{"level":"offering","way_in":"self","stage":"pilot","audience":"developers, analysts","action":"make_database","page":"javascript:alert(1)"},"relations":{"department":[{"key":"platform"}],"extends":[{"key":"hosting"}]}},
		{"blueprint":"svc_offering","key":"gone","title":"Gone","hidden":true}]`)))
	if len(got) != 2 {
		t.Fatalf("a hidden offering is not read: %+v", got)
	}
	host, db := got[0], got[1]
	if !host.Area || host.How != HowAsk || host.Summary != "Run your app on the platform." || host.Cost != "free" || host.Department != "platform" || host.Team != "it" || host.Page != "https://docs.example.com/hosting" || !slices.Equal(host.Audience, []string{"developers", "analysts"}) {
		t.Fatalf("hosting read as %+v", host)
	}
	if db.Area || db.How != HowYourself || db.Stage != StagePilot || db.Parent != "hosting" || db.Action != "make_database" || db.Page != "" || db.AudienceWords() != "developers, analysts" {
		t.Fatalf("the database read as %+v; a page that is no web address is dropped", db)
	}
	depts := Departments(m.Normalize(MapDepartments, records(t, `[
		{"blueprint":"org_unit","key":"platform","title":"Platform","fields":{"desk_prefix":"plat","request_scope":"ignored"}}]`)))
	if len(depts) != 1 || depts[0].RequestKind != "PLAT" || depts[0].RequestScope != "" {
		t.Fatalf("a part mapped to nothing is not read: %+v", depts)
	}
}

func TestTheServiceCatalogGroupsByDepartmentAndHidesWhatIsDone(t *testing.T) {
	offerings := []Offering{
		{Key: "hosting", Title: "Hosting", Area: true, Department: "platform", Stage: StageOffered},
		{Key: "db", Title: "Databases", Department: "platform", Parent: "hosting"},
		{Key: "pg", Title: "Postgres", Department: "platform", Parent: "db"},
		{Key: "backup", Title: "Backups", Department: "platform", Stage: StageRetired},
		{Key: "restore", Title: "Restores", Department: "platform", Parent: "backup"},
		{Key: "ai", Title: "Agents", Department: "platform", Stage: StagePlanned},
		{Key: "laptop", Title: "A laptop", Department: "it"},
		{Key: "loop", Title: "Loop", Department: "platform", Parent: "loop2"},
		{Key: "loop2", Title: "Loop two", Department: "platform", Parent: "loop"},
		{Key: "stray", Title: "Stray", Department: "nowhere"},
	}
	departments := []Department{{Key: "platform", Name: "Platform"}, {Key: "it", Name: "IT"}}

	people := ServiceCatalog(offerings, departments, false)
	if len(people) != 3 || people[0].Department.Name != "IT" || people[1].Department.Name != "Platform" || people[2].Department.Key != OtherKey {
		t.Fatalf("departments by name, Other last: %+v", people)
	}
	var tops []string
	for _, e := range people[1].Entries {
		tops = append(tops, e.Key)
	}
	// Areas first; a restore whose parent is retired stands alone; a loop
	// of parents still shows each once.
	if !slices.Equal(tops, []string{"hosting", "loop", "loop2", "restore"}) {
		t.Fatalf("platform's top offerings are %v", tops)
	}
	host := people[1].Entries[0]
	if len(host.Extends) != 2 || host.Extends[0].Key != "db" || host.Extends[1].Key != "pg" {
		t.Fatalf("everything that extends hosting, however deep, is under it: %+v", host.Extends)
	}
	count := 0
	for _, g := range people {
		for _, e := range g.Entries {
			count += 1 + len(e.Extends)
			if e.Key == "backup" || e.Key == "ai" {
				t.Fatalf("%s is not shown to people", e.Key)
			}
		}
	}
	if count != 8 {
		t.Fatalf("%d offerings shown to people", count)
	}

	admins := ServiceCatalog(offerings, departments, true)
	if i := slices.IndexFunc(admins[1].Entries, func(e OfferingEntry) bool { return e.Key == "ai" }); i < 0 || admins[1].Entries[i].StageWords() != "Planned" {
		t.Fatal("an admin sees a planned offering, marked")
	}
	if _, ok := OfferingOf(offerings, "ai", false); ok {
		t.Fatal("a planned offering is no one's but an admin's to find")
	}
	if _, ok := OfferingOf(offerings, "backup", true); ok {
		t.Fatal("a retired offering is no one's to find")
	}
}

func TestAnAskGoesWhereItsDepartmentSays(t *testing.T) {
	departments := []Department{{Key: "hr", Name: "People", RequestKind: "HRREQ"}, {Key: "platform", Name: "Platform", RequestKind: "PREQ", RequestScope: "platform"}}
	portal := RequestRoute{Kind: "REQ", Scope: "estate"}
	for dept, want := range map[string]RequestRoute{
		"hr":       {Kind: "HRREQ", Scope: "estate"},
		"platform": {Kind: "PREQ", Scope: "platform"},
		"nowhere":  portal,
	} {
		if got := RouteOf(Offering{Department: dept}, departments, portal); got != want {
			t.Fatalf("%s routes to %+v, want %+v", dept, got, want)
		}
	}
	if RouteOf(Offering{Department: "hr"}, departments, RequestRoute{}).Complete() {
		t.Fatal("a route with no scope is not complete")
	}
	for how, askable := range map[How]bool{HowAsk: true, HowTalk: true, HowYourself: false, "": false} {
		if (Offering{How: how, Stage: StageOffered}).Askable() != askable {
			t.Fatalf("%q askable should be %v", how, askable)
		}
	}
	if (Offering{How: HowAsk, Stage: StagePlanned}).Askable() {
		t.Fatal("a planned offering takes no asks")
	}
}
