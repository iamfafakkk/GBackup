package scheduler

import (
	"sync"
	"time"

	"gobackup-web/internal/models"
)

// runStream buffers log lines of an active or recently finished run and wakes subscribers.
type runStream struct {
	mu    sync.Mutex
	lines []string
	subs  map[chan struct{}]struct{}
	done  bool
	final models.BackupRun
}

// RunLogSubscription tracks a subscriber's position in a run's live log stream.
type RunLogSubscription struct {
	stream *runStream
	Wake   chan struct{}
	index  int
}

func (s *Scheduler) newRunStream(runID string) {
	rs := &runStream{subs: make(map[chan struct{}]struct{})}
	s.streamMu.Lock()
	s.streams[runID] = rs
	s.streamMu.Unlock()
}

func (s *Scheduler) emitLog(runID, line string) {
	s.streamMu.Lock()
	rs := s.streams[runID]
	s.streamMu.Unlock()
	if rs == nil {
		return
	}
	rs.mu.Lock()
	rs.lines = append(rs.lines, line)
	subs := make([]chan struct{}, 0, len(rs.subs))
	for ch := range rs.subs {
		subs = append(subs, ch)
	}
	rs.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Scheduler) finishStream(runID string, run models.BackupRun) {
	s.streamMu.Lock()
	rs := s.streams[runID]
	s.streamMu.Unlock()
	if rs == nil {
		return
	}
	rs.mu.Lock()
	rs.done = true
	rs.final = run
	subs := make([]chan struct{}, 0, len(rs.subs))
	for ch := range rs.subs {
		subs = append(subs, ch)
	}
	rs.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	time.AfterFunc(10*time.Minute, func() {
		s.streamMu.Lock()
		if cur := s.streams[runID]; cur == rs {
			delete(s.streams, runID)
		}
		s.streamMu.Unlock()
	})
}

// SubscribeRun attaches to the live stream of a run. Returns false if the run is not streaming.
func (s *Scheduler) SubscribeRun(runID string) (*RunLogSubscription, bool) {
	s.streamMu.Lock()
	rs := s.streams[runID]
	s.streamMu.Unlock()
	if rs == nil {
		return nil, false
	}
	ch := make(chan struct{}, 1)
	rs.mu.Lock()
	rs.subs[ch] = struct{}{}
	rs.mu.Unlock()
	return &RunLogSubscription{stream: rs, Wake: ch}, true
}

// UnsubscribeRun detaches a subscriber from the run stream.
func (s *Scheduler) UnsubscribeRun(sub *RunLogSubscription) {
	if sub == nil || sub.stream == nil {
		return
	}
	sub.stream.mu.Lock()
	delete(sub.stream.subs, sub.Wake)
	sub.stream.mu.Unlock()
}

// Next returns log lines not yet delivered and, once the run has finished, its final state.
func (sub *RunLogSubscription) Next() ([]string, *models.BackupRun, bool) {
	sub.stream.mu.Lock()
	defer sub.stream.mu.Unlock()
	var lines []string
	if sub.index < len(sub.stream.lines) {
		lines = append(lines, sub.stream.lines[sub.index:]...)
		sub.index = len(sub.stream.lines)
	}
	if sub.stream.done {
		final := sub.stream.final
		return lines, &final, true
	}
	return lines, nil, false
}
