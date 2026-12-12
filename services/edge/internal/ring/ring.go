// Package ring is the edge's on-disk ring buffer of Opus frames (contracts/edge-protocol.md
// "Ring buffer"): 72 h per feed by default, indexed by time, serving backfill ranges.
//
// Layout: <dir>/<feed_id>/<first_start_ms>.seg. A segment holds records
//
//	seq u32 | start_ms i64 | len u16 | crc32c(payload) u32 | payload
//
// (little-endian, 18-byte header). Segments rotate every SegmentMs of audio time or SegmentBytes.
// The in-memory index keeps each segment's time and seq bounds; it is rebuilt at start-up, when
// a torn record at the tail of the newest segment (power loss) is truncated away.
package ring

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
)

// Frame is a stored frame.
type Frame = backfill.Frame

const (
	headerSize  = 18
	maxPayload  = 1 << 16 // u16 length
	frameMs     = backfill.FrameMs
	segSuffix   = ".seg"
	defaultSegs = 10 * 60 * 1000 // 10 minutes
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Options configures a ring.
type Options struct {
	Dir          string
	Retention    time.Duration // default 72 h
	MaxBytes     int64         // total across feeds; default 4 GiB
	SegmentMs    int64         // default 10 min of audio time
	SegmentBytes int64         // default 16 MiB
}

type segment struct {
	path              string
	firstMs, lastMs   int64 // start times of first and last record
	firstSeq, lastSeq uint32
	frames            int
	size              int64
}

type feedRing struct {
	dir  string
	segs []*segment // oldest first; the last one is open for writing when f != nil
	f    *os.File
	w    *bufio.Writer
}

func (fr *feedRing) last() *segment {
	if len(fr.segs) == 0 {
		return nil
	}
	return fr.segs[len(fr.segs)-1]
}

// Ring stores frames for several feeds. Safe for concurrent use.
type Ring struct {
	mu    sync.Mutex
	opt   Options
	feeds map[string]*feedRing
	total int64
}

var feedRe = regexp.MustCompile(`^[0-9A-Za-z._-]+$`)

// Open opens or creates the ring in opt.Dir and rebuilds its index.
func Open(opt Options) (*Ring, error) {
	if opt.Retention == 0 {
		opt.Retention = 72 * time.Hour
	}
	if opt.MaxBytes == 0 {
		opt.MaxBytes = 4 << 30
	}
	if opt.SegmentMs == 0 {
		opt.SegmentMs = defaultSegs
	}
	if opt.SegmentBytes == 0 {
		opt.SegmentBytes = 16 << 20
	}
	if err := os.MkdirAll(opt.Dir, 0o750); err != nil {
		return nil, err
	}
	r := &Ring{opt: opt, feeds: map[string]*feedRing{}}
	entries, err := os.ReadDir(opt.Dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !feedRe.MatchString(e.Name()) {
			continue
		}
		fr, err := r.load(filepath.Join(opt.Dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("ring: feed %s: %w", e.Name(), err)
		}
		r.feeds[e.Name()] = fr
	}
	return r, nil
}

func (r *Ring) load(dir string) (*feedRing, error) {
	fr := &feedRing{dir: dir}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), segSuffix) {
			names = append(names, e.Name())
		} else if strings.HasSuffix(e.Name(), ".tmp") {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(names) // zero-padded start times sort chronologically
	for i, n := range names {
		seg, err := scan(filepath.Join(dir, n), i == len(names)-1)
		if err != nil {
			return nil, err
		}
		if seg.frames == 0 {
			_ = os.Remove(seg.path)
			continue
		}
		fr.segs = append(fr.segs, seg)
		r.total += seg.size
	}
	return fr, nil
}

// scan indexes a segment. For the newest segment it verifies checksums and truncates a torn
// tail; older segments were closed cleanly and only their headers are read.
func scan(path string, newest bool) (*segment, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	seg := &segment{path: path}
	br := bufio.NewReader(f)
	var off int64
	hdr := make([]byte, headerSize)
	payload := make([]byte, maxPayload)
	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			if !errors.Is(err, io.EOF) && newest {
				return seg, truncate(f, seg, off)
			}
			break
		}
		seq := binary.LittleEndian.Uint32(hdr[0:])
		start := int64(binary.LittleEndian.Uint64(hdr[4:]))
		n := int(binary.LittleEndian.Uint16(hdr[12:]))
		sum := binary.LittleEndian.Uint32(hdr[14:])
		if newest {
			if _, err := io.ReadFull(br, payload[:n]); err != nil || crc32.Checksum(payload[:n], castagnoli) != sum || n == 0 {
				return seg, truncate(f, seg, off)
			}
		} else if _, err := br.Discard(n); err != nil {
			return nil, fmt.Errorf("ring: %s: short record at %d", path, off)
		}
		if seg.frames == 0 {
			seg.firstMs, seg.firstSeq = start, seq
		}
		seg.lastMs, seg.lastSeq = start, seq
		seg.frames++
		off += int64(headerSize + n)
	}
	seg.size = off
	return seg, nil
}

