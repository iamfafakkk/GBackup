package scheduler

import (
	"testing"

	"gobackup-web/internal/models"
)

func TestRunStreamReplayAndDone(t *testing.T) {
	s := &Scheduler{streams: make(map[string]*runStream)}
	runID := "run1"
	s.newRunStream(runID)

	sub, ok := s.SubscribeRun(runID)
	if !ok {
		t.Fatal("expected live stream")
	}
	defer s.UnsubscribeRun(sub)

	s.emitLog(runID, "line 1")
	select {
	case <-sub.Wake:
	default:
		t.Fatal("expected wake notification after emitLog")
	}

	lines, final, done := sub.Next()
	if done || final != nil {
		t.Fatal("run should not be done yet")
	}
	if len(lines) != 1 || lines[0] != "line 1" {
		t.Fatalf("unexpected lines: %v", lines)
	}
	if lines, _, _ := sub.Next(); len(lines) != 0 {
		t.Fatalf("expected no duplicate lines, got %v", lines)
	}

	// Late subscriber gets full replay.
	sub2, ok := s.SubscribeRun(runID)
	if !ok {
		t.Fatal("expected live stream for second subscriber")
	}
	defer s.UnsubscribeRun(sub2)

	s.emitLog(runID, "line 2")
	finalRun := models.BackupRun{ID: runID, Status: "success", Log: "line 1\nline 2"}
	s.finishStream(runID, finalRun)

	lines, final, done = sub2.Next()
	if !done || final == nil || final.Status != "success" {
		t.Fatalf("expected done with final run, got done=%v final=%v", done, final)
	}
	if len(lines) != 2 || lines[0] != "line 1" || lines[1] != "line 2" {
		t.Fatalf("unexpected replay lines: %v", lines)
	}

	if _, ok := s.SubscribeRun("missing"); ok {
		t.Fatal("expected no live stream for unknown run")
	}
}
