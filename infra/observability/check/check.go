// Package check validates the observability config: YAML and JSON syntax, rule structure,
// severities, runbook links, and that every squelch:* series an alert or dashboard reads is
// defined by a recording rule. It is the stand-in for promtool in environments without it.
package check

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Rule is one recording or alerting rule.
type Rule struct {
	Record      string            `yaml:"record"`
	Alert       string            `yaml:"alert"`
	Expr        string            `yaml:"expr"`
	For         string            `yaml:"for"`
	Labels      map[string]string `yaml:"labels"`
	Annotations map[string]string `yaml:"annotations"`
}

// RuleFile is a Prometheus rule file.
type RuleFile struct {
	Groups []struct {
		Name     string `yaml:"name"`
		Interval string `yaml:"interval"`
		Rules    []Rule `yaml:"rules"`
	} `yaml:"groups"`
}

var (
	reSquelch = regexp.MustCompile(`squelch:[a-z0-9_:]+`)
	severities = map[string]bool{"page": true, "ticket": true, "warn": true}
	reDur     = regexp.MustCompile(`^\d+(ms|s|m|h|d|w|y)$`)
)

// Balanced checks (), [] and {} nesting outside string literals.
func Balanced(expr string) error {
	var stack []rune
	pairs := map[rune]rune{')': '(', ']': '[', '}': '{'}
	inStr := rune(0)
	for _, c := range expr {
		if inStr != 0 {
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			inStr = c
		case '(', '[', '{':
			stack = append(stack, c)
		case ')', ']', '}':
			if len(stack) == 0 || stack[len(stack)-1] != pairs[c] {
				return fmt.Errorf("unbalanced %q", c)
			}
			stack = stack[:len(stack)-1]
		}
	}
	if inStr != 0 {
		return fmt.Errorf("unterminated string")
	}
	if len(stack) > 0 {
		return fmt.Errorf("unclosed %q", stack[len(stack)-1])
	}
	return nil
}

// Report collects problems.
type Report struct{ Problems []string }

func (r *Report) addf(format string, a ...any) { r.Problems = append(r.Problems, fmt.Sprintf(format, a...)) }

// LoadRules parses every rule file in dir.
func LoadRules(dir string) (map[string]RuleFile, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil {
		return nil, err
	}
	out := map[string]RuleFile{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var rf RuleFile
		dec := yaml.NewDecoder(strings.NewReader(string(b)))
		dec.KnownFields(true)
		if err := dec.Decode(&rf); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		out[f] = rf
	}
	return out, nil
}