func truncate(f *os.File, seg *segment, off int64) error {
	seg.size = off
	return f.Truncate(off)
}

func (r *Ring) feed(id string) (*feedRing, error) {
	if !feedRe.MatchString(id) {
		return nil, fmt.Errorf("ring: bad feed id %q", id)
	}
	fr := r.feeds[id]
	if fr == nil {
		fr = &feedRing{dir: filepath.Join(r.opt.Dir, id)}
		if err := os.MkdirAll(fr.dir, 0o750); err != nil {
			return nil, err
		}
		r.feeds[id] = fr
	}
	return fr, nil
}

// Append stores a frame. Start times must increase per feed.
func (r *Ring) Append(feedID string, fr Frame) error {
	if len(fr.Opus) == 0 || len(fr.Opus) >= maxPayload {
		return fmt.Errorf("ring: payload size %d", len(fr.Opus))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, err := r.feed(feedID)
	if err != nil {
		return err
	}
	cur := f.last()
	if cur != nil && fr.StartMs <= cur.lastMs {
		return fmt.Errorf("ring: %s: frame at %d is not after %d", feedID, fr.StartMs, cur.lastMs)
	}
	if f.w == nil || fr.StartMs-cur.firstMs >= r.opt.SegmentMs || cur.size >= r.opt.SegmentBytes {
		if err := r.rotate(f, fr.StartMs); err != nil {
			return err
		}
		cur = f.last()
	}
	hdr := make([]byte, headerSize)
	binary.LittleEndian.PutUint32(hdr[0:], fr.Seq)
	binary.LittleEndian.PutUint64(hdr[4:], uint64(fr.StartMs))
	binary.LittleEndian.PutUint16(hdr[12:], uint16(len(fr.Opus)))
	binary.LittleEndian.PutUint32(hdr[14:], crc32.Checksum(fr.Opus, castagnoli))
	if _, err := f.w.Write(hdr); err != nil {
		return err
	}
	if _, err := f.w.Write(fr.Opus); err != nil {
		return err
	}
	if cur.frames == 0 {
		cur.firstMs, cur.firstSeq = fr.StartMs, fr.Seq
	}
	cur.lastMs, cur.lastSeq = fr.StartMs, fr.Seq
	cur.frames++
	n := int64(headerSize + len(fr.Opus))
	cur.size += n
	r.total += n
	return nil
}

// rotate closes the open segment (fsync) and opens a new one starting at startMs.
func (r *Ring) rotate(f *feedRing, startMs int64) error {
	if err := closeWriter(f); err != nil {
		return err
	}
	path := filepath.Join(f.dir, fmt.Sprintf("%013d%s", startMs, segSuffix))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	f.f, f.w = file, bufio.NewWriterSize(file, 64<<10)
	f.segs = append(f.segs, &segment{path: path, firstMs: startMs})
	return nil
}

func closeWriter(f *feedRing) error {
	if f.w == nil {
		return nil
	}
	err := errors.Join(f.w.Flush(), f.f.Sync(), f.f.Close())
	f.f, f.w = nil, nil
	return err
}

// Flush writes buffered records to the OS (call about once a second).
func (r *Ring) Flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for _, f := range r.feeds {
		if f.w != nil {
			errs = append(errs, f.w.Flush())
		}
	}
	return errors.Join(errs...)
}

