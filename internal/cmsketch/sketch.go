// Package cmsketch implements a Count-Min Sketch frequency estimator.
//
// A Count-Min Sketch is a probabilistic data structure that estimates the
// frequency of items using a depth×width grid of counters and depth
// independent hash functions. Adding an item increments one counter per row;
// estimating takes the minimum across rows. The estimate is therefore always
// greater than or equal to the true count (it only overestimates).
//
// The package also provides a Service that owns a registry of named sketches
// and a Recommend helper that derives (depth, width) from a desired relative
// error epsilon and failure probability delta.
package cmsketch

import (
	"encoding/binary"
	"errors"
	"hash/fnv"
	"math"
	"sort"
	"sync"
)

// Sentinel errors returned by the service. The HTTP layer maps these to
// status codes.
var (
	ErrNotFound         = errors.New("草图不存在")
	ErrInvalidParams    = errors.New("参数非法")
	ErrCountInvalid     = errors.New("count 必须为正整数")
	ErrThresholdInvalid = errors.New("threshold 必须为非负整数")
	ErrParamsMismatch   = errors.New("草图参数不匹配")
	ErrItemRequired     = errors.New("item 不能为空")
	ErrOtherRequired    = errors.New("other_id 不能为空")
)

// rowMixPrime is the golden-ratio constant used to decorrelate the per-row
// hash salts so that distinct rows select (nearly) independent columns.
const rowMixPrime uint64 = 0x9e3779b97f4a7c15

// maxDim caps depth/width to avoid pathological allocations when epsilon or
// delta is vanishingly small.
const maxDim = 1 << 20

// Config holds the parameters of a sketch.
type Config struct {
	Depth int
	Width int
	Seed  uint64
}

// Info is the public metadata snapshot of a sketch.
type Info struct {
	ID         string `json:"id"`
	Depth      int    `json:"depth"`
	Width      int    `json:"width"`
	Seed       uint64 `json:"seed"`
	Candidates int    `json:"candidates"`
}

// Hit is one heavy-hitter result entry.
type Hit struct {
	Item     string `json:"item"`
	Estimate uint64 `json:"estimate"`
}

// Sketch is a single Count-Min Sketch.
//
// All fields are accessed only under the owning Service's mutex, so the type
// itself is not concurrency-safe in isolation.
type Sketch struct {
	depth    int
	width    int
	seed     uint64
	counters [][]uint64

	// candidates is the set of items ever added; candidateOrder keeps the
	// first-seen insertion order so heavy-hitter iteration is stable before
	// sorting.
	candidates     map[string]struct{}
	candidateOrder []string
}

// newSketch allocates a sketch with the given config. The caller is expected
// to have validated the config already.
func newSketch(cfg Config) *Sketch {
	rows := make([][]uint64, cfg.Depth)
	for i := range rows {
		rows[i] = make([]uint64, cfg.Width)
	}
	return &Sketch{
		depth:      cfg.Depth,
		width:      cfg.Width,
		seed:       cfg.Seed,
		counters:   rows,
		candidates: make(map[string]struct{}),
	}
}

// positions returns, for each row, the column index selected for item. The
// hash is seeded per row with a salt derived from (seed, row) so different
// rows land in (nearly) independent columns. The computation is
// architecture-independent (fnv64a + little-endian salt), so positions are
// identical on amd64 and arm64.
func (s *Sketch) positions(item string) []int {
	pos := make([]int, s.depth)
	var b [8]byte
	for i := 0; i < s.depth; i++ {
		h := fnv.New64a()
		salt := s.seed ^ ((uint64(i) + 1) * rowMixPrime)
		binary.LittleEndian.PutUint64(b[:], salt)
		h.Write(b[:])
		h.Write([]byte(item))
		pos[i] = int(h.Sum64() % uint64(s.width))
	}
	return pos
}

// add increments the item's counters by count and records the item in the
// candidate set.
func (s *Sketch) add(item string, count uint64) {
	pos := s.positions(item)
	for i := 0; i < s.depth; i++ {
		s.counters[i][pos[i]] += count
	}
	s.remember(item)
}

// remember adds item to the candidate set, preserving first-seen order.
func (s *Sketch) remember(item string) {
	if _, ok := s.candidates[item]; ok {
		return
	}
	s.candidates[item] = struct{}{}
	s.candidateOrder = append(s.candidateOrder, item)
}

// estimate returns the minimum counter value across rows for item. For an
// item never added this is 0 (counters start at zero); it is always an
// overestimate of the true count.
func (s *Sketch) estimate(item string) uint64 {
	pos := s.positions(item)
	var min uint64 = math.MaxUint64
	for i := 0; i < s.depth; i++ {
		c := s.counters[i][pos[i]]
		if c < min {
			min = c
		}
	}
	return min
}

// heavyHitters returns candidate items whose estimate is at least threshold,
// sorted by estimate descending and then by item ascending for stable ties.
func (s *Sketch) heavyHitters(threshold uint64) []Hit {
	var hits []Hit
	for _, item := range s.candidateOrder {
		e := s.estimate(item)
		if e >= threshold {
			hits = append(hits, Hit{Item: item, Estimate: e})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Estimate != hits[j].Estimate {
			return hits[i].Estimate > hits[j].Estimate
		}
		return hits[i].Item < hits[j].Item
	})
	return hits
}

// merge adds other's counters into this sketch pointwise and unions the
// candidate sets. The caller must have verified identical configs.
func (s *Sketch) merge(other *Sketch) {
	for i := 0; i < s.depth; i++ {
		for j := 0; j < s.width; j++ {
			s.counters[i][j] += other.counters[i][j]
		}
	}
	for _, item := range other.candidateOrder {
		if _, ok := s.candidates[item]; !ok {
			s.candidates[item] = struct{}{}
		}
	}
}

