package store

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vtalla-hq/borderline/internal/dbtest"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/people"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), dbtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func newRun(t *testing.T, s *Store, namespace string) people.File {
	t.Helper()
	f, err := s.CreateRun(t.Context(), namespace, "plaintext", 2)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOpenTwiceAtOnce(t *testing.T) {
	url := dbtest.URL(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			s, err := Open(t.Context(), url)
			if err != nil {
				t.Error(err)
				return
			}
			s.Close()
		})
	}
	wg.Wait()
}

func TestParallelRunsGetDifferentSlots(t *testing.T) {
	s := open(t)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen = map[int]bool{}
	)
	for range 10 {
		wg.Go(func() {
			f, err := s.CreateRun(t.Context(), "bank", "plaintext", 1)
			if err != nil {
				t.Error(err)
				return
			}
			slot, _, err := people.ParseRunID(f.RunID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || seen[slot] {
				t.Errorf("slot %d given out twice (%v)", slot, err)
			}
			seen[slot] = true
		})
	}
	wg.Wait()
}

func TestSlotUsedLongestAgoIsReused(t *testing.T) {
	s := open(t)
	// Every slot used, slot 57 longest ago.
	if _, err := s.pool.Exec(t.Context(), `
		INSERT INTO runs (id, slot, namespace, matcher, started_at)
		SELECT 'r' || lpad(n::text, 3, '0') || '-00000000', n, 'bank', 'plaintext',
		       now() - CASE WHEN n = 57 THEN interval '90 days' ELSE interval '30 days' END
		FROM generate_series(0, 199) n`); err != nil {
		t.Fatal(err)
	}
	if slot, _, _ := people.ParseRunID(newRun(t, s, "bank").RunID); slot != 57 {
		t.Errorf("reused slot %d, want 57", slot)
	}
}

func TestMarkersIncludeRecentRunsInTheNamespace(t *testing.T) {
	s := open(t)
	old, recent, elsewhere, current := newRun(t, s, "bank"), newRun(t, s, "bank"), newRun(t, s, "other"), newRun(t, s, "bank")
	if _, err := s.pool.Exec(t.Context(), `UPDATE runs SET started_at = now() - interval '8 days' WHERE id = $1`, old.RunID); err != nil {
		t.Fatal(err)
	}
	ms, err := s.Markers(t.Context(), current.RunID)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, m := range ms {
		count[m.RunID]++
	}
	each := 2 * len(people.Fields)
	if count[current.RunID] != each || count[recent.RunID] != each || count[old.RunID] != 0 || count[elsewhere.RunID] != 0 {
		t.Errorf("markers per run: %v", count)
	}
	want := current.Markers()[0]
	if !slices.ContainsFunc(ms, func(m people.Marker) bool {
		return m.RunID == want.RunID && m.Value == want.Value && slices.Equal(m.Forms, want.Forms)
	}) {
		t.Errorf("marker %+v did not survive storage", want)
	}
}

func sample(f people.File) Capture {
	m := f.Markers()[0]
	return Capture{
		ID: uuid.NewString(), RunID: f.RunID, Source: model.Source{Namespace: "bank", Workload: "api"},
		Destination: model.Destination{Host: "logs.example", IP: "192.0.2.1", Port: 443, Location: model.UnknownLocation("test")},
		Method:      "POST", Path: "/v1", BodyBytes: 10, StartedAt: time.Now(),
		Findings: []model.Finding{{
			ID: uuid.NewString(), Field: string(m.Field), Fingerprint: model.Fingerprint(string(m.Field), "api", "logs.example", ""),
			Marker:   model.Marker{RunID: m.RunID, PersonID: m.PersonID, Value: m.Value},
			Evidence: model.Evidence{Part: "body", Steps: []string{"base64"}, Offset: 3, Excerpt: m.Value, JoinedWith: []string{uuid.NewString()}},
		}},
		Unreadable: []model.Unreadable{{ID: uuid.NewString(), Reason: "truncated", Detail: "test", SeenAt: time.Now()}},
	}
}

func TestCaptureRoundTrip(t *testing.T) {
	s := open(t)
	f := newRun(t, s, "bank")
	c := sample(f)
	if n, err := s.SaveCapture(t.Context(), c); err != nil || n != 1 {
		t.Fatalf("stored %d, %v", n, err)
	}
	if err := s.FinishRun(t.Context(), f.RunID, "finished"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Report(t.Context(), f.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 1 || len(r.Unreadable) != 1 || r.Run.FinishedAt == nil || r.Coverage.BodyBytes != 10 {
		t.Fatalf("report %+v", r)
	}
	got, want := r.Findings[0], c.Findings[0]
	if got.Marker != want.Marker || got.Source != c.Source || got.Destination.Host != "logs.example" ||
		got.Evidence.CaptureID != c.ID || got.Evidence.Path != "/v1" || got.Evidence.Offset != 3 ||
		!slices.Equal(got.Evidence.Steps, want.Evidence.Steps) || !slices.Equal(got.Evidence.JoinedWith, want.Evidence.JoinedWith) {
		t.Errorf("got %+v", got)
	}
	if r.Unreadable[0].CaptureID != c.ID || r.Unreadable[0].Destination.Location.LeftCanada.Answer != model.UnknownAnswer {
		t.Errorf("unreadable %+v", r.Unreadable[0])
	}
}

func TestCaptureIsStoredWholeOrNotAtAll(t *testing.T) {
	s := open(t)
	f := newRun(t, s, "bank")
	c := sample(f)
	c.Unreadable[0].Reason = "looks fine to me" // breaks a CHECK, after the capture and finding went in
	if _, err := s.SaveCapture(t.Context(), c); err == nil {
		t.Fatal("a made-up reason was stored")
	}
	r, err := s.Report(t.Context(), f.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Coverage.Captures != 0 || len(r.Findings) != 0 {
		t.Errorf("half a capture was stored: %+v", r)
	}
}

func TestSameCaptureTwice(t *testing.T) {
	s := open(t)
	c := sample(newRun(t, s, "bank"))
	if _, err := s.SaveCapture(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCapture(t.Context(), c); !errors.Is(err, ErrDuplicate) {
		t.Errorf("got %v", err)
	}
}

// The database refuses a contradictory location even if the Go check is skipped.
func TestDatabaseRefusesContradictoryLocation(t *testing.T) {
	s := open(t)
	c := sample(newRun(t, s, "bank"))
	c.Destination.Location.LeftCanada = model.Fact{Answer: model.Yes, Grade: model.Likely}
	if _, err := s.SaveCapture(t.Context(), c); err == nil {
		t.Error("stored data that left Canada without leaving Quebec")
	}
}

func TestReportForMissingRun(t *testing.T) {
	if _, err := open(t).Report(t.Context(), "r000-00000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestDroppedEventsNeverGoDown(t *testing.T) {
	s := open(t)
	f := newRun(t, s, "bank")
	for _, n := range []int64{0, 7, 2} {
		if err := s.SaveSensor(t.Context(), f.RunID, "ebpf", "node-1", n); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Report(t.Context(), f.RunID)
	if err != nil || r.Coverage.DroppedEvents != 7 || r.Coverage.EBPFSensors != 1 {
		t.Errorf("coverage %+v, %v", r.Coverage, err)
	}
}
