package index_test

import (
	"strings"
	"testing"

	"kern/v4/index"
)

// An output served under one name carries the name and when an agent reads
// it into the catalog, beside the name the wiring binds it to; one served
// without saying when an agent reads it is refused.
func TestAServedOutputReachesTheCatalog(t *testing.T) {
	queue := index.Output("open", "", "Everything open.").Served("work-queue", "Use it to see what is open.")
	comp := index.Declare("queue", "The work queue.", queue)
	w, err := index.ParseWiring([]byte("[instances.queue]\ncomponent = \"queue\"\n\n[wires]\n\"queue.open\" = \"queue/open\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := index.Collect(w, comp)
	if err != nil {
		t.Fatal(err)
	}
	out := c.Instances[0].Outputs[0]
	if out.Serve != "work-queue" || out.ServeMCP != "Use it to see what is open." || out.Name != "queue/open" {
		t.Fatalf("the catalog holds %+v", out)
	}
	bare := index.Declare("queue", "The work queue.", index.Output("open", "", "Everything open.").Served("work-queue", " "))
	if _, err := index.Collect(w, bare); err == nil || !strings.Contains(err.Error(), "output open is served as work-queue, and says not when an agent reads it") {
		t.Fatalf("a served output without its mcp line answers %v", err)
	}
}
