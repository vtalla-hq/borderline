package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/people"
)

var (
	start = time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)
	ids   = 0
)

func fact(a model.Answer, g model.Grade) model.Fact { return model.Fact{Answer: a, Grade: g} }

func dest(host, ip, vendor, country, region string, quebec, canada model.Fact, evidence string) model.Destination {
	method := model.MethodIPDatabase
	if quebec.Grade == model.Confirmed {
		method = model.MethodVendorHostname
	}
	return model.Destination{Host: host, IP: ip, Port: 443, Vendor: vendor, Location: model.Location{Country: country, Region: region,
		LeftQuebec: quebec, LeftCanada: canada, Evidence: []model.LocationEvidence{{Method: method, Detail: evidence}}}}
}

// sample has every kind of place, several services and long names. All of it is made up.
func sample(t *testing.T) model.Report {
	t.Helper()
	ids = 0
	file, err := people.Generate("r042-9f3ac1d2", 7)
	if err != nil {
		t.Fatal(err)
	}
	yes, no, unknown := model.Yes, model.No, fact(model.UnknownAnswer, model.UnknownGrade)
	const credit = " Source: DBIP-City-Lite, built 2026-01-01. IP Geolocation by DB-IP (https://db-ip.com)."
	ai := dest("ai.us-west-2.vendor.example", "192.0.2.10", "Example AI", "US", "us-west-2", fact(yes, model.Confirmed), fact(yes, model.Confirmed),
		"The vendor's own address names region us-west-2, used by major cloud providers for US.")
	logs := dest("logs.vendor.example", "198.51.100.20", "Example Logs", "CA", "Ontario", fact(yes, model.Likely), fact(no, model.Likely),
		"The location database places 198.51.100.20 in Ontario, CA."+credit)
	mail := dest("mail.ca-central-1.vendor.example", "198.51.100.30", "", "CA", "ca-central-1", fact(no, model.Confirmed), fact(no, model.Confirmed),
		"The vendor's own address names region ca-central-1, used by major cloud providers for Montreal, Quebec, Canada.")
	metrics := model.Destination{Host: "edge.analytics-and-metrics-collector.vendor.example", IP: "192.0.2.77", Port: 8443,
		Location: model.UnknownLocation("192.0.2.77 is in a published Example CDN network, which answers from many places.")}
	somewhere := dest("", "198.51.100.40", "", "CA", "", unknown, fact(no, model.Likely), "The location database places 198.51.100.40 in CA."+credit)
	direct := model.Destination{IP: "203.0.113.30", Port: 5514, Location: model.UnknownLocation("203.0.113.30 has no country in the location database.")}

	var findings []model.Finding
	add := func(person int, field people.Field, workload string, d model.Destination, e model.Evidence, before, after string) {
		ids++
		p := file.People[person]
		value := map[people.Field]string{people.GivenName: p.GivenName, people.Email: p.Email, people.Phone: p.Phone, people.SIN: p.SIN,
			people.StreetAddress: p.StreetAddress, people.PostalCode: p.PostalCode, people.AccountNumber: p.AccountNumber}[field]
		e.CaptureID = fmt.Sprintf("00000000-0000-4000-8000-%012d", ids)
		e.Excerpt = before + value + after
		findings = append(findings, model.Finding{ID: fmt.Sprintf("00000000-0000-4000-9000-%012d", ids),
			Fingerprint: model.Fingerprint(string(field), workload, d.Host, d.IP), Field: string(field),
			Marker: model.Marker{RunID: file.RunID, PersonID: p.PersonID, Value: value},
			Source: model.Source{Namespace: "bank-test", Workload: workload, Pod: workload + "-0", IP: "10.0.0.5"}, Destination: d, Evidence: e,
			FoundAt: start.Add(time.Duration(ids) * time.Second)})
	}
	post := func(path string, steps ...string) model.Evidence {
		return model.Evidence{Method: "POST", Path: path, Part: "body", Steps: steps, Offset: 41}
	}
	for i := range 7 {
		add(i, people.PostalCode, "support-bot", ai, post("/v1/chat"), "e branch near ", " is closed on")
	}
	add(0, people.GivenName, "support-bot", ai, post("/v1/chat"), "My name is ", " and I lost m")
	add(0, people.Email, "nightly-batch", logs, post("/ingest/9f8a7b6c5d4e3f2a", "json", "base64", "gzip"),
		`"api_key":"sk-made-up-4242","user":"`, `","cc":"someone@else.example"`)
	add(1, people.Phone, "nightly-batch", logs, model.Evidence{Method: "GET", Path: "/ping", Part: "header", Header: "X-Caller"}, "", "")
	add(1, people.SIN, "accounts", metrics, model.Evidence{Method: "GET", Path: "/collect", Part: "url", Steps: []string{"percent"}, Offset: 12}, "?uid=", "&v=2")
	add(2, people.AccountNumber, "payments", mail, post("/send"), "Account ", " was opened 2026-01-02 14:00")
	add(2, people.StreetAddress, "web", somewhere, post("/hook"), `{"address":"`, `"}`)

	unreadable := []model.Unreadable{
		{ID: "a1", Source: model.Source{Workload: "nightly-batch"}, Destination: direct, Reason: "bypassed_proxy",
			Detail: "tcp connection left the cluster without the proxy", SeenAt: start.Add(33 * time.Second)},
		{ID: "a2", Source: model.Source{Workload: "support-bot"}, Destination: ai, Reason: "truncated", Detail: "sensor buffer full", SeenAt: start.Add(35 * time.Second)},
	}
	finished := start.Add(50 * time.Second)
	r := model.NewReport(start.Add(55*time.Second), model.Run{ID: file.RunID, Namespace: "bank-test", Matcher: "decoder", Status: "finished",
		StartedAt: start, FinishedAt: &finished}, model.Coverage{Captures: 212, BodyBytes: 90210, Connections: 214, DirectConnections: 1, ProxySensors: 1, EBPFSensors: 1},
		findings, unreadable)
	model.Baseline{Schema: model.BaselineSchema, Fingerprints: []string{findings[0].Fingerprint}}.Apply(&r)
	return r
}

