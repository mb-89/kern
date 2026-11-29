package kerntest_test

import (
	"strings"
	"testing"

	"kern/v4/index"
	"kern/v4/kerntest"
)

// ear is an I/O component that commits each event it hears as its output heard.
func ear() *index.Component {
	var commit index.Commit
	heard := index.Output("heard", "", "The last event heard, as <event> <payload>.")
	return index.Declare("ear", "Hears the host's events.", index.IO(), heard,
		index.Inlet(func(_ string, _ index.Reader, c index.Commit) error { commit = c; return nil }),
		index.Hears(func(_, event string, payload []byte) error {
			return commit(index.Write{Port: "heard", Value: event + " " + string(payload)})
		}),
	)
}

// A fake hands a host's event to the instance it started, and tells each
// write its component commits to OnWrite, a write made in the telling too.
func TestAFakeHearsEventsAndTellsItsWrites(t *testing.T) {
	t.Parallel()
	f, err := kerntest.New(ear())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Hear("PostToolUse", []byte("{}")); err == nil || !strings.Contains(err.Error(), "before it is started") {
		t.Fatalf("an unstarted fake heard an event: %v", err)
	}
	if err := f.Start("ear"); err != nil {
		t.Fatal(err)
	}
	var told []string
	f.OnWrite(func(w index.Write) {
		told = append(told, w.Port+": "+w.Value.(string))
		if w.Port == "heard" && len(told) == 1 {
			if err := f.Hear("Echo", []byte("again")); err != nil {
				t.Error(err)
			}
		}
	})
	if err := f.Hear("PostToolUse", []byte(`{"tool_name": "t"}`)); err != nil {
		t.Fatal(err)
	}
	if want := `heard: PostToolUse {"tool_name": "t"}|heard: Echo again`; strings.Join(told, "|") != want {
		t.Fatalf("OnWrite was told %q, want %q", told, want)
	}
	if got, _ := f.Out("heard"); got.V != "Echo again" {
		t.Fatalf("heard holds %+v", got)
	}
}
