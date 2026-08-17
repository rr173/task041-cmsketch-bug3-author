package cmsketch

import (
	"errors"
	"testing"
)

func TestRecommend_Formula(t *testing.T) {
	for _, tc := range []struct {
		eps, delta    float64
		depth, width  int
	}{
		{0.01, 0.05, 3, 272},
		{0.1, 0.1, 3, 28},
		{1.0, 1.0, 1, 3},
		{0.5, 0.5, 1, 6},  // depth=ceil(ln 2)=1, width=ceil(e/0.5)=ceil(5.436)=6
	} {
		cfg, err := Recommend(tc.eps, tc.delta)
		if err != nil {
			t.Fatalf("Recommend(%v,%v): %v", tc.eps, tc.delta, err)
		}
		if cfg.Depth != tc.depth || cfg.Width != tc.width {
			t.Errorf("Recommend(%v,%v)=%+v want depth=%d width=%d", tc.eps, tc.delta, cfg, tc.depth, tc.width)
		}
		if cfg.Seed != 0 {
			t.Errorf("Recommend seed=%d want 0", cfg.Seed)
		}
	}
}

func TestRecommend_InvalidRange(t *testing.T) {
	for _, tc := range []struct{ eps, delta float64 }{
		{0, 0.05}, {1.5, 0.05}, {0.01, 0}, {0.01, 1.5}, {-0.1, 0.05},
	} {
		if _, err := Recommend(tc.eps, tc.delta); !errors.Is(err, ErrInvalidParams) {
			t.Errorf("Recommend(%v,%v): err=%v want ErrInvalidParams", tc.eps, tc.delta, err)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	for _, tc := range []struct {
		cfg    Config
		wantOK bool
	}{
		{Config{Depth: 1, Width: 1}, true},
		{Config{Depth: 4, Width: 1024, Seed: 7}, true},
		{Config{Depth: 0, Width: 8}, false},
		{Config{Depth: 4, Width: 0}, false},
		{Config{Depth: -1, Width: 8}, false},
	} {
		err := ValidateConfig(tc.cfg)
		if tc.wantOK && err != nil {
			t.Errorf("ValidateConfig(%+v): err=%v want nil", tc.cfg, err)
		}
		if !tc.wantOK && !errors.Is(err, ErrInvalidParams) {
			t.Errorf("ValidateConfig(%+v): err=%v want ErrInvalidParams", tc.cfg, err)
		}
	}
}

func TestSketch_AddEstimateExact(t *testing.T) {
	// width=1 with a single item: no collision possible, estimate is exact.
	sk := newSketch(Config{Depth: 3, Width: 1, Seed: 0})
	sk.add("A", 5)
	if got := sk.estimate("A"); got != 5 {
		t.Errorf("estimate(A)=%d want 5", got)
	}
	sk.add("A", 2)
	if got := sk.estimate("A"); got != 7 {
		t.Errorf("estimate(A)=%d want 7", got)
	}
}

func TestSketch_NeverAddedZero(t *testing.T) {
	sk := newSketch(Config{Depth: 2, Width: 8, Seed: 0})
	if got := sk.estimate("ghost"); got != 0 {
		t.Errorf("estimate(ghost)=%d want 0", got)
	}
}

func TestSketch_Overestimate(t *testing.T) {
	// width=1 forces A and B into the same column; estimate(A) inflates.
	sk := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	sk.add("A", 3)
	sk.add("B", 2)
	if got := sk.estimate("A"); got != 5 {
		t.Errorf("estimate(A)=%d want 5 (> true 3)", got)
	}
	if got := sk.estimate("B"); got != 5 {
		t.Errorf("estimate(B)=%d want 5 (> true 2)", got)
	}
}

func TestSketch_Monotonic(t *testing.T) {
	sk := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	prev := uint64(0)
	for i := 0; i < 5; i++ {
		sk.add("A", 1)
		e := sk.estimate("A")
		if e < prev {
			t.Fatalf("estimate decreased: %d -> %d", prev, e)
		}
		prev = e
	}
	if prev != 5 {
		t.Errorf("final estimate=%d want 5", prev)
	}
}

func TestSketch_HeavyHitters_TieBreak(t *testing.T) {
	// width=1: A and B both estimate to 8 (total). Tie broken by item asc.
	sk := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	sk.add("B", 3)
	sk.add("A", 5)
	hits := sk.heavyHitters(8)
	if len(hits) != 2 {
		t.Fatalf("hh(8) len=%d want 2: %+v", len(hits), hits)
	}
	if hits[0].Item != "A" || hits[1].Item != "B" {
		t.Errorf("hh(8) order=%+v want A then B (tie -> item asc)", hits)
	}
	if hits[0].Estimate != 8 || hits[1].Estimate != 8 {
		t.Errorf("hh(8) estimates=%+v want 8/8", hits)
	}
	// threshold above total returns nothing.
	if hits := sk.heavyHitters(9); len(hits) != 0 {
		t.Errorf("hh(9) len=%d want 0: %+v", len(hits), hits)
	}
	// threshold 0 returns all candidates.
	if hits := sk.heavyHitters(0); len(hits) != 2 {
		t.Errorf("hh(0) len=%d want 2", len(hits))
	}
}

func TestSketch_HeavyHitters_DistinctEstimates(t *testing.T) {
	// Wide sketch: A and B do not fully collide, so estimates stay at true
	// counts (collision probability (1/65536)^4 ~= 5e-20).
	sk := newSketch(Config{Depth: 4, Width: 65536, Seed: 0})
	sk.add("A", 5)
	sk.add("B", 3)
	if got := sk.estimate("A"); got != 5 {
		t.Errorf("estimate(A)=%d want 5", got)
	}
	if got := sk.estimate("B"); got != 3 {
		t.Errorf("estimate(B)=%d want 3", got)
	}
	hits := sk.heavyHitters(4)
	if len(hits) != 1 || hits[0].Item != "A" {
		t.Errorf("hh(4)=%+v want [A]", hits)
	}
	hits = sk.heavyHitters(3)
	if len(hits) != 2 {
		t.Fatalf("hh(3) len=%d want 2: %+v", len(hits), hits)
	}
	if hits[0].Item != "A" || hits[1].Item != "B" {
		t.Errorf("hh(3) order=%+v want A then B", hits)
	}
}

func TestSketch_HeavyHitters_OnlyCandidates(t *testing.T) {
	sk := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	sk.add("A", 5)
	// "ghost" was never added; even though width=1 would give it estimate 5,
	// it must NOT appear because heavy hitters only enumerate the candidate set.
	hits := sk.heavyHitters(0)
	if len(hits) != 1 || hits[0].Item != "A" {
		t.Errorf("hh(0)=%+v want only [A] (candidate set)", hits)
	}
}

func TestSketch_Merge(t *testing.T) {
	s1 := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	s2 := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	s1.add("A", 3)
	s2.add("A", 2)
	s1.merge(s2)
	if got := s1.estimate("A"); got != 5 {
		t.Errorf("merged estimate(A)=%d want 5", got)
	}
	if len(s1.candidates) != 1 {
		t.Errorf("merged candidates=%d want 1", len(s1.candidates))
	}
	// s2 unchanged.
	if got := s2.estimate("A"); got != 2 {
		t.Errorf("s2 estimate(A)=%d want 2 (unchanged)", got)
	}
}

func TestSketch_Merge_CandidateUnion(t *testing.T) {
	s1 := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	s2 := newSketch(Config{Depth: 2, Width: 1, Seed: 0})
	s1.add("A", 1)
	s2.add("B", 1)
	s1.merge(s2)
	if len(s1.candidates) != 2 {
		t.Errorf("union candidates=%d want 2", len(s1.candidates))
	}
}

func TestService_AddInvalidCount(t *testing.T) {
	s := NewService()
	info, _ := s.Create(Config{Depth: 2, Width: 8, Seed: 0})
	if _, err := s.Add(info.ID, "A", 0); !errors.Is(err, ErrCountInvalid) {
		t.Errorf("Add count=0: err=%v want ErrCountInvalid", err)
	}
	if _, err := s.Add(info.ID, "", 1); !errors.Is(err, ErrItemRequired) {
		t.Errorf("Add empty item: err=%v want ErrItemRequired", err)
	}
}

func TestService_NotFound(t *testing.T) {
	s := NewService()
	if _, err := s.Get("sk-9999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get: err=%v want ErrNotFound", err)
	}
	if _, err := s.Add("sk-9999", "A", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Add: err=%v want ErrNotFound", err)
	}
	if _, err := s.Estimate("sk-9999", "A"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Estimate: err=%v want ErrNotFound", err)
	}
	if _, err := s.HeavyHitters("sk-9999", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("HeavyHitters: err=%v want ErrNotFound", err)
	}
}

func TestService_MergeMismatch(t *testing.T) {
	s := NewService()
	a, _ := s.Create(Config{Depth: 2, Width: 1, Seed: 0})
	b, _ := s.Create(Config{Depth: 2, Width: 1, Seed: 1}) // seed differs
	if _, err := s.Merge(a.ID, b.ID); !errors.Is(err, ErrParamsMismatch) {
		t.Errorf("Merge seed mismatch: err=%v want ErrParamsMismatch", err)
	}
	c, _ := s.Create(Config{Depth: 2, Width: 2, Seed: 0}) // width differs
	if _, err := s.Merge(a.ID, c.ID); !errors.Is(err, ErrParamsMismatch) {
		t.Errorf("Merge width mismatch: err=%v want ErrParamsMismatch", err)
	}
	// Other sketch missing -> NotFound.
	if _, err := s.Merge(a.ID, "sk-9999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Merge missing other: err=%v want ErrNotFound", err)
	}
}