// info returns a metadata snapshot for the given id.
func (s *Sketch) info(id string) Info {
	return Info{
		ID:         id,
		Depth:      s.depth,
		Width:      s.width,
		Seed:       s.seed,
		Candidates: len(s.candidates),
	}
}

// Recommend derives (depth, width) from a desired relative error epsilon and
// failure probability delta:
//
//	depth = max(1, ceil(ln(1/delta)))
//	width = max(1, ceil(e / epsilon))
//
// Both epsilon and delta must lie in (0, 1]; otherwise ErrInvalidParams is
// returned. The returned seed is 0.
func Recommend(epsilon, delta float64) (Config, error) {
	if !(epsilon > 0 && epsilon <= 1) {
		return Config{}, ErrInvalidParams
	}
	if !(delta > 0 && delta <= 1) {
		return Config{}, ErrInvalidParams
	}
	depthF := math.Ceil(math.Log(1.0 / delta))
	widthF := math.Ceil(math.E / epsilon)
	if math.IsNaN(depthF) || math.IsNaN(widthF) || depthF > maxDim || widthF > maxDim {
		return Config{}, ErrInvalidParams
	}
	depth := int(depthF)
	if depth < 1 {
		depth = 1
	}
	width := int(widthF)
	if width < 1 {
		width = 1
	}
	return Config{Depth: depth, Width: width, Seed: 0}, nil
}

// ValidateConfig checks explicit depth/width/seed parameters.
func ValidateConfig(cfg Config) error {
	if cfg.Depth < 1 || cfg.Width < 1 {
		return ErrInvalidParams
	}
	if cfg.Depth > maxDim || cfg.Width > maxDim {
		return ErrInvalidParams
	}
	// seed is uint64, always >= 0.
	return nil
}

// Service owns a registry of named sketches.
type Service struct {
	mu       sync.Mutex
	sketches map[string]*Sketch
	nextID   int64
}

// NewService creates an empty service.
func NewService() *Service {
	return &Service{sketches: make(map[string]*Sketch)}
}

// Recommend derives (depth, width) from epsilon/delta without creating a
// sketch. It delegates to the package-level Recommend.
func (s *Service) Recommend(epsilon, delta float64) (Config, error) {
	return Recommend(epsilon, delta)
}

// Create creates a sketch from explicit parameters.
func (s *Service) Create(cfg Config) (Info, error) {
	if err := ValidateConfig(cfg); err != nil {
		return Info{}, err
	}
	sk := newSketch(cfg)
	s.mu.Lock()
	id := s.allocIDLocked()
	s.sketches[id] = sk
	s.mu.Unlock()
	return sk.info(id), nil
}

// CreateFromBudget creates a sketch from epsilon/delta, optionally overriding
// the seed (0 by default).
func (s *Service) CreateFromBudget(epsilon, delta float64, seed uint64) (Info, error) {
	cfg, err := Recommend(epsilon, delta)
	if err != nil {
		return Info{}, err
	}
	cfg.Seed = seed
	return s.Create(cfg)
}

// allocIDLocked returns the next sequential id. Caller holds s.mu.
func (s *Service) allocIDLocked() string {
	s.nextID++
	return idString(s.nextID)
}

// idString formats a numeric id as "sk-N".
func idString(n int64) string {
	// Inlined to avoid importing fmt just for this; manual decimal conversion.
	if n == 0 {
		return "sk-0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return "sk-" + string(buf[i:])
}

// Get returns metadata for a sketch.
func (s *Service) Get(id string) (Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.sketches[id]
	if !ok {
		return Info{}, ErrNotFound
	}
	return sk.info(id), nil
}

// Add increments the count for item and returns the new estimate.
func (s *Service) Add(id, item string, count uint64) (uint64, error) {
	if item == "" {
		return 0, ErrItemRequired
	}
	if count == 0 {
		return 0, ErrCountInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.sketches[id]
	if !ok {
		return 0, ErrNotFound
	}
	sk.add(item, count)
	return sk.estimate(item), nil
}

// Estimate returns the estimated frequency of item.
func (s *Service) Estimate(id, item string) (uint64, error) {
	if item == "" {
		return 0, ErrItemRequired
	}
	sk, ok := s.sketches[id]
	if !ok {
		return 0, ErrNotFound
	}
	return sk.estimate(item), nil
}

// HeavyHitters returns candidate items whose estimate is at least threshold.
func (s *Service) HeavyHitters(id string, threshold uint64) ([]Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.sketches[id]
	if !ok {
		return nil, ErrNotFound
	}
	return sk.heavyHitters(threshold), nil
}

// Merge folds otherID into id. Both sketches must share (depth, width, seed).
// It returns the merged candidate-set size.
func (s *Service) Merge(id, otherID string) (int, error) {
	if otherID == "" {
		return 0, ErrOtherRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sk, ok := s.sketches[id]
	if !ok {
		return 0, ErrNotFound
	}
	other, ok := s.sketches[otherID]
	if !ok {
		return 0, ErrNotFound
	}
	if sk.depth != other.depth || sk.width != other.width || sk.seed != other.seed {
		return 0, ErrParamsMismatch
	}
	sk.merge(other)
	return len(sk.candidates), nil
}

// Delete removes a sketch. It reports whether the sketch existed.
func (s *Service) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sketches[id]
	delete(s.sketches, id)
	return ok
}