// Range returns the frames of a feed whose start time is in [fromMs, toMs).
func (r *Ring) Range(feedID string, fromMs, toMs int64) ([]Frame, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.feeds[feedID]
	if f == nil {
		return nil, nil
	}
	if f.w != nil {
		if err := f.w.Flush(); err != nil {
			return nil, err
		}
	}
	var out []Frame
	for _, s := range f.segs {
		if s.frames == 0 || s.lastMs < fromMs || s.firstMs >= toMs {
			continue
		}
		frames, err := readSegment(s.path, s.size, fromMs, toMs)
		if err != nil {
			return nil, err
		}
		out = append(out, frames...)
	}
	return out, nil
}

func readSegment(path string, size, fromMs, toMs int64) ([]Frame, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	br := bufio.NewReader(io.LimitReader(file, size))
	hdr := make([]byte, headerSize)
	var out []Frame
	for {
		if _, err := io.ReadFull(br, hdr); err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, fmt.Errorf("ring: %s: %w", path, err)
		}
		start := int64(binary.LittleEndian.Uint64(hdr[4:]))
		n := int(binary.LittleEndian.Uint16(hdr[12:]))
		if start < fromMs || start >= toMs {
			if _, err := br.Discard(n); err != nil {
				return nil, err
			}
			continue
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(br, p); err != nil {
			return nil, fmt.Errorf("ring: %s: %w", path, err)
		}
		if crc32.Checksum(p, castagnoli) != binary.LittleEndian.Uint32(hdr[14:]) {
			return nil, fmt.Errorf("ring: %s: checksum mismatch at %d", path, start)
		}
		out = append(out, Frame{Seq: binary.LittleEndian.Uint32(hdr[0:]), StartMs: start, Opus: p})
	}
}

// Last returns the newest stored frame's seq and start time.
func (r *Ring) Last(feedID string) (seq uint32, startMs int64, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.feeds[feedID]
	if f == nil {
		return 0, 0, false
	}
	for i := len(f.segs) - 1; i >= 0; i-- {
		if s := f.segs[i]; s.frames > 0 {
			return s.lastSeq, s.lastMs, true
		}
	}
	return 0, 0, false
}

// Oldest returns the start time of the oldest stored frame of a feed.
func (r *Ring) Oldest(feedID string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f := r.feeds[feedID]
	if f == nil {
		return 0, false
	}
	for _, s := range f.segs {
		if s.frames > 0 {
			return s.firstMs, true
		}
	}
	return 0, false
}

// Prune deletes segments older than the retention (relative to nowMs) and then the oldest
// segments until the total size fits MaxBytes. The segment being written is never deleted.
func (r *Ring) Prune(nowMs int64) (removed int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := nowMs - r.opt.Retention.Milliseconds()
	var errs []error
	drop := func(f *feedRing, i int) {
		s := f.segs[i]
		if e := os.Remove(s.path); e != nil && !os.IsNotExist(e) {
			errs = append(errs, e)
		}
		r.total -= s.size
		f.segs = append(f.segs[:i], f.segs[i+1:]...)
		removed++
	}
	for _, f := range r.feeds {
		for len(f.segs) > 0 && f.segs[0].lastMs+frameMs <= cutoff && !(f.w != nil && len(f.segs) == 1) {
			drop(f, 0)
		}
	}
	for r.total > r.opt.MaxBytes {
		var oldest *feedRing
		for _, f := range r.feeds {
			deletable := len(f.segs)
			if f.w != nil {
				deletable--
			}
			if deletable > 0 && (oldest == nil || f.segs[0].firstMs < oldest.segs[0].firstMs) {
				oldest = f
			}
		}
		if oldest == nil {
			break
		}
		drop(oldest, 0)
	}
	return removed, errors.Join(errs...)
}

// Bytes is the stored size of a feed ("" = all feeds).
func (r *Ring) Bytes(feedID string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if feedID == "" {
		return r.total
	}
	var n int64
	if f := r.feeds[feedID]; f != nil {
		for _, s := range f.segs {
			n += s.size
		}
	}
	return n
}

// Close flushes, syncs and closes all segments.
func (r *Ring) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for _, f := range r.feeds {
		errs = append(errs, closeWriter(f))
	}
	return errors.Join(errs...)
}
