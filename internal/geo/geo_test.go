package geo

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"github.com/vtalla-hq/borderline/internal/model"
)

// writeDB makes a small made-up database. The addresses are reserved for documentation.
func writeDB(t *testing.T, kind string, rows map[string]mmdbtype.Map) string {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: kind, BuildEpoch: 1767225600, IncludeReservedNetworks: true})
	if err != nil {
		t.Fatal(err)
	}
	for cidr, row := range rows {
		if err := w.Insert(prefixNet(t, cidr), row); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "test.mmdb")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteTo(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func row(country, province string) mmdbtype.Map {
	m := mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String(country)}}
	if province != "" {
		m["subdivisions"] = mmdbtype.Slice{mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String(province)}}}
	}
	return m
}

func testLocator(t *testing.T) *Locator {
	t.Helper()
	anycast := row("US", "")
	anycast["traits"] = mmdbtype.Map{"is_anycast": mmdbtype.Bool(true)}
	code := row("CA", "")
	code["subdivisions"] = mmdbtype.Slice{mmdbtype.Map{"iso_code": mmdbtype.String("QC")}}
	places := writeDB(t, "DBIP-City-Lite", map[string]mmdbtype.Map{
		"192.0.2.0/28":       row("CA", "Quebec"),
		"192.0.2.16/28":      row("CA", "Ontario"),
		"192.0.2.32/28":      row("CA", ""),
		"192.0.2.48/28":      row("US", "Virginia"),
		"192.0.2.64/28":      row("CA", "Québec"),
		"192.0.2.80/28":      row("CA", "Atlantis"),
		"192.0.2.96/28":      row("EU", ""),
		"192.0.2.112/28":     anycast,
		"192.0.2.128/28":     code,
		"198.51.100.0/24":    row("US", "Virginia"),
		"104.16.0.0/13":      row("CA", "Quebec"), // Cloudflare
		"2001:db8::/32":      row("FR", ""),
		"203.0.113.0/24":     {"country": mmdbtype.String("wrong shape")},
		"192.0.2.144/28":     row("ca", "Quebec"),
		"100.64.0.0/10":      row("US", ""),
		"2606:4700::/32":     row("US", ""),
		"198.18.0.0/15":      row("US", ""),
		"fd00::/8":           row("US", ""),
		"10.0.0.0/8":         row("US", ""),
		"2001:db8:ffff::/48": row("CA", "Quebec"),
	})
	owner := func(n uint32, name string) mmdbtype.Map {
		return mmdbtype.Map{"autonomous_system_number": mmdbtype.Uint32(n), "autonomous_system_organization": mmdbtype.String(name)}
	}
	owners := writeDB(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", map[string]mmdbtype.Map{
		"198.51.100.0/25":   owner(64500, "Akamai International B.V."),
		"198.51.100.128/26": owner(googleFrontEnd, "Google LLC"),
		"198.51.100.192/26": owner(64501, "Google LLC"),
	})
	l, err := New(Options{Places: places, Owners: owners})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func locate(t *testing.T, l *Locator, host, ip string) model.Location {
	t.Helper()
	var addr netip.Addr
	if ip != "" {
		addr = netip.MustParseAddr(ip)
	}
	got, err := l.Locate(t.Context(), host, addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("%s %s: invalid location: %v", host, ip, err)
	}
	return got
}

// short writes a location as "country region quebec/grade canada/grade".
func short(l model.Location) string {
	return strings.Join([]string{l.Country, l.Region, string(l.LeftQuebec.Answer) + "/" + string(l.LeftQuebec.Grade),
		string(l.LeftCanada.Answer) + "/" + string(l.LeftCanada.Grade)}, " ")
}

const unknown = "  unknown/unknown unknown/unknown"

func TestLocate(t *testing.T) {
	l := testLocator(t)
	tests := []struct{ name, host, ip, want string }{
		{"region in Quebec", "logs.ca-central-1.amazonaws.com", "", "CA ca-central-1 no/confirmed no/confirmed"},
		{"region in Alberta", "logs.ca-west-1.amazonaws.com", "", "CA ca-west-1 yes/confirmed no/confirmed"},
		{"region abroad", "logs.us-east-1.amazonaws.com", "", "US us-east-1 yes/confirmed yes/confirmed"},
		{"the name beats the database", "logs.ca-central-1.amazonaws.com", "192.0.2.50", "CA ca-central-1 no/confirmed no/confirmed"},
		{"private address with a named region", "logs.us-east-1.vendor.example", "10.1.2.3", "US us-east-1 yes/confirmed yes/confirmed"},

		{"database: Quebec", "api.vendor.example", "192.0.2.1", "CA Quebec no/likely no/likely"},
		{"database: Quebec with an accent", "", "192.0.2.65", "CA Quebec no/likely no/likely"},
		{"database: Quebec as a code", "", "192.0.2.129", "CA Quebec no/likely no/likely"},
		{"database: Ontario", "", "192.0.2.17", "CA Ontario yes/likely no/likely"},
		{"database: Canada, no province", "", "192.0.2.33", "CA  unknown/unknown no/likely"},
		{"database: Canada, odd province", "", "192.0.2.81", "CA Atlantis unknown/unknown no/likely"},
		{"database: US", "", "192.0.2.49", "US Virginia yes/likely yes/likely"},
		{"database: IPv6", "", "2001:db8::1", "FR  yes/likely yes/likely"},
		{"IPv4 inside IPv6", "", "::ffff:192.0.2.49", "US Virginia yes/likely yes/likely"},
		{"host that is an address", "192.0.2.49", "192.0.2.49", "US Virginia yes/likely yes/likely"},

		{"EU is not a country", "", "192.0.2.97", unknown},
		{"bad country code", "", "192.0.2.145", unknown},
		{"marked as anycast", "", "192.0.2.113", unknown},
		{"not in the database", "", "192.0.2.250", unknown},
		{"broken record", "", "203.0.113.1", unknown},
		{"private address", "", "10.0.0.1", unknown},
		{"loopback", "", "127.0.0.1", unknown},
		{"nothing at all", "", "", unknown},

		{"CDN by address", "api.vendor.example", "104.18.0.1", unknown},
		{"CDN by IPv6 address", "", "2606:4700::1", unknown},
		{"CDN by name", "d111.cloudfront.net", "192.0.2.49", unknown},
		{"CDN by owner", "", "198.51.100.1", unknown},
		{"Google front end", "", "198.51.100.129", unknown},
		{"other Google network", "", "198.51.100.193", "US Virginia yes/likely yes/likely"},
		{"a region name on a CDN address", "logs.us-east-1.vendor.example", "104.18.0.1", unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := locate(t, l, tt.host, tt.ip)
			if short(got) != tt.want {
				t.Errorf("got  %q\nwant %q\n%+v", short(got), tt.want, got.Evidence)
			}
		})
	}
}

