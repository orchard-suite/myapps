package server

import (
	"encoding/json"
	"testing"

	"github.com/orchard-suite/platformkit/v3/guard/guardtest"

	"github.com/orchard-suite/myapps/internal/vantage"
)

func TestEveryPortIsShut(t *testing.T) {
	h := newHarnessWith(t, "", func(c *Config, p *Parts) {
		p.Asks = &vantage.Client{}
		c.Requests.Kind, c.Requests.Scope = "REQ", "it"
	})
	if !h.srv.asksOn() || !h.srv.requestsOn() {
		t.Fatal("the walk misses the routes that are off")
	}
	guardtest.Shut(t, h.srv.session())
	guardtest.Shut(t, h.srv.open())
}

func TestOnlyThePlatformTeamPicksALens(t *testing.T) {
	h := newHarness(t, "")
	ask := func(role string) (out landscapeAnswer) {
		if err := json.Unmarshal(h.get("/v1/landscape?lens=plat_pillar", role).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := ask("Platform"); out.Lens.Blueprint != "plat_pillar" || len(out.Sources) == 0 {
		t.Errorf("the platform team got %q with %d sources", out.Lens.Blueprint, len(out.Sources))
	}
	out := ask("Viewer")
	if out.Lens.Blueprint == "plat_pillar" || len(out.Sources) != 0 {
		t.Errorf("a viewer got %q with %d sources", out.Lens.Blueprint, len(out.Sources))
	}
	for _, c := range out.Cards {
		if c.App == "" {
			t.Errorf("a viewer got %s, which is no application", c.Key)
		}
	}
}
