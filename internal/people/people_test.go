package people

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

// passesLuhn is written separately from the generator, so a mistake there can't hide here.
func passesLuhn(s string) bool {
	sum, double := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		d := int(s[i] - '0')
		if double {
			d *= 2
		}
		sum += d/10 + d%10
		double = !double
	}
	return sum%10 == 0
}

func TestLuhnCheckerKnowsValidNumbers(t *testing.T) {
	// 046 454 286 is the well-known fictitious example that passes the check.
	if !passesLuhn("046454286") || passesLuhn("046454287") {
		t.Fatal("the test's own Luhn check is wrong")
	}
}

func TestSINAlwaysFailsLuhn(t *testing.T) {
	property := func(n uint64) bool {
		s := strings.ReplaceAll(invalidSIN(n%spaceSIN), " ", "")
		return len(s) == 9 && s[0] != '0' && !passesLuhn(s)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200_000}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint64{0, 8, 9, spaceSIN - 1} {
		if !property(n) {
			t.Errorf("edge %d gives a valid or malformed SIN", n)
		}
	}
}

func TestEveryRunsSINsFailLuhn(t *testing.T) {
	property := func(slot uint8, nonce uint32) bool {
		f, err := Generate(fmt.Sprintf("r%03d-%08x", int(slot)%Slots, nonce), MaxPeople)
		if err != nil {
			return strings.Contains(err.Error(), "overlap")
		}
		for _, p := range f.People {
			if passesLuhn(strings.ReplaceAll(p.SIN, " ", "")) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestShapes(t *testing.T) {
	shapes := map[Field]*regexp.Regexp{
		GivenName:     regexp.MustCompile(`^Test([b-z][aeiou]){3}$`),
		FamilyName:    regexp.MustCompile(`^Faux([b-z][aeiou]){4}$`),
		Email:         regexp.MustCompile(`^fake\.[a-z0-9]{6}@example\.(com|net|org)$`),
		Phone:         regexp.MustCompile(`^\+1-[2-9][0-9]{2}-555-01[0-9]{2}$`),
		SIN:           regexp.MustCompile(`^[1-9][0-9]{2} [0-9]{3} [0-9]{3}$`),
		StreetAddress: regexp.MustCompile(`^[1-9][0-9]{2,3} rue Imaginaire-[A-Z][a-z]{5}$`),
		PostalCode:    regexp.MustCompile(`^[GHJ][0-9][A-Z] [0-9][A-Z][0-9]$`),
		AccountNumber: regexp.MustCompile(`^9990[0-9]{8}$`),
	}
	f, err := Generate("r199-ffffffff", MaxPeople)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range f.Markers() {
		if m.Field == DateOfBirth {
			d, err := time.Parse(time.DateOnly, m.Value)
			if err != nil || d.Year() < 1930 || d.Year() > 2003 {
				t.Errorf("date of birth %q: %v", m.Value, err)
			}
			continue
		}
		if !shapes[m.Field].MatchString(m.Value) {
			t.Errorf("%s has the wrong shape: %q", m.Field, m.Value)
		}
		if m.Forms[0] != m.Value {
			t.Errorf("%s: value is not at the front of %q", m.Field, m.Forms)
		}
	}
}

// Every slot at once, each with its own random part, must give distinct values per field.
func TestNoValueIsSharedBetweenSlots(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	seen := map[Field]map[string]string{}
	for _, f := range Fields {
		seen[f] = map[string]string{}
	}
	for slot := range Slots {
		nonce := rng.Uint32()
		for i := range MaxPeople {
			p := person(uint64(slot*MaxPeople+i), uint64(nonce), i+1)
			owner := fmt.Sprintf("slot %d %s", slot, p.PersonID)
			for _, m := range (File{People: []Person{p}}).Markers() {
				// The street name alone is a form, so it is the part that must be unique.
				key := m.Forms[len(m.Forms)-1]
				if other, dup := seen[m.Field][key]; dup {
					t.Fatalf("%s %q belongs to %s and %s", m.Field, key, other, owner)
				}
				seen[m.Field][key] = owner
			}
		}
	}
}

func TestSpacesHoldEverySerial(t *testing.T) {
	for _, s := range []uint64{spaceGiven, spaceFamily, spaceStreet, spaceEmail, spacePhone, spaceSIN, spaceBirth, spacePostal, spaceAccount} {
		if s < serials {
			t.Errorf("space of %d cannot hold %d serials", s, serials)
		}
		a, b := s, uint64(step)
		for b != 0 {
			a, b = b, a%b
		}
		if a != 1 {
			t.Errorf("space of %d shares the factor %d with step, so values would collide", s, a)
		}
	}
}

func TestGenerateIsRepeatable(t *testing.T) {
	a, err := Generate("r042-9f3ac1d2", 5)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate("r042-9f3ac1d2", 5)
	c, _ := Generate("r042-9f3ac1d3", 5)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Error("same run ID gave different people")
	}
	if a.People[0].SIN == c.People[0].SIN {
		t.Error("different run IDs gave the same SIN")
	}
}

func TestGenerateRejectsBadInput(t *testing.T) {
	for _, id := range []string{"", "r200-00000000", "r042-9F3AC1D2", "r042-9f3ac1d2x"} {
		if _, err := Generate(id, 1); err == nil {
			t.Errorf("accepted run ID %q", id)
		}
	}
	for _, n := range []int{0, MaxPeople + 1} {
		if _, err := Generate("r042-9f3ac1d2", n); err == nil {
			t.Errorf("accepted %d people", n)
		}
	}
	if _, err := NewRunID(Slots); err == nil {
		t.Error("accepted a slot past the end")
	}
}

func TestCheckDistinctCatchesOverlap(t *testing.T) {
	ms := []Marker{{Field: Phone, Forms: []string{"9055550142"}}, {Field: AccountNumber, Forms: []string{"999055550142"}}}
	if checkDistinct(ms) == nil {
		t.Error("a phone number inside an account number was accepted")
	}
}

func TestPhoneForms(t *testing.T) {
	want := []string{"+1-514-555-0142", "514-555-0142", "5145550142", "(514) 555-0142", "514.555.0142", "514 555 0142"}
	if got := Forms(Phone, "+1-514-555-0142"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %q", got)
	}
}

func TestExampleFile(t *testing.T) {
	f, err := Generate("r042-9f3ac1d2", 2)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := f.Write(&got); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "docs", "examples", "people.json")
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
		t.Error("docs/examples/people.json is out of date; run make examples")
	}
}
