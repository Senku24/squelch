package profile

import (
	"context"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	p, err := Parse("0s:10, 10s:110 ,20s:110")
	if err != nil {
		t.Fatal(err)
	}
	if p.Duration() != 20*time.Second || p.Peak() != 110 {
		t.Fatalf("duration %v peak %v", p.Duration(), p.Peak())
	}
	if got := p.RateAt(5 * time.Second); math.Abs(got-60) > 1e-9 {
		t.Fatalf("RateAt(5s) = %v, want 60", got)
	}
	// 10 s ramp 10→110 = 600, 10 s at 110 = 1100.
	if got := p.Total(); math.Abs(got-1700) > 1e-9 {
		t.Fatalf("Total = %v", got)
	}
	for _, bad := range []string{"", "0s:1", "1s:1,2s:2", "0s:1,0s:2", "0s:-1,1s:1", "0s:1,x:2", "0s:1,2s:2,1s:3"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) should fail", bad)
		}
	}
}

func TestTimeOfInvertsArea(t *testing.T) {
	p, _ := Parse("0s:10,10s:110,20s:110,30s:0")
	for _, a := range []float64{0, 1, 50, 599, 600, 601, 1700, 2000, p.Total()} {
		at, ok := p.TimeOf(a)
		if !ok {
			t.Fatalf("TimeOf(%v) not ok", a)
		}
		// Integrate numerically up to at and compare.
		var area float64
		const step = time.Millisecond
		for x := time.Duration(0); x < at; x += step {
			area += p.RateAt(x+step/2) * step.Seconds()
		}
		if math.Abs(area-a) > 0.5 {
			t.Fatalf("area to TimeOf(%v)=%v is %v", a, at, area)
		}
	}
	if _, ok := p.TimeOf(p.Total() + 1); ok {
		t.Fatal("TimeOf beyond total should be !ok")
	}
}

func TestUniformArrivalsCount(t *testing.T) {
	p := Constant(100, 10*time.Second)
	a := NewArrivals(p, false, 1)
	n := 0
	var last time.Duration
	for {
		off, ok := a.Next()
		if !ok {
			break
		}
		if off < last {
			t.Fatal("arrivals must be ordered")
		}
		last = off
		n++
	}
	if n != 1000 {
		t.Fatalf("got %d arrivals, want 1000", n)
	}
	if first, _ := NewArrivals(p, false, 1).Next(); first != 5*time.Millisecond {
		t.Fatalf("first arrival at %v, want 5ms", first)
	}
}

func TestPoissonArrivalsCount(t *testing.T) {
	p := Push(20, 100, time.Minute)
	a := NewArrivals(p, true, 42)
	n := 0
	for {
		if _, ok := a.Next(); !ok {
			break
		}
		n++
	}
	want := p.Total()
	if math.Abs(float64(n)-want) > 4*math.Sqrt(want) {
		t.Fatalf("poisson count %d far from expected %.0f", n, want)
	}
}

func TestPushShape(t *testing.T) {
	p := Push(10, 100, 2*time.Minute)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if p.RateAt(30*time.Second) != 10 || p.RateAt(2*time.Minute) != 1000 {
		t.Fatalf("unexpected push shape: %v %v", p.RateAt(30*time.Second), p.RateAt(2*time.Minute))
	}
}

func TestDriveOpenLoopSaturation(t *testing.T) {
	p := Constant(2000, 200*time.Millisecond) // 400 arrivals
	var fired, saturated atomic.Int64
	block := make(chan struct{})
	done := make(chan struct{})
	go func() {
		Drive(context.Background(), time.Now(), NewArrivals(p, false, 1), 10,
			func(int, time.Time) { fired.Add(1); <-block },
			func(int, time.Time) { saturated.Add(1) })
		close(done)
	}()
	for deadline := time.Now().Add(5 * time.Second); fired.Load()+saturated.Load() < 400 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("Drive returned while callbacks were still running")
	default:
	}
	close(block)
	<-done
	if fired.Load() != 10 {
		t.Fatalf("fired %d, want 10 (in-flight bound)", fired.Load())
	}
	if fired.Load()+saturated.Load() != 400 {
		t.Fatalf("fired+saturated = %d, want 400 (no arrival may be silently delayed)", fired.Load()+saturated.Load())
	}
}
