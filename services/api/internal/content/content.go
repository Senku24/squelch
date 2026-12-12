// Package content loads repository content into Postgres, idempotently: Learn ATC lessons
// (content/lessons/*.yaml -> lesson), stamp definitions (content/stamps.yaml -> stamp_def) and
// airline telephony (data/telephony.csv -> airline). cmd/contentload runs it as a job; the API
// runs it at startup when CONTENT_DIR is set.
package content

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.yaml.in/yaml/v3"
)

// Quiz is a multiple-choice question between lines.
type Quiz struct {
	Prompt      string   `yaml:"prompt" json:"prompt"`
	Choices     []string `yaml:"choices" json:"choices"`
	AnswerIndex int      `yaml:"answer_index" json:"answer_index"`
}

// Line is one radio line (speaker, role, voice, text) or one quiz.
type Line struct {
	Speaker string `yaml:"speaker" json:"speaker,omitempty"`
	Role    string `yaml:"role" json:"role,omitempty"`
	Voice   string `yaml:"voice" json:"voice,omitempty"`
	Text    string `yaml:"text" json:"text,omitempty"`
	Quiz    *Quiz  `yaml:"quiz" json:"quiz,omitempty"`
}

// Lesson is one content/lessons/*.yaml file.
type Lesson struct {
	ID      string `yaml:"id"`
	Edition string `yaml:"edition"`
	Track   string `yaml:"track"`
	Ordinal int    `yaml:"ordinal"`
	Title   string `yaml:"title"`
	Free    bool   `yaml:"free"`
	Airport string `yaml:"airport"`
	Lines   []Line `yaml:"lines"`
}

// Body is what lesson.content stores.
type Body struct {
	Airport string `json:"airport,omitempty"`
	Lines   []Line `json:"lines"`
}

// Stamp is one content/stamps.yaml entry.
type Stamp struct {
	ID    string `yaml:"id"`
	Title string `yaml:"title"`
	Rule  string `yaml:"rule"`
}

// Airline is one data/telephony.csv row.
type Airline struct{ Telephony, ICAO, IATA, Country string }