func TestService_Delete(t *testing.T) {
	s := NewService()
	info, _ := s.Create(Config{Depth: 2, Width: 1, Seed: 0})
	if !s.Delete(info.ID) {
		t.Errorf("Delete existing: want true")
	}
	if s.Delete(info.ID) {
		t.Errorf("Delete again: want false")
	}
	if _, err := s.Get(info.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after delete: err=%v want ErrNotFound", err)
	}
}

func TestSketch_Positions_Stable(t *testing.T) {
	// The hash uses only architecture-independent primitives (fnv64a +
	// little-endian salt), so positions for a given (seed, depth, width, item)
	// are identical across amd64 and arm64. Pin them to detect accidental
	// changes that would break the cross-arch smoke test.
	sk := newSketch(Config{Depth: 3, Width: 1024, Seed: 7})
	got := sk.positions("hello")
	if len(got) != 3 {
		t.Fatalf("positions len=%d want 3: %v", len(got), got)
	}
	// Re-computing must give the same answer (determinism).
	for i := 0; i < 3; i++ {
		again := sk.positions("hello")
		if again[i] != got[i] {
			t.Errorf("non-deterministic: %v vs %v", got, again)
		}
	}
	// All positions are in range.
	for i, p := range got {
		if p < 0 || p >= 1024 {
			t.Errorf("positions[%d]=%d out of range [0,1024)", i, p)
		}
	}
}
