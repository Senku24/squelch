// Package promscrape reads a Prometheus text exposition (a service's /metrics) and sums
// samples by metric name and label filter. The load tests use it to compare server-side
// counters (origin requests, dropped WebSocket messages, RSS) before and after a run.
package promscrape

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Sample is one exposition line.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// Snapshot is every sample of one scrape.
type Snapshot []Sample

// Parse reads the text format. Comments, blank lines and unparsable lines are skipped.
func Parse(r io.Reader) (Snapshot, error) {
	var out Snapshot
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		s, ok := parseLine(line)
		if ok {
			out = append(out, s)
		}
	}
	return out, sc.Err()
}

func parseLine(line string) (Sample, bool) {
	s := Sample{Labels: map[string]string{}}
	rest := line
	if i := strings.IndexAny(line, "{ "); i >= 0 && line[i] == '{' {
		s.Name = line[:i]
		j := strings.LastIndexByte(line, '}')
		if j < i {
			return s, false
		}
		if !parseLabels(line[i+1:j], s.Labels) {
			return s, false
		}
		rest = strings.TrimSpace(line[j+1:])
	} else {
		name, r, ok := strings.Cut(line, " ")
		if !ok {
			return s, false
		}
		s.Name, rest = name, strings.TrimSpace(r)
	}
	val, _, _ := strings.Cut(rest, " ") // drop optional timestamp
	v, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return s, false
	}
	s.Value = v
	return s, true
}

func parseLabels(body string, into map[string]string) bool {
	for len(body) > 0 {
		body = strings.TrimLeft(body, " ,")
		if body == "" {
			break
		}
		eq := strings.IndexByte(body, '=')
		if eq < 0 || eq+1 >= len(body) || body[eq+1] != '"' {
			return false
		}
		key := strings.TrimSpace(body[:eq])
		var b strings.Builder
		i := eq + 2
		for ; i < len(body); i++ {
			c := body[i]
			if c == '\\' && i+1 < len(body) {
				i++
				switch body[i] {
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte(body[i])
				}
				continue
			}
			if c == '"' {
				break
			}
			b.WriteByte(c)
		}
		if i >= len(body) {
			return false
		}
		into[key] = b.String()
		body = body[i+1:]
	}
	return true
}

// Sum adds every sample named name whose labels include all of match.
func (s Snapshot) Sum(name string, match map[string]string) float64 {
	total := 0.0
	for _, smp := range s {
		if smp.Name != name {
			continue
		}
		ok := true
		for k, v := range match {
			if smp.Labels[k] != v {
				ok = false
				break
			}
		}
		if ok {
			total += smp.Value
		}
	}
	return total
}

// SumBy groups name's samples by one label's value.
func (s Snapshot) SumBy(name, label string) map[string]float64 {
	out := map[string]float64{}
	for _, smp := range s {
		if smp.Name == name {
			out[smp.Labels[label]] += smp.Value
		}
	}
	return out
}

// Fetch scrapes url. An empty url returns an empty snapshot and no error, so callers can make
// server metrics optional.
func Fetch(ctx context.Context, url string) (Snapshot, error) {
	if url == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scrape %s: HTTP %d", url, resp.StatusCode)
	}
	return Parse(resp.Body)
}