var (
	idRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,79}$`)
	stampRe = regexp.MustCompile(`^[a-z0-9_]+$`)
	icaoRe  = regexp.MustCompile(`^[A-Z]{3}$`)
	iataRe  = regexp.MustCompile(`^[A-Z0-9]{2}$`)
)

// Validate checks a lesson.
func (l Lesson) Validate() error {
	var errs []error
	if !idRe.MatchString(l.ID) {
		errs = append(errs, fmt.Errorf("id %q: lowercase letters, digits and dashes", l.ID))
	}
	switch l.Edition {
	case "US", "CA", "UK", "IN":
	default:
		errs = append(errs, fmt.Errorf("edition %q: US, CA, UK or IN", l.Edition))
	}
	if strings.TrimSpace(l.Track) == "" || strings.TrimSpace(l.Title) == "" {
		errs = append(errs, errors.New("track and title are required"))
	}
	if l.Ordinal < 1 {
		errs = append(errs, errors.New("ordinal must be >= 1"))
	}
	if len(l.Lines) == 0 {
		errs = append(errs, errors.New("lines are required"))
	}
	for i, ln := range l.Lines {
		switch {
		case ln.Quiz != nil:
			if ln.Text != "" || ln.Speaker != "" {
				errs = append(errs, fmt.Errorf("line %d: a quiz line has no speaker or text", i))
			}
			if ln.Quiz.Prompt == "" || len(ln.Quiz.Choices) < 2 || ln.Quiz.AnswerIndex < 0 || ln.Quiz.AnswerIndex >= len(ln.Quiz.Choices) {
				errs = append(errs, fmt.Errorf("line %d: quiz needs a prompt, 2+ choices and answer_index in range", i))
			}
		default:
			if ln.Role != "atc" && ln.Role != "pilot" {
				errs = append(errs, fmt.Errorf("line %d: role must be atc or pilot", i))
			}
			if strings.TrimSpace(ln.Speaker) == "" || strings.TrimSpace(ln.Text) == "" {
				errs = append(errs, fmt.Errorf("line %d: speaker and text are required", i))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("lesson %s: %w", l.ID, errors.Join(errs...))
	}
	return nil
}

// ReadLessons parses and validates dir/*.yaml (README files are skipped). The file name must
// be the lesson id.
func ReadLessons(dir string) ([]Lesson, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []Lesson
	seen := map[string]bool{}
	var errs []error
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var l Lesson
		dec := yaml.NewDecoder(strings.NewReader(string(b)))
		dec.KnownFields(true)
		if err := dec.Decode(&l); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(f), err))
			continue
		}
		if want := strings.TrimSuffix(filepath.Base(f), ".yaml"); l.ID != want {
			errs = append(errs, fmt.Errorf("%s: id %q must match the file name", filepath.Base(f), l.ID))
			continue
		}
		if err := l.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[l.ID] {
			errs = append(errs, fmt.Errorf("duplicate lesson id %s", l.ID))
		}
		seen[l.ID] = true
		out = append(out, l)
	}
	return out, errors.Join(errs...)
}

// ReadStamps parses content/stamps.yaml.
func ReadStamps(path string) ([]Stamp, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Stamp
	if err := yaml.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, s := range out {
		if !stampRe.MatchString(s.ID) || s.Title == "" || s.Rule == "" || seen[s.ID] {
			return nil, fmt.Errorf("%s: stamp %q needs a unique id, a title and a rule", path, s.ID)
		}
		seen[s.ID] = true
	}
	return out, nil
}

// ReadTelephony parses data/telephony.csv (header: telephony,icao,iata,country).
func ReadTelephony(r io.Reader) ([]Airline, error) {
	recs, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 || strings.Join(recs[0], ",") != "telephony,icao,iata,country" {
		return nil, errors.New("telephony.csv: header must be telephony,icao,iata,country")
	}
	var out []Airline
	for i, r := range recs[1:] {
		a := Airline{Telephony: strings.ToUpper(strings.TrimSpace(r[0])), ICAO: strings.ToUpper(strings.TrimSpace(r[1])),
			IATA: strings.ToUpper(strings.TrimSpace(r[2])), Country: strings.ToUpper(strings.TrimSpace(r[3]))}
		if a.Telephony == "" || !icaoRe.MatchString(a.ICAO) || (a.IATA != "" && !iataRe.MatchString(a.IATA)) {
			return nil, fmt.Errorf("telephony.csv line %d: bad row %v", i+2, r)
		}
		out = append(out, a)
	}
	return out, nil
}

// Set is everything one load writes.
type Set struct {
	Lessons  []Lesson
	Stamps   []Stamp
	Airlines []Airline
}

// Read loads contentDir (lessons/ and stamps.yaml) and the telephony CSV (empty path: skip).
func Read(contentDir, telephonyCSV string) (Set, error) {
	var s Set
	var err error
	if s.Lessons, err = ReadLessons(filepath.Join(contentDir, "lessons")); err != nil {
		return s, err
	}
	if s.Stamps, err = ReadStamps(filepath.Join(contentDir, "stamps.yaml")); err != nil {
		return s, err
	}
	if telephonyCSV != "" {
		f, err := os.Open(telephonyCSV)
		if err != nil {
			return s, err
		}
		defer f.Close()
		if s.Airlines, err = ReadTelephony(f); err != nil {
			return s, err
		}
	}
	return s, nil
}

// Result counts rows written (inserted or changed).
type Result struct{ Lessons, Stamps, Airlines int }

// Apply upserts the set in one transaction (serialised across replicas by an advisory lock).
// Rows that disappeared from the files are kept: progress and awards reference them.
func Apply(ctx context.Context, pool *pgxpool.Pool, s Set) (Result, error) {
	var res Result
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('squelch.contentload'))`); err != nil {
			return err
		}
		for _, l := range s.Lessons {
			body, err := json.Marshal(Body{Airport: l.Airport, Lines: l.Lines})
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO lesson (id, edition, track, ordinal, title, free, content) VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (id) DO UPDATE SET edition = EXCLUDED.edition, track = EXCLUDED.track, ordinal = EXCLUDED.ordinal,
				  title = EXCLUDED.title, free = EXCLUDED.free, content = EXCLUDED.content
				WHERE (lesson.edition, lesson.track, lesson.ordinal, lesson.title, lesson.free, lesson.content)
				  IS DISTINCT FROM (EXCLUDED.edition, EXCLUDED.track, EXCLUDED.ordinal, EXCLUDED.title, EXCLUDED.free, EXCLUDED.content)`,
				l.ID, l.Edition, l.Track, l.Ordinal, l.Title, l.Free, body)
			if err != nil {
				return fmt.Errorf("lesson %s: %w", l.ID, err)
			}
			res.Lessons += int(tag.RowsAffected())
		}
		for i, st := range s.Stamps {
			tag, err := tx.Exec(ctx, `
				INSERT INTO stamp_def (id, title, description, ordinal) VALUES ($1, $2, $3, $4)
				ON CONFLICT (id) DO UPDATE SET title = EXCLUDED.title, description = EXCLUDED.description, ordinal = EXCLUDED.ordinal
				WHERE (stamp_def.title, stamp_def.description, stamp_def.ordinal) IS DISTINCT FROM (EXCLUDED.title, EXCLUDED.description, EXCLUDED.ordinal)`,
				st.ID, st.Title, capitalize(st.Rule), i+1)
			if err != nil {
				return fmt.Errorf("stamp %s: %w", st.ID, err)
			}
			res.Stamps += int(tag.RowsAffected())
		}
		for _, a := range s.Airlines {
			var iata *string
			if a.IATA != "" {
				iata = &a.IATA
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO airline (icao, iata, telephony, country) VALUES ($1, $2, $3, $4)
				ON CONFLICT (icao) DO UPDATE SET iata = EXCLUDED.iata, telephony = EXCLUDED.telephony, country = EXCLUDED.country
				WHERE (airline.iata, airline.telephony, airline.country) IS DISTINCT FROM (EXCLUDED.iata, EXCLUDED.telephony, EXCLUDED.country)`,
				a.ICAO, iata, a.Telephony, a.Country)
			if err != nil {
				return fmt.Errorf("airline %s: %w", a.ICAO, err)
			}
			res.Airlines += int(tag.RowsAffected())
		}
		return nil
	})
	return res, err
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}
