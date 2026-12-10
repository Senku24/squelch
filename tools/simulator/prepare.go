package main

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
	"github.com/squelch/squelch/tools/simulator/internal/timeline"
)

// prepared is a loaded scenario with its audio rendered and timeline compiled.
type prepared struct {
	S       *scenario.Scenario
	TL      *timeline.Timeline
	Audio   []render.Audio
	Carrier map[int]render.Audio
}

func prepare(ctx context.Context, path string, r *render.Renderer) (*prepared, error) {
	s, err := scenario.Load(path)
	if err != nil {
		return nil, err
	}
	p := &prepared{S: s, Audio: make([]render.Audio, len(s.Transmissions)), Carrier: map[int]render.Audio{}}

	sem := make(chan struct{}, max(2, runtime.NumCPU()))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for i, t := range s.Transmissions {
		wg.Add(1)
		go func(i int, t scenario.Transmission) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var a render.Audio
			var err error
			switch {
			case t.ToneHz != 0:
				a, err = r.Tone(ctx, t.ToneHz, t.ToneS)
			case t.Audio != "":
				a, err = r.Recording(ctx, filepath.Join(s.Dir, t.Audio), t.AudioRaw)
			default:
				a, err = r.Speech(ctx, t.Text, t.Voice)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("%s: transmission %d: %w", s.Name, i, err)
			}
			p.Audio[i] = a
		}(i, t)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	for i, f := range s.Faults {
		if f.Kind == scenario.FaultStuckCarrier {
			a, err := r.Carrier(ctx, 2)
			if err != nil {
				return nil, err
			}
			p.Carrier[i] = a
		}
	}
	p.TL, err = timeline.Build(s, p.Audio, p.Carrier)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Name, err)
	}
	return p, nil
}
