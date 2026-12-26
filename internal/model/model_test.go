package model

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vtalla-hq/borderline/internal/people"
)

func TestLocationValidate(t *testing.T) {
	ev := []LocationEvidence{{MethodIPDatabase, "test"}}
	yes, no, unknown := Fact{Yes, Likely}, Fact{No, Confirmed}, Fact{UnknownAnswer, UnknownGrade}
	tests := []struct {
		name           string
		quebec, canada Fact
		ok             bool
	}{
		{"Montreal", no, no, true},
		{"Toronto", yes, no, true},
		{"Virginia", yes, yes, true},
		{"somewhere in Canada", unknown, no, true},
		{"outside Quebec, country unknown", yes, unknown, true},
		{"nothing known", unknown, unknown, true},
		{"left Canada but not Quebec", no, yes, false},
		{"left Canada, Quebec unknown", unknown, yes, false},
		{"in Quebec, Canada unknown", no, unknown, false},
		{"unknown with a grade", Fact{UnknownAnswer, Likely}, unknown, false},
		{"answer without a grade", Fact{Yes, UnknownGrade}, no, false},
		{"zero value", Fact{}, Fact{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Location{LeftQuebec: tt.quebec, LeftCanada: tt.canada, Evidence: ev}.Validate()
			if (err == nil) != tt.ok {
				t.Errorf("got %v", err)
			}
		})
	}
	if (Location{LeftQuebec: no, LeftCanada: no}).Validate() == nil {
		t.Error("accepted a location without evidence")
	}
	if (Location{Country: "Canada", LeftQuebec: no, LeftCanada: no, Evidence: ev}).Validate() == nil {
		t.Error("accepted a country name instead of a code")
	}
	if err := UnknownLocation("x").Validate(); err != nil {
		t.Error(err)
	}
}

func TestVerdict(t *testing.T) {
	full := Coverage{Captures: 1, ProxySensors: 1, EBPFSensors: 1}
	finished := Run{Status: "finished"}
	finding := []Finding{{Fingerprint: "a"}}
	change := func(f func(*Coverage)) Coverage { c := full; f(&c); return c }
	tests := []struct {
		name       string
		run        Run
		cov        Coverage
		findings   []Finding
		unreadable []Unreadable
		want       Verdict
	}{
		{"full coverage", finished, full, nil, nil, NoLeaksObserved},
		{"leak", finished, full, finding, nil, LeaksFound},
		{"leak wins over gaps", finished, Coverage{}, finding, []Unreadable{{}}, LeaksFound},
		{"unreadable traffic is never clean", finished, full, nil, []Unreadable{{}}, Incomplete},
		{"lost events", finished, change(func(c *Coverage) { c.DroppedEvents = 1 }), nil, nil, Incomplete},
		{"no proxy", finished, change(func(c *Coverage) { c.ProxySensors = 0 }), nil, nil, Incomplete},
		{"no eBPF", finished, change(func(c *Coverage) { c.EBPFSensors = 0 }), nil, nil, Incomplete},
		{"nothing captured", finished, change(func(c *Coverage) { c.Captures = 0 }), nil, nil, Incomplete},
		{"still running", Run{Status: "running"}, full, nil, nil, Incomplete},
		{"failed", Run{Status: "failed"}, full, nil, nil, Incomplete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewReport(time.Now(), tt.run, tt.cov, tt.findings, tt.unreadable)
			if r.Verdict != tt.want {
				t.Errorf("verdict %q, want %q (%q)", r.Verdict, tt.want, r.IncompleteReasons)
			}
		})
	}
}

func TestFingerprint(t *testing.T) {
	// Pinned: changing the recipe would make every known leak look new to CI users.
	if got := Fingerprint("email", "api", "logs.example", "192.0.2.1"); got != Fingerprint("email", "api", "logs.example", "192.0.2.9") {
		t.Error("the IP changes the fingerprint of a named host")
	} else if got != "5204662d56320dde" {
		t.Errorf("fingerprint recipe changed: %s", got)
	}
	if Fingerprint("email", "api", "", "192.0.2.1") == Fingerprint("email", "api", "", "192.0.2.9") {
		t.Error("nameless destinations share a fingerprint")
	}
	if Fingerprint("a", "bc", "d", "") == Fingerprint("ab", "c", "d", "") {
		t.Error("parts run together")
	}
}