// Validate checks rules, dashboards and the YAML configs under root (infra/observability),
// resolving runbook links against repo (the repository root).
func Validate(root, repo string) Report {
	var r Report
	rules, err := LoadRules(filepath.Join(root, "prometheus", "rules"))
	if err != nil {
		r.addf("rules: %v", err)
		return r
	}
	defined := map[string]bool{}
	alerts := map[string]bool{}
	type use struct{ where, name string }
	var uses []use
	for f, rf := range rules {
		base := filepath.Base(f)
		if len(rf.Groups) == 0 {
			r.addf("%s: no groups", base)
		}
		for _, g := range rf.Groups {
			if g.Name == "" {
				r.addf("%s: group without name", base)
			}
			if g.Interval != "" && !reDur.MatchString(g.Interval) {
				r.addf("%s/%s: bad interval %q", base, g.Name, g.Interval)
			}
			for _, rule := range g.Rules {
				id := rule.Record + rule.Alert
				switch {
				case rule.Record != "" && rule.Alert != "":
					r.addf("%s: rule %s has both record and alert", base, id)
				case rule.Record == "" && rule.Alert == "":
					r.addf("%s/%s: rule without record or alert", base, g.Name)
				}
				if strings.TrimSpace(rule.Expr) == "" {
					r.addf("%s: %s has no expr", base, id)
				}
				if err := Balanced(rule.Expr); err != nil {
					r.addf("%s: %s expr: %v", base, id, err)
				}
				if rule.For != "" && !reDur.MatchString(rule.For) {
					r.addf("%s: %s bad for %q", base, id, rule.For)
				}
				for _, m := range reSquelch.FindAllString(rule.Expr, -1) {
					uses = append(uses, use{base + ":" + id, m})
				}
				if rule.Record != "" {
					if defined[rule.Record] {
						r.addf("%s: recording rule %s defined twice", base, rule.Record)
					}
					defined[rule.Record] = true
					if !strings.HasPrefix(rule.Record, "squelch:") {
						r.addf("%s: recording rule %s should use the squelch: prefix", base, rule.Record)
					}
				}
				if rule.Alert != "" {
					if alerts[rule.Alert] {
						r.addf("%s: alert %s defined twice", base, rule.Alert)
					}
					alerts[rule.Alert] = true
					if !severities[rule.Labels["severity"]] {
						r.addf("%s: alert %s severity %q not in page|ticket|warn", base, rule.Alert, rule.Labels["severity"])
					}
					if rule.Annotations["summary"] == "" {
						r.addf("%s: alert %s has no summary", base, rule.Alert)
					}
					rb := rule.Annotations["runbook_url"]
					if rb == "" {
						r.addf("%s: alert %s has no runbook_url", base, rule.Alert)
					} else if !strings.HasPrefix(rb, "http") {
						if _, err := os.Stat(filepath.Join(repo, rb)); err != nil {
							r.addf("%s: alert %s runbook %s does not exist", base, rule.Alert, rb)
						}
					}
				}
			}
		}
	}

	// Dashboards.
	dashes, _ := filepath.Glob(filepath.Join(root, "grafana", "dashboards", "*.json"))
	if len(dashes) == 0 {
		r.addf("no dashboards")
	}
	uids := map[string]bool{}
	for _, f := range dashes {
		b, err := os.ReadFile(f)
		if err != nil {
			r.addf("%v", err)
			continue
		}
		var d struct {
			UID    string `json:"uid"`
			Title  string `json:"title"`
			Panels []struct {
				Type    string `json:"type"`
				Title   string `json:"title"`
				Targets []struct {
					Expr string `json:"expr"`
				} `json:"targets"`
			} `json:"panels"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			r.addf("%s: %v", filepath.Base(f), err)
			continue
		}
		if d.UID == "" || uids[d.UID] {
			r.addf("%s: missing or duplicate uid %q", filepath.Base(f), d.UID)
		}
		uids[d.UID] = true
		for _, p := range d.Panels {
			if p.Type != "row" && len(p.Targets) == 0 {
				r.addf("%s: panel %q has no targets", filepath.Base(f), p.Title)
			}
			for _, t := range p.Targets {
				if err := Balanced(t.Expr); err != nil {
					r.addf("%s: panel %q: %v", filepath.Base(f), p.Title, err)
				}
				for _, m := range reSquelch.FindAllString(t.Expr, -1) {
					uses = append(uses, use{filepath.Base(f) + ":" + p.Title, m})
				}
			}
		}
	}
	for _, u := range uses {
		if !defined[u.name] {
			r.addf("%s reads %s, which no recording rule defines", u.where, u.name)
		}
	}

	// Plain YAML syntax for the remaining configs.
	for _, f := range []string{
		"prometheus/prometheus.yml", "alertmanager/alertmanager.yml", "alertmanager/alertmanager.prod.yml",
		"grafana/provisioning/datasources/prometheus.yml", "grafana/provisioning/dashboards/dashboards.yml",
	} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			r.addf("%s: %v", f, err)
			continue
		}
		var v map[string]any
		if err := yaml.Unmarshal(b, &v); err != nil {
			r.addf("%s: %v", f, err)
		}
	}
	sort.Strings(r.Problems)
	return r
}

// Alerts lists alert names (for tools that assert on them, e.g. the chaos suite).
func Alerts(root string) ([]string, error) {
	rules, err := LoadRules(filepath.Join(root, "prometheus", "rules"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, rf := range rules {
		for _, g := range rf.Groups {
			for _, rule := range g.Rules {
				if rule.Alert != "" {
					out = append(out, rule.Alert)
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}
