// Package people generates clearly fake customers. Every field value is a marker:
// finding it again tells you the person, the field and the run it came from.
package people

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Slots is how many runs can exist before values are reused.
	Slots = 200
	// MaxPeople is the most people one run can have.
	MaxPeople = 20
	// serials is every (slot, person) pair. Each field's value space must hold at least this many.
	serials = Slots * MaxPeople

	// Schema names the people file format.
	Schema = "borderline.people/v1"
	// Notice is written into every people file.
	Notice = "Synthetic test data. These people do not exist."
)

// Field names one marked customer field.
type Field string

// The marked fields.
const (
	GivenName     Field = "given_name"
	FamilyName    Field = "family_name"
	Email         Field = "email"
	Phone         Field = "phone"
	SIN           Field = "sin"
	DateOfBirth   Field = "date_of_birth"
	StreetAddress Field = "street_address"
	PostalCode    Field = "postal_code"
	AccountNumber Field = "account_number"
)

// Fields lists every field in the order used by the people file.
var Fields = []Field{GivenName, FamilyName, Email, Phone, SIN, DateOfBirth, StreetAddress, PostalCode, AccountNumber}

// Person is one fake customer.
type Person struct {
	PersonID      string `json:"person_id"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Email         string `json:"email"`
	Phone         string `json:"phone"`
	SIN           string `json:"sin"`
	DateOfBirth   string `json:"date_of_birth"`
	StreetAddress string `json:"street_address"`
	PostalCode    string `json:"postal_code"`
	AccountNumber string `json:"account_number"`
}

// File is the people file handed to whatever drives the app under test.
type File struct {
	Schema string   `json:"schema"`
	Notice string   `json:"notice"`
	RunID  string   `json:"run_id"`
	People []Person `json:"people"`
}

// Marker ties a value to the person, field and run it was made for.
type Marker struct {
	RunID    string
	PersonID string
	Field    Field
	Value    string
	Forms    []string // ways the value is normally written, Value included
}

var runIDPattern = regexp.MustCompile(`^r([01][0-9]{2})-([0-9a-f]{8})$`)

// NewRunID makes a run ID for a slot, with a random second half.
func NewRunID(slot int) (string, error) {
	if slot < 0 || slot >= Slots {
		return "", fmt.Errorf("slot %d is outside 0-%d", slot, Slots-1)
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("r%03d-%08x", slot, b), nil
}

// RandomRunID is for use without a database, so another run may hold the same slot.
func RandomRunID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(Slots))
	if err != nil {
		return "", err
	}
	return NewRunID(int(n.Int64()))
}

// ParseRunID splits a run ID into its slot and random part.
func ParseRunID(id string) (slot int, nonce uint32, err error) {
	m := runIDPattern.FindStringSubmatch(id)
	if m == nil {
		return 0, 0, fmt.Errorf("run ID %q does not look like r042-9f3ac1d2", id)
	}
	slot, err = strconv.Atoi(m[1])
	if err != nil {
		return 0, 0, err
	}
	n, err := strconv.ParseUint(m[2], 16, 32)
	if err != nil {
		return 0, 0, err
	}
	return slot, uint32(n), nil
}

// Generate makes count people for a run. The same run ID always gives the same people.
func Generate(runID string, count int) (File, error) {
	slot, nonce, err := ParseRunID(runID)
	if err != nil {
		return File{}, err
	}
	if count < 1 || count > MaxPeople {
		return File{}, fmt.Errorf("people count %d is outside 1-%d", count, MaxPeople)
	}
	f := File{Schema: Schema, Notice: Notice, RunID: runID}
	for i := range count {
		f.People = append(f.People, person(uint64(slot*MaxPeople+i), uint64(nonce), i+1)) //nolint:gosec // never negative
	}
	if err := checkDistinct(f.Markers()); err != nil {
		return File{}, err
	}
	return f, nil
}

// Write saves the file as indented JSON.
func (f File) Write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(f)
}

// Markers lists every marker in the file.
func (f File) Markers() []Marker {
	var ms []Marker
	for _, p := range f.People {
		values := map[Field]string{
			GivenName: p.GivenName, FamilyName: p.FamilyName, Email: p.Email, Phone: p.Phone, SIN: p.SIN,
			DateOfBirth: p.DateOfBirth, StreetAddress: p.StreetAddress, PostalCode: p.PostalCode,
			AccountNumber: p.AccountNumber,
		}
		for _, field := range Fields {
			ms = append(ms, Marker{f.RunID, p.PersonID, field, values[field], Forms(field, values[field])})
		}
	}
	return ms
}

// Forms lists the ordinary ways to write a value, the value itself at the front.
func Forms(field Field, value string) []string {
	switch field {
	case Phone: // +1-514-555-0142
		p := strings.Split(value, "-")
		if len(p) != 4 {
			break
		}
		a, b, c := p[1], p[2], p[3]
		return []string{value, a + "-" + b + "-" + c, a + b + c, "(" + a + ") " + b + "-" + c,
			a + "." + b + "." + c, a + " " + b + " " + c}
	case SIN:
		return []string{value, strings.ReplaceAll(value, " ", "-"), strings.ReplaceAll(value, " ", "")}
	case DateOfBirth:
		return []string{value, strings.ReplaceAll(value, "-", "/")}
	case StreetAddress:
		// The street is unique without its number, and addresses are often reformatted.
		_, street, ok := strings.Cut(value, " rue ")
		if !ok {
			break
		}
		return []string{value, street}
	case PostalCode:
		return []string{value, strings.ReplaceAll(value, " ", "")}
	case GivenName, FamilyName, Email, AccountNumber:
	}
	return []string{value}
}

// checkDistinct refuses a set where one marker could be mistaken for another. Digit
// fields make this possible in principle, for example a phone inside an account number.
func checkDistinct(ms []Marker) error {
	for i, a := range ms {
		for j, b := range ms {
			if i == j {
				continue
			}
			for _, fa := range a.Forms {
				for _, fb := range b.Forms {
					if strings.Contains(fb, fa) {
						return errors.New("two generated values overlap; use another run ID")
					}
				}
			}
		}
	}
	return nil
}

// Canadian area codes. Numbers 555-0100 to 555-0199 are reserved for fiction in each.
var areaCodes = []string{
	"204", "226", "236", "249", "250", "263", "289", "306", "343", "354", "365", "367", "368", "382",
	"403", "416", "418", "428", "431", "437", "438", "450", "468", "474", "506", "514", "519", "548",
	"579", "581", "584", "587", "604", "613", "639", "647", "672", "683", "705", "709", "742", "753",
	"778", "780", "782", "807", "819", "825", "867", "873", "879", "902", "905",
}

const (
	consonants    = "bcdfgklmnprstvz"
	vowels        = "aeiou"
	tokenAlphabet = "abcdefghjkmnpqrstuvwxyz234567890"
	postalFirst   = "GHJ"
	postalLetters = "ABCEGHJKLMNPRSTVWXYZ"
	syllables     = uint64(len(consonants) * len(vowels))
)

var emailDomains = []string{"example.com", "example.net", "example.org"}

// The size of each field's value space.
var (
	spaceGiven   = syllables * syllables * syllables
	spaceFamily  = spaceGiven * syllables
	spaceStreet  = spaceGiven
	spaceEmail   = uint64(1 << 30) // 32^6
	spacePhone   = uint64(len(areaCodes)) * 100
	spaceSIN     = uint64(90_000_000 * 9)
	spaceBirth   = uint64(27_000) // days
	spacePostal  = uint64(3 * 10 * 20 * 10 * 20 * 10)
	spaceAccount = uint64(100_000_000)
)

func person(serial, nonce uint64, number int) Person {
	at := func(space uint64) uint64 { return spread(serial, nonce, space) }
	street := (at(spaceStreet) + 100_003) % spaceStreet // shifted, or it would match the given name
	token := at(spaceEmail)
	phone := at(spacePhone)
	return Person{
		PersonID:      fmt.Sprintf("p%02d", number),
		GivenName:     "Test" + syllableText(at(spaceGiven), 3),
		FamilyName:    "Faux" + syllableText(at(spaceFamily), 4),
		Email:         "fake." + tokenText(token) + "@" + emailDomains[token%uint64(len(emailDomains))],
		Phone:         fmt.Sprintf("+1-%s-555-01%02d", areaCodes[phone/100], phone%100),
		SIN:           invalidSIN(at(spaceSIN)),
		DateOfBirth:   time.Date(1930, 1, 1+int(at(spaceBirth)), 0, 0, 0, 0, time.UTC).Format(time.DateOnly), //nolint:gosec // below 27,000
		StreetAddress: fmt.Sprintf("%d rue Imaginaire-%s", 100+street%9900, title(syllableText(street, 3))),
		PostalCode:    postalText(at(spacePostal)),
		AccountNumber: fmt.Sprintf("9990%08d", at(spaceAccount)),
	}
}

const step = 618_033_989

// spread maps (serial, nonce) into [0, space) so that different serials never collide,
// whatever the nonces. The index keeps the serial in its remainder modulo `serials`, and
// multiplying by a number coprime to space only reorders the space. A test checks the latter.
func spread(serial, nonce, space uint64) uint64 {
	index := serial + serials*(nonce%(space/serials))
	return index % space * (step % space) % space
}

func syllableText(n uint64, count int) string {
	b := make([]byte, 0, 2*count)
	for range count {
		s := n % syllables
		n /= syllables
		b = append(b, consonants[s/uint64(len(vowels))], vowels[s%uint64(len(vowels))])
	}
	return string(b)
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func tokenText(n uint64) string {
	var b [6]byte
	for i := range b {
		b[i] = tokenAlphabet[n%32]
		n /= 32
	}
	return string(b[:])
}

func postalText(n uint64) string {
	digit := func() byte { d := byte('0' + n%10); n /= 10; return d }
	letter := func(set string) byte { l := set[n%uint64(len(set))]; n /= uint64(len(set)); return l }
	return string([]byte{letter(postalFirst), digit(), letter(postalLetters), ' ', digit(), letter(postalLetters), digit()})
}

// invalidSIN never returns a number that passes the check used for real SINs: it works
// out the correct last digit, then moves away from it by 1 to 9.
func invalidSIN(n uint64) string {
	body := strconv.FormatUint(10_000_000+n/9, 10)
	wrong := (luhnDigit(body) + int(n%9) + 1) % 10 //nolint:gosec // n%9 is below 9
	s := body + strconv.Itoa(wrong)
	return s[:3] + " " + s[3:6] + " " + s[6:]
}

// luhnDigit is the check digit that would make body valid.
func luhnDigit(body string) int {
	sum := 0
	for i := range len(body) {
		d := int(body[len(body)-1-i] - '0')
		if i%2 == 0 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return (10 - sum%10) % 10
}