func render(t *testing.T, r model.Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := HTML(r, &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s changed. Look at the page, then run UPDATE_GOLDEN=1 go test ./internal/report", path)
	}
}

func emptyReport(status string, cov model.Coverage) model.Report {
	return model.NewReport(start, model.Run{ID: "r000-00000000", Namespace: "bank-test", Matcher: "plaintext", Status: status, StartedAt: start}, cov, nil, nil)
}

func TestGolden(t *testing.T) {
	golden(t, "leaks.golden.html", render(t, sample(t)))
	golden(t, "incomplete.golden.html", render(t, emptyReport("running", model.Coverage{})))
	golden(t, "hostile.golden.html", render(t, hostile(t, `"><script>alert(1)</script>`)))
}

// The JSON format is the contract, so a report must survive the trip through a file.
func TestReportFromJSON(t *testing.T) {
	r := sample(t)
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var back model.Report
	if err := json.Unmarshal(b.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if render(t, back) != render(t, r) {
		t.Error("the page differs after a trip through JSON")
	}
}

func TestEveryPageShowsTheLimits(t *testing.T) {
	full := model.Coverage{Captures: 1, ProxySensors: 1, EBPFSensors: 1}
	for name, r := range map[string]model.Report{"leaks": sample(t), "incomplete": emptyReport("running", full), "clean": emptyReport("finished", full)} {
		got := render(t, r)
		for _, want := range []string{"not legal advice", html.EscapeString(r.Notice), "Unreadable traffic", "Coverage"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q", name, want)
			}
		}
		for _, bad := range []string{"compliant", "✓", "✔", "✅", "passed"} {
			if strings.Contains(strings.ToLower(got), bad) {
				t.Errorf("%s: says %q", name, bad)
			}
		}
	}
	if got := render(t, emptyReport("finished", full)); !strings.Contains(got, "not proof of safety") {
		t.Error("a clean run reads like a guarantee")
	}
	if got := render(t, emptyReport("finished", model.Coverage{})); strings.Contains(got, "All traffic seen was read") {
		t.Error("a run without sensors claims that it read everything")
	}
}

// hostile puts s in every string of a report, wherever it is.
func hostile(t *testing.T, s string) model.Report {
	t.Helper()
	r := sample(t)
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			v.SetString(s)
		case reflect.Struct:
			if _, ok := v.Interface().(time.Time); ok {
				return
			}
			for i := range v.NumField() {
				fill(v.Field(i))
			}
		case reflect.Slice:
			for i := range v.Len() {
				fill(v.Index(i))
			}
		}
	}
	joined := func(e *model.Evidence) { e.JoinedWith = []string{"x"} }
	for i := range r.Findings {
		joined(&r.Findings[i].Evidence)
	}
	fill(reflect.ValueOf(&r).Elem())
	return r
}

