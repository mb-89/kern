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

func TestEverySharedNameIsPooledAndMet(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	if err := kerntest.CheckShared(wired(t, ""), reader, count, ledger); err != nil {
		t.Fatal(err)
	}
}

func TestASharedNameTheReaderStatesNoExpectationOfIsRefused(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	// The reader states what it relies on of its requests, but nothing of the numbers it reads.
	reader.File = writeFile(t, "reader.expect.toml", readerExpects[strings.Index(readerExpects, "[[expect]]\nname = \"lines.append\""):])
	err := kerntest.CheckShared(wired(t, ""), reader, count, ledger)
	want := `unpooled: reader.numbers reads counter/numbers, which counter.numbers writes, and ` + reader.File + ` states no expectation on its port numbers`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the check answered %v, want %q", err, want)
	}
	// Check alone, which sees only the expectations that stand, passes it.
	if err := kerntest.Check(wired(t, ""), reader, count, ledger); err != nil {
		t.Errorf("Check refused: %v", err)
	}
	// A reader with no expectation file at all is named as such.
	reader.File = ""
	err = kerntest.CheckShared(wired(t, ""), reader, count, ledger)
	want = `unpooled: reader.post asks lines.append, and reader, with no expectation file, states no expectation on its request port post`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the check answered %v, want %q", err, want)
	}
}

func TestASharedNameItsWriterClaimsNotOnTheWiredPortIsRefused(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	count.File = writeFile(t, "counter.expect.toml", "[[claim]]\nname = \"counts\"\nport = \"numbers\"\n")
	err := kerntest.CheckShared(wired(t, ""), reader, count, ledger)
	want := `unpooled: reader.numbers reads counter/numbers, which counter.numbers writes, and ` + count.File + ` claims no name "numbers" on its port numbers`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the check answered %v, want %q", err, want)
	}
}

// The acceptance of kern#77: a reader whose expectation its wired writer does
// not meet fails the writer's test.
func TestAReaderWhoseExpectationItsWriterDoesNotMeetFailsTheWritersTest(t *testing.T) {
	t.Parallel()
	reader, count, ledger := modules(t)
	count.Given = map[string]kerntest.Setup{"numbers stand": func(*kerntest.Fake) error { return nil }} // it counts nothing
	err := kerntest.CheckShared(wired(t, ""), reader, count, ledger)
	want := `unmet: name "numbers": counter does not meet expect 2 (port numbers, given "numbers stand") of ` + reader.File
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the check answered %v, want %q", err, want)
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
