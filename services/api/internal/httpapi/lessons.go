package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/content"
	"github.com/squelch/squelch/services/api/internal/market"
	"github.com/squelch/squelch/services/api/internal/objstore"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const upgradeLessons = "Premium unlocks every Learn ATC lesson."

func toLessonSummary(l store.LessonRow) contracts.LessonSummary {
	return contracts.LessonSummary{Id: ptr(l.ID), Title: ptr(l.Title), Track: ptr(l.Track), Ordinal: ptr(l.Ordinal),
		Free: ptr(l.Free), ProgressStep: ptr(l.ProgressStep), Steps: ptr(l.Steps)}
}

// GetLessons lists the lessons of an edition (default: the caller's edition) with progress.
// free marks lessons a free user may open (content-marked free, or the first 2 of a track).
func (s *Server) GetLessons(w http.ResponseWriter, r *http.Request, params contracts.GetLessonsParams) {
	c := auth.FromContext(r.Context())
	edition := c.Edition
	if params.Edition != nil {
		m, ok := market.Normalize(string(*params.Edition))
		if !ok {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "edition must be US, CA, UK or IN")
			return
		}
		edition = m
	}
	if _, ok := market.Normalize(edition); !ok {
		edition = market.US
	}
	rows, err := s.d.Store.Lessons(r.Context(), c.UserID(), edition)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.LessonSummary, 0, len(rows))
	for _, l := range rows {
		out = append(out, toLessonSummary(l))
	}
	writeJSON(w, http.StatusOK, map[string]any{"lessons": out})
}

// lessonOpen loads a lesson the caller may open: 404 when unknown, 402 upgrade_required for a
// premium lesson and a free tier (re-read from the database).
func (s *Server) lessonOpen(w http.ResponseWriter, r *http.Request, id string) (store.LessonRow, bool) {
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	if len(id) > 80 {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such lesson")
		return store.LessonRow{}, false
	}
	l, err := s.d.Store.Lesson(ctx, userID, id)
	if errors.Is(err, store.ErrNotFound) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such lesson")
		return l, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return l, false
	}
	if !l.Free {
		tier, err := s.d.Store.TierFor(ctx, userID)
		if err != nil {
			s.internalError(w, r, err)
			return l, false
		}
		if !tier.Premium {
			problem.New(http.StatusPaymentRequired, problem.UpgradeRequired, "this lesson is part of premium").WithUpgrade(upgradeLessons).Write(w)
			return l, false
		}
	}
	return l, true
}

type lessonLine = struct {
	AudioUrl *string `json:"audio_url,omitempty"`
	Quiz     *struct {
		AnswerIndex *int      `json:"answer_index,omitempty"`
		Choices     *[]string `json:"choices,omitempty"`
		Prompt      *string   `json:"prompt,omitempty"`
	} `json:"quiz"`
	Role    *contracts.LessonLinesRole `json:"role,omitempty"`
	Speaker *string                    `json:"speaker,omitempty"`
	Text    *string                    `json:"text,omitempty"`
}

// GetLessonsLessonId returns a lesson's lines with signed TTS audio URLs from the lesson
// build manifest ({LESSON_AUDIO_PREFIX}{id}/manifest.json). Lines without built audio have no
// audio_url (the app falls back to on-device speech).
func (s *Server) GetLessonsLessonId(w http.ResponseWriter, r *http.Request, lessonID string) {
	l, ok := s.lessonOpen(w, r, lessonID)
	if !ok {
		return
	}
	var body content.Body
	if err := json.Unmarshal(l.Content, &body); err != nil {
		s.internalError(w, r, err)
		return
	}
	audio := s.lessonAudio(r.Context(), l.ID)
	lines := make([]lessonLine, 0, len(body.Lines))
	for i, ln := range body.Lines {
		var out lessonLine
		if ln.Quiz != nil {
			q := ln.Quiz
			out.Quiz = &struct {
				AnswerIndex *int      `json:"answer_index,omitempty"`
				Choices     *[]string `json:"choices,omitempty"`
				Prompt      *string   `json:"prompt,omitempty"`
			}{AnswerIndex: ptr(q.AnswerIndex), Choices: ptr(q.Choices), Prompt: ptr(q.Prompt)}
		} else {
			out.Speaker, out.Text, out.Role = ptr(ln.Speaker), ptr(ln.Text), ptr(contracts.LessonLinesRole(ln.Role))
			if key, ok := audio[i]; ok {
				if u := s.presign(r.Context(), "s3://"+s.d.S3Bucket+"/"+key, s.d.Lessons.URLTTL); u != "" {
					out.AudioUrl = &u
				}
			}
		}
		lines = append(lines, out)
	}
	sum := toLessonSummary(l)
	writeJSON(w, http.StatusOK, contracts.Lesson{Id: sum.Id, Title: sum.Title, Track: sum.Track, Ordinal: sum.Ordinal, Free: sum.Free,
		ProgressStep: sum.ProgressStep, Steps: sum.Steps, Lines: &lines})
}