// Captured traffic decides most of the text on the page. Whatever it holds, the page must
// have the same elements and attributes as a harmless one.
func TestCapturedTextCannotAddMarkup(t *testing.T) {
	shape := func(page string) (out []string) {
		z := html.NewTokenizer(strings.NewReader(page))
		for {
			switch z.Next() {
			case html.ErrorToken:
				return out
			case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken, html.CommentToken:
				tok := z.Token()
				if tok.Type == html.CommentToken {
					out = append(out, "comment")
					continue
				}
				s := tok.Type.String() + " " + tok.Data
				for _, a := range tok.Attr {
					s += " " + a.Key
					if a.Key == "href" || a.Key == "http-equiv" || a.Key == "content" {
						s += "=" + a.Val
					}
				}
				out = append(out, s)
			}
		}
	}
	want := shape(render(t, hostile(t, "harmless")))
	if len(want) < 100 {
		t.Fatalf("only %d tags, so this test proves little", len(want))
	}
	for _, s := range []string{
		`<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`, `' onmouseover='alert(1)`, `" onload="alert(1)`,
		`</title><script>alert(1)</script>`, `</style><script>alert(1)</script>`, `</pre></svg><iframe src=//evil.example>`,
		`--><script>alert(1)</script><!--`, `javascript:alert(1)`, `{{.Run.ID}}`, `<![CDATA[<script>]]>`, `&lt;script&gt;`,
		"\x00<script\x00>", "<scr\u202eipt>", "+ADw-script+AD4-", `<a href="https://evil.example">db-ip</a>`, "\xff\xfe<b>",
	} {
		page := render(t, hostile(t, s))
		got := shape(page)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q changes the page: %d tags instead of %d", s, len(got), len(want))
		}
		if strings.Contains(page, "\u202e") || strings.Contains(page, "\x00") {
			t.Errorf("%q: an invisible character got through", s)
		}
	}
}

func TestPageLoadsNothing(t *testing.T) {
	doc, err := html.Parse(strings.NewReader(render(t, sample(t))))
	if err != nil {
		t.Fatal(err)
	}
	policy := ""
	for n := range doc.Descendants() {
		switch n.Data {
		case "script", "link", "img", "iframe", "object", "embed", "form", "base":
			t.Errorf("found <%s>", n.Data)
		}
		for _, a := range n.Attr {
			if a.Key == "src" || a.Key == "style" || strings.HasPrefix(a.Key, "on") {
				t.Errorf("<%s> has %s", n.Data, a.Key)
			}
			if a.Key == "content" && strings.Contains(a.Val, "default-src") {
				policy = a.Val
			}
		}
	}
	if !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "unsafe") {
		t.Errorf("policy %q", policy)
	}
}

func TestBaselineFailsOnlyOnNewLeaks(t *testing.T) {
	r := sample(t)
	var b bytes.Buffer
	if err := Baseline(r, &b); err != nil {
		t.Fatal(err)
	}
	accepted, err := model.ReadBaseline(&b)
	if err != nil {
		t.Fatal(err)
	}
	accepted.Apply(&r)
	if s := r.Summary(); s.Leaks == 0 || s.NewLeaks != 0 {
		t.Errorf("after accepting everything: %+v", s)
	}
	extra := r.Findings[0]
	extra.Field = "date_of_birth"
	extra.Fingerprint = model.Fingerprint(extra.Field, extra.Source.Workload, extra.Destination.Host, extra.Destination.IP)
	next := model.NewReport(start, r.Run, r.Coverage, append(r.Findings, extra), r.Unreadable)
	accepted.Apply(&next)
	if s := next.Summary(); s.NewLeaks != 1 {
		t.Errorf("one more leak, but %d new", s.NewLeaks)
	}

	b.Reset()
	if err := Baseline(emptyReport("finished", model.Coverage{}), &b); err != nil || strings.Contains(b.String(), "null") {
		t.Errorf("%v: %s", err, b.String())
	}
}

func TestMapLimitIsShown(t *testing.T) {
	r := sample(t)
	for i := range 80 {
		l := r.Leaks[0]
		l.Workload = fmt.Sprintf("service-%d", i)
		r.Leaks = append(r.Leaks, l)
	}
	if f := newFlow(r); len(f.Lines) != maxPaths || f.Hidden == 0 || !strings.Contains(render(t, r), fmt.Sprintf("%d more did not fit", f.Hidden)) {
		t.Errorf("%d lines, %d hidden", len(f.Lines), f.Hidden)
	}
}

func TestPDF(t *testing.T) {
	t.Setenv(BrowserVariable, "no-such-browser")
	if err := PDF(sample(t), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), BrowserVariable) {
		t.Errorf("missing browser: %v", err)
	}
	t.Setenv(BrowserVariable, "")
	if _, err := findBrowser(); err != nil {
		t.Skip(err)
	}
	var b bytes.Buffer
	if err := PDF(sample(t), &b); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b.Bytes(), []byte("%PDF-")) || b.Len() < 10_000 {
		t.Errorf("%d bytes starting %.8q", b.Len(), b.Bytes())
	}
	if path := os.Getenv("SAVE_PDF"); path != "" {
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