func TestBaseline(t *testing.T) {
	b, err := ReadBaseline(strings.NewReader(`{"schema":"borderline.baseline/v1","fingerprints":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := NewReport(time.Now(), Run{ID: "x"}, Coverage{}, []Finding{{Fingerprint: "a"}, {Fingerprint: "b"}}, nil)
	if r.Summary().NewLeaks != 2 {
		t.Error("without a baseline every leak is new")
	}
	b.Apply(&r)
	if s := r.Summary(); s.Leaks != 2 || s.NewLeaks != 1 {
		t.Errorf("summary %+v", s)
	}
	for _, bad := range []string{``, `{}`, `{"schema":"other"}`, `{"schema":"borderline.baseline/v1","fingerprint":["a"]}`} {
		if _, err := ReadBaseline(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// exampleReport covers every kind of entry, so the web lane can build against it.
func exampleReport(t *testing.T) Report {
	file, err := people.Generate("r042-9f3ac1d2", 2)
	if err != nil {
		t.Fatal(err)
	}
	at := func(s int) time.Time { return time.Date(2026, 1, 2, 15, 4, s, 0, time.UTC) }
	finished := at(50)
	source := func(w, ip string) Source { return Source{"bank-test", w, w + "-7d9c5b8f6-x2k4q", ip} }
	support := source("support-bot", "10.0.0.11")
	batch := source("nightly-batch", "10.0.0.12")

	ai := Destination{"ai.vendor.example", "192.0.2.10", 443, "Example AI", Location{Country: "US", Region: "us-east-1",
		LeftQuebec: Fact{Yes, Confirmed}, LeftCanada: Fact{Yes, Confirmed},
		Evidence: []LocationEvidence{{MethodVendorHostname, "The vendor's address names region us-east-1."}}}}
	logs := Destination{"logs.vendor.example", "198.51.100.20", 443, "Example Logs", Location{Country: "CA", Region: "Ontario",
		LeftQuebec: Fact{Yes, Likely}, LeftCanada: Fact{No, Likely},
		Evidence: []LocationEvidence{{MethodIPDatabase, "The location database places 198.51.100.20 in Ontario, Canada."}}}}
	direct := Destination{"", "203.0.113.30", 443, "", UnknownLocation("The address is not in the location database.")}

	finding := func(n string, p int, field people.Field, value string, s Source, d Destination, sec int, e Evidence) Finding {
		e.CaptureID = "00000000-0000-4000-8000-0000000000c" + n
		if e.Steps == nil {
			e.Steps = []string{}
		}
		e.JoinedWith = []string{}
		return Finding{"00000000-0000-4000-8000-0000000000f" + n, Fingerprint(string(field), s.Workload, d.Host, d.IP), string(field),
			Marker{file.RunID, file.People[p].PersonID, value}, s, d, e, at(sec)}
	}
	a, b := file.People[0], file.People[1]
	findings := []Finding{
		finding("1", 0, people.PostalCode, a.PostalCode, support, ai, 10, Evidence{Method: "POST", Path: "/v1/chat", Part: "body",
			Offset: 41, Excerpt: "e branch near " + a.PostalCode + " is closed"}),
		finding("2", 1, people.PostalCode, b.PostalCode, support, ai, 12, Evidence{Method: "POST", Path: "/v1/chat", Part: "body",
			Offset: 41, Excerpt: "e branch near " + b.PostalCode + " is closed"}),
		finding("3", 0, people.Email, a.Email, batch, logs, 30, Evidence{Method: "POST", Path: "/ingest", Part: "body",
			Steps: []string{"json", "base64", "gzip"}, Offset: 9, Excerpt: `{"user":"` + a.Email + `"}`}),
		finding("4", 1, people.Phone, b.Phone, batch, logs, 31, Evidence{Method: "GET", Path: "/ping", Part: "header", Header: "X-Caller",
			Excerpt: b.Phone}),
	}
	unreadable := []Unreadable{
		{"00000000-0000-4000-8000-0000000000a1", batch, direct, "bypassed_proxy", "tcp connection left the cluster without the proxy", "", at(33)},
		{"00000000-0000-4000-8000-0000000000a2", support, ai, "truncated", "sensor buffer full", "00000000-0000-4000-8000-0000000000c5", at(35)},
	}
	r := NewReport(at(55), Run{file.RunID, "bank-test", "decoder", "finished", at(0), &finished},
		Coverage{Captures: 5, BodyBytes: 2048, Connections: 6, DirectConnections: 1, ProxySensors: 1, EBPFSensors: 1}, findings, unreadable)
	Baseline{BaselineSchema, []string{findings[0].Fingerprint}}.Apply(&r)
	for _, d := range []Destination{ai, logs, direct} {
		if err := d.Location.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestExampleReport(t *testing.T) {
	r := exampleReport(t)
	if len(r.Leaks) != 3 || r.Leaks[2].Count != 2 || len(r.Leaks[2].People) != 2 {
		t.Errorf("grouping is wrong: %+v", r.Leaks)
	}
	var got bytes.Buffer
	if err := r.WriteJSON(&got); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "docs", "examples", "report.json")
	if os.Getenv("UPDATE_EXAMPLES") != "" {
		if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Error("docs/examples/report.json is out of date; run make examples")
	}
}

func TestLeakShowsTheFurthestLocation(t *testing.T) {
	place := func(quebec, canada Answer) Destination {
		return Destination{Location: Location{LeftQuebec: Fact{Answer: quebec}, LeftCanada: Fact{Answer: canada}}}
	}
	home, abroad, unknown := place(No, No), place(Yes, Yes), place(UnknownAnswer, UnknownAnswer)
	for _, order := range [][]Destination{{home, unknown, abroad}, {abroad, unknown, home}, {unknown, abroad, home}} {
		var fs []Finding
		for _, d := range order {
			fs = append(fs, Finding{Fingerprint: "a", Destination: d})
		}
		if got := group(fs)[0].Destination.Location.LeftCanada.Answer; got != Yes {
			t.Errorf("leak shows left_canada %q", got)
		}
	}
	if got := group([]Finding{{Destination: home}, {Destination: unknown}})[0].Destination.Location.LeftCanada.Answer; got != UnknownAnswer {
		t.Errorf("a partly unknown leak shows %q", got)
	}
}

func TestEmptyListsAreNotNull(t *testing.T) {
	var b bytes.Buffer
	if err := NewReport(time.Now(), Run{}, Coverage{}, nil, nil).WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"leaks", "findings", "unreadable", "incomplete_reasons"} {
		if string(m[k]) == "null" || len(m[k]) == 0 {
			t.Errorf("%s is %q", k, m[k])
		}
	}
}
