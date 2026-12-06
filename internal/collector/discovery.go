package collector

// DiscoverySnapshot is owned host inventory, not producer-supplied metadata.
// Resume is opaque private continuation state; never project it into public APIs.
type DiscoverySnapshot struct {
	Version     int
	Collections []string
	Roots       []Root
	NativeRoots map[string][]string
	Complete    bool
	Diagnostics []DiscoveryDiagnostic
	Resume      []string `json:"resume,omitempty"`
}
type DiscoveryDiagnostic struct {
	Code  string
	Count int
}

func (s DiscoverySnapshot) Clone() DiscoverySnapshot {
	s.Collections = append([]string{}, s.Collections...)
	s.Roots = append([]Root{}, s.Roots...)
	s.Diagnostics = append([]DiscoveryDiagnostic{}, s.Diagnostics...)
	s.Resume = append([]string{}, s.Resume...)
	m := make(map[string][]string, len(s.NativeRoots))
	for k, v := range s.NativeRoots {
		m[k] = append([]string{}, v...)
	}
	s.NativeRoots = m
	return s
}

// SetRoots atomically replaces authorized roots without discarding observations.
// Removed roots are not projected; re-adding a root can reuse bounded history.
func (c *Collector) SetRoots(roots []Root) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roots = append([]Root{}, roots...)
}
