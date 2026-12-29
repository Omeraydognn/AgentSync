package protocol

// CausalOrder represents the happens-before relationship between two vector clocks.
type CausalOrder int

const (
	CausalEqual CausalOrder = iota
	CausalBefore
	CausalAfter
	CausalConcurrent
)

func (o CausalOrder) String() string {
	switch o {
	case CausalEqual:
		return "equal"
	case CausalBefore:
		return "before"
	case CausalAfter:
		return "after"
	case CausalConcurrent:
		return "concurrent"
	default:
		return "unknown"
	}
}

// VectorClock tracks logical timestamps per node for causal ordering across distributed agents.
type VectorClock map[string]uint64

// NewVectorClock creates an empty VectorClock.
func NewVectorClock() VectorClock {
	return make(VectorClock)
}

// Tick increments the logical clock for nodeID and returns the new value.
func (vc VectorClock) Tick(nodeID string) uint64 {
	if nodeID == "" {
		return 0
	}
	vc[nodeID]++
	return vc[nodeID]
}

// Merge takes the element-wise maximum of vc and other in place.
func (vc VectorClock) Merge(other VectorClock) {
	for node, ts := range other {
		if ts > vc[node] {
			vc[node] = ts
		}
	}
}

// Clone returns a deep copy of the vector clock.
func (vc VectorClock) Clone() VectorClock {
	cp := make(VectorClock, len(vc))
	for k, v := range vc {
		cp[k] = v
	}
	return cp
}

// Compare determines the causal ordering between vc and other.
func (vc VectorClock) Compare(other VectorClock) CausalOrder {
	less := false
	greater := false

	seen := make(map[string]struct{}, len(vc)+len(other))
	for k := range vc {
		seen[k] = struct{}{}
	}
	for k := range other {
		seen[k] = struct{}{}
	}

	for k := range seen {
		a := vc[k]
		b := other[k]
		if a < b {
			less = true
		} else if a > b {
			greater = true
		}
		if less && greater {
			return CausalConcurrent
		}
	}

	switch {
	case less:
		return CausalBefore
	case greater:
		return CausalAfter
	default:
		return CausalEqual
	}
}

// HappensBefore reports whether vc strictly precedes other.
func (vc VectorClock) HappensBefore(other VectorClock) bool {
	return vc.Compare(other) == CausalBefore
}
