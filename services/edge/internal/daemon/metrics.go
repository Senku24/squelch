package daemon

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// collector exports a Snapshot on every scrape, so all numbers come from one consistent read.
type collector struct{ d *Daemon }

var (
	labelsFeed = []string{"feed"}
	descs      = map[string]*prometheus.Desc{}
)

func desc(name, help string, labels ...string) *prometheus.Desc {
	d := prometheus.NewDesc(name, help, labels, nil)
	descs[name] = d
	return d
}

var (
	mDuty      = desc("feed_squelch_duty_ratio", "Fraction of the current health interval with the carrier open.", labelsFeed...)
	mSNR       = desc("feed_snr_db", "Carrier power over the noise floor.", labelsFeed...)
	mFloor     = desc("feed_noise_floor_dbfs", "Adaptive noise floor.", labelsFeed...)
	mOffset    = desc("feed_squelch_offset_db", "dB added to the squelch thresholds after forced re-squelches.", labelsFeed...)
	mStuck     = desc("feed_stuck_squelch", "1 while a forced re-squelch threshold is applied.", labelsFeed...)
	mAge       = desc("feed_last_frame_age_seconds", "Seconds since the input delivered PCM.", labelsFeed...)
	mIn        = desc("squelch_edge_input_frames_total", "20 ms PCM frames read from the input.", labelsFeed...)
	mEnc       = desc("squelch_edge_frames_encoded_total", "Opus frames encoded (carrier open).", labelsFeed...)
	mSent      = desc("squelch_edge_frames_sent_total", "Opus frames sent live.", labelsFeed...)
	mPend      = desc("squelch_edge_frames_pending_total", "Frames that became backfill (offline, dropped or unacknowledged).", labelsFeed...)
	mBFFrames  = desc("squelch_edge_backfill_frames_total", "Frames uploaded as backfill.", labelsFeed...)
	mRanges    = desc("squelch_edge_pending_ranges", "Unsettled backfill ranges.", labelsFeed...)
	mCarriers  = desc("squelch_edge_carriers_total", "Carriers closed.", labelsFeed...)
	mForced    = desc("squelch_edge_forced_resquelch_total", "Forced re-squelches (stuck carrier or command).", labelsFeed...)
	mRestarts  = desc("squelch_edge_input_restarts_total", "Input process/stream restarts.", labelsFeed...)
	mRingBytes = desc("squelch_edge_ring_bytes", "Ring buffer size on disk.", labelsFeed...)
	mRingErr   = desc("squelch_edge_ring_errors_total", "Failed ring buffer writes.", labelsFeed...)
	mConnected = desc("squelch_edge_connected", "1 while a session with ingest is up.")
	mSessions  = desc("squelch_edge_sessions_total", "Sessions established with ingest.")
	mDialFail  = desc("squelch_edge_dial_failures_total", "Failed connection attempts.")
	mOverflow  = desc("squelch_edge_queue_overflows_total", "Sessions dropped because the send queue filled.")
	mBFUploads = desc("squelch_edge_backfill_uploads_total", "Backfill requests served.", "result")
	mBFBytes   = desc("squelch_edge_backfill_bytes_total", "Backfill bytes uploaded.")
	mADSB      = desc("squelch_edge_adsb_messages_total", "ADS-B messages sent.")
	mClock     = desc("squelch_edge_clock_offset_ms", "Receiver clock offset (positive = ahead).")
	mHealthy   = desc("squelch_edge_healthy", "1 while every feed pipeline is alive.")
	mInfo      = desc("squelch_edge_build_info", "Build information.", "version")
)

func (c collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range descs {
		ch <- d
	}
}

func (c collector) Collect(ch chan<- prometheus.Metric) {
	s := c.d.Snapshot()
	g := func(d *prometheus.Desc, v float64, l ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, l...)
	}
	n := func(d *prometheus.Desc, v float64, l ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, v, l...)
	}
	b := func(v bool) float64 {
		if v {
			return 1
		}
		return 0
	}
	for _, f := range s.Feeds {
		g(mDuty, f.Squelch.Duty, f.ID)
		g(mSNR, f.Squelch.SNRDB, f.ID)
		g(mFloor, f.Squelch.NoiseFloorDBFS, f.ID)
		g(mOffset, f.Squelch.OffsetDB, f.ID)
		g(mStuck, b(f.Squelch.Stuck), f.ID)
		g(mAge, f.LastFrameAgeS, f.ID)
		n(mIn, float64(f.FramesIn), f.ID)
		n(mEnc, float64(f.FramesEncoded), f.ID)
		n(mSent, float64(f.Uplink.FramesSent), f.ID)
		n(mPend, float64(f.Uplink.FramesPending), f.ID)
		n(mBFFrames, float64(f.Uplink.BackfillFrames), f.ID)
		g(mRanges, float64(f.Uplink.PendingRanges), f.ID)
		n(mCarriers, float64(f.CarrierCount), f.ID)
		n(mForced, float64(f.Squelch.ForcedResquelch), f.ID)
		n(mRestarts, float64(f.InputRestarts), f.ID)
		g(mRingBytes, float64(f.RingBytes), f.ID)
		n(mRingErr, float64(f.RingErrors), f.ID)
	}
	u := s.Uplink
	var ok uint64
	for _, f := range u.Feeds {
		ok += f.BackfillUploads
	}
	g(mConnected, b(u.Connected))
	n(mSessions, float64(u.Sessions))
	n(mDialFail, float64(u.DialFailures))
	n(mOverflow, float64(u.QueueOverflows))
	n(mBFUploads, float64(ok), "ok")
	n(mBFUploads, float64(u.BackfillEmpty), "empty")
	n(mBFUploads, float64(u.BackfillFailed), "failed")
	n(mBFBytes, float64(u.BackfillBytes))
	n(mADSB, float64(u.ADSBMessages))
	g(mClock, float64(c.d.up.ClockOffsetMs()))
	g(mHealthy, b(s.Healthy))
	g(mInfo, 1, s.Version)
}

func metricsHandler(d *Daemon) http.Handler {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collector{d}, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
}
