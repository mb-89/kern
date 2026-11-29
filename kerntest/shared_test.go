package kerntest_test

import (
	"reflect"
	"strings"
	"testing"

	"kern/v4/index"
	"kern/v4/kerntest"
)

// wired is the reader, counter and lines wiring with its wires: reader's
// numbers read counter's, and reader's post asks lines' append.
func wired(t *testing.T, extra string) index.Wiring {
	t.Helper()
	w, err := index.ParseWiring([]byte(`
[instances.reader]
component = "reader"

[instances.counter]
component = "counter"

[instances.lines]
component = "lines"
` + extra + `
[wires]
"reader.numbers" = "counter.numbers"
"reader.post" = "lines.append"
`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestTheSharedNamesAreDerivedFromTheDeclarationsAndTheWiring(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	got, err := kerntest.SharedNames(wired(t, ""), reader.Component, count.Component, ledger.Component)
	if err != nil {
		t.Fatal(err)
	}
	want := []kerntest.Shared{
		{Reader: "reader", ReaderComponent: "reader", Writer: "counter", WriterComponent: "counter", Port: "numbers", Out: "numbers", Name: "counter/numbers"},
		{Reader: "reader", ReaderComponent: "reader", Writer: "lines", WriterComponent: "lines", Port: "post", Out: "append", Request: true, Name: "lines.append"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the shared names are\n%+v\nwant\n%+v", got, want)
	}
	// A config key and an instance's own names are shared with no other instance.
	for _, s := range got {
		if s.Reader == s.Writer {
			t.Errorf("%s is shared with itself", s)
		}
	}
}

func TestASwitchedOffReaderSharesNoName(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	w := wired(t, "")
	for i := range w.Instances {
		if w.Instances[i].Name == "reader" {
			w.Instances[i].Enabled = false
		}
	}
	got, err := kerntest.SharedNames(w, reader.Component, count.Component, ledger.Component)
	if err != nil || len(got) != 0 {
		t.Errorf("a switched-off reader shares %v, %v", got, err)
	}
}

func TestABrokenWiringIsRefusedAsTheIndexRefusesIt(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	_, err := kerntest.SharedNames(wiring(t, "reader", "counter", "lines"), reader.Component, count.Component, ledger.Component)
	if err == nil || !strings.Contains(err.Error(), "input reader.numbers is bound to nothing") {
		t.Errorf("an unwired reader answered %v", err)
	}
}