func TestEvidence(t *testing.T) {
	l := testLocator(t)
	details := func(host, ip string) string {
		var b strings.Builder
		for _, e := range locate(t, l, host, ip).Evidence {
			b.WriteString(e.Method + ": " + e.Detail + "\n")
		}
		return b.String()
	}
	tests := []struct {
		name, host, ip string
		want           []string
	}{
		{"provider region", "logs.ca-central-1.amazonaws.com", "192.0.2.1", []string{"vendor_hostname:", "ca-central-1", "Montreal, Quebec"}},
		{"disagreement is shown", "logs.ca-central-1.amazonaws.com", "192.0.2.49", []string{"vendor_hostname:", "ip_database:", "Virginia", "disagree"}},
		{"DB-IP gets its credit", "", "192.0.2.49", []string{"ip_database:", "built 2026-01-01", "https://db-ip.com"}},
		{"CDN keeps the name as evidence", "logs.us-east-1.vendor.example", "104.18.0.1", []string{"vendor_hostname:", "us-east-1", "none:", "Cloudflare"}},
		{"owner", "", "198.51.100.1", []string{"ip_database:", "AS64500", "Akamai"}},
	}
	for _, tt := range tests {
		got := details(tt.host, tt.ip)
		for _, want := range tt.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in\n%s", tt.name, want, got)
			}
		}
	}
	if got := details("logs.ca-central-1.amazonaws.com", "192.0.2.1"); strings.Contains(got, "disagree") {
		t.Errorf("agreement reported as disagreement: %s", got)
	}
}

func TestVendor(t *testing.T) {
	l := testLocator(t)
	for host, want := range map[string]string{
		"API.OpenAI.com.": "OpenAI", "s3.ca-central-1.amazonaws.com": "Amazon Web Services", "vendor.example": "",
		"openai.com.attacker.example": "", "notopenai.com": "", "": "",
	} {
		if got := locate(t, l, host, "").Vendor; got != want {
			t.Errorf("%q: vendor %q, want %q", host, got, want)
		}
	}
}

func TestNewWithoutDatabases(t *testing.T) {
	l, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := locate(t, l, "logs.us-east-1.amazonaws.com", "192.0.2.49"); got.LeftCanada.Grade != model.Confirmed {
		t.Errorf("%+v", got)
	}
	if got := locate(t, l, "vendor.example", "192.0.2.49"); short(got) != unknown || !strings.Contains(got.Evidence[0].Detail, "no location database") {
		t.Errorf("%+v", got)
	}
}

func TestNewRejectsWrongFiles(t *testing.T) {
	garbage := filepath.Join(t.TempDir(), "x.mmdb")
	if err := os.WriteFile(garbage, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	city := writeDB(t, "Test-City", map[string]mmdbtype.Map{"192.0.2.0/24": row("CA", "Quebec")})
	for name, o := range map[string]Options{
		"missing": {Places: garbage + ".none"}, "garbage": {Places: garbage},
		"city file as owners": {Owners: city}, "good file with a bad one": {Places: city, Owners: garbage},
	} {
		if l, err := New(o); err == nil {
			t.Errorf("%s: accepted", name)
			_ = l.Close()
		}
	}
}

func TestNetworksFile(t *testing.T) {
	list, err := parseNetworks(networksText)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, n := range list {
		seen[n.name] = true
		if n.prefix.Bits() < 8 {
			t.Errorf("%s: %s is suspiciously large", n.name, n.prefix)
		}
	}
	for _, name := range []string{"Cloudflare", "Fastly", "Amazon CloudFront", "AWS Global Accelerator", "Google Cloud global load balancing"} {
		if !seen[name] {
			t.Errorf("no networks for %s", name)
		}
	}
	if _, err := parseNetworks("[x]\n1.2.3.4/99"); err == nil {
		t.Error("accepted a bad network")
	}
}