// LessonManifest is written by the lesson TTS build (make lessons) next to the audio:
// {"lesson_id": "...", "lines": [{"index": 0, "key": "lessons/<id>/000.m4a"}]}; index is the
// position in the lesson's lines (quizzes included, they have no audio).
type LessonManifest struct {
	LessonID string `json:"lesson_id"`
	Lines    []struct {
		Index int    `json:"index"`
		Key   string `json:"key"`
	} `json:"lines"`
}

type cachedManifest struct {
	keys map[int]string
	at   time.Time
}

// lessonAudio returns line index -> object key, cached for LessonConfig.ManifestTTL (a missing
// manifest is cached too). Keys outside the lesson's prefix are ignored.
func (s *Server) lessonAudio(ctx context.Context, lessonID string) map[int]string {
	x := s.x
	x.manifestsMu.Lock()
	if m, ok := x.manifests[lessonID]; ok && time.Since(m.at) < s.d.Lessons.ManifestTTL {
		x.manifestsMu.Unlock()
		return m.keys
	}
	x.manifestsMu.Unlock()
	keys := map[int]string{}
	if s.d.Objects != nil {
		prefix := s.d.Lessons.AudioPrefix + lessonID + "/"
		rc, err := s.d.Objects.Get(ctx, prefix+"manifest.json")
		switch {
		case errors.Is(err, objstore.ErrNotFound):
		case err != nil:
			s.d.Log.Warn("lesson manifest unavailable", "component", "lessons", "lesson", lessonID, "err", err)
			return keys // not cached: retry next request
		default:
			var m LessonManifest
			err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&m)
			_ = rc.Close()
			if err != nil || m.LessonID != lessonID {
				s.d.Log.Warn("lesson manifest invalid", "component", "lessons", "lesson", lessonID, "err", err)
				break
			}
			for _, ln := range m.Lines {
				if strings.HasPrefix(ln.Key, prefix) && !strings.Contains(ln.Key, "..") {
					keys[ln.Index] = ln.Key
				}
			}
		}
	}
	x.manifestsMu.Lock()
	x.manifests[lessonID] = cachedManifest{keys: keys, at: time.Now()}
	x.manifestsMu.Unlock()
	return keys
}

// PutLessonsLessonIdProgress saves the furthest step reached and completion. Completing a
// lesson can award the Readback pro stamp (5 lessons completed; the app only lets a lesson be
// completed once each quiz is answered correctly).
func (s *Server) PutLessonsLessonIdProgress(w http.ResponseWriter, r *http.Request, lessonID string) {
	var body contracts.PutLessonsLessonIdProgressJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be JSON")
		return
	}
	l, ok := s.lessonOpen(w, r, lessonID)
	if !ok {
		return
	}
	step := l.ProgressStep
	if body.Step != nil {
		step = *body.Step
	}
	completed := body.Completed != nil && *body.Completed
	if step < 0 || step > l.Steps {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "step must be between 0 and the lesson's steps")
		return
	}
	if completed {
		step = l.Steps
	}
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	newly, err := s.d.Store.SaveProgress(ctx, userID, l.ID, step, completed)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if newly {
		s.awardStamps(ctx, userID, nil, auth.FromContext(ctx).Market)
	}
	w.WriteHeader(http.StatusNoContent)
}
