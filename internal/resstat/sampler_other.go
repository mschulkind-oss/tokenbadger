//go:build !linux

package resstat

import "context"

// Sampler is a no-op resource sampler on non-Linux platforms.
type Sampler struct{}

// NewSampler constructs a non-Linux stub sampler.
func NewSampler(_ Options) *Sampler {
	return &Sampler{}
}

// Sample returns nil, nil on non-Linux platforms.
func (s *Sampler) Sample(_ context.Context) ([]Sample, error) {
	return nil, nil
}
