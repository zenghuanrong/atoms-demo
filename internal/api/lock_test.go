package api

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 排队等待默认 4 分钟，测试里压到毫秒级，否则单条用例就要跑四分钟。
func shortQueue(t *testing.T) {
	old := queueWait
	queueWait = 30 * time.Millisecond
	t.Cleanup(func() { queueWait = old })
}

func newTestServer(limit int) *Server {
	return &Server{projects: map[string]bool{}, sem: make(chan struct{}, limit)}
}

func TestBeginAllowsDifferentProjects(t *testing.T) {
	s := newTestServer(2)
	if err := s.begin(context.Background(), "p1"); err != nil {
		t.Fatalf("p1 should start: %v", err)
	}
	if err := s.begin(context.Background(), "p2"); err != nil {
		t.Fatalf("p2 should start in parallel: %v", err)
	}
	s.end("p1")
	s.end("p2")
}

func TestBeginRejectsSameProject(t *testing.T) {
	s := newTestServer(2)
	if err := s.begin(context.Background(), "p1"); err != nil {
		t.Fatalf("p1 should start: %v", err)
	}
	err := s.begin(context.Background(), "p1")
	if !errors.Is(err, errProjectBusy) {
		t.Fatalf("want errProjectBusy, got %v", err)
	}
	s.end("p1")
	if err := s.begin(context.Background(), "p1"); err != nil {
		t.Fatalf("p1 should start again after end: %v", err)
	}
	s.end("p1")
}

func TestBeginRejectsWhenGlobalFull(t *testing.T) {
	shortQueue(t)
	s := newTestServer(2)
	if err := s.begin(context.Background(), "p1"); err != nil {
		t.Fatal(err)
	}
	if err := s.begin(context.Background(), "p2"); err != nil {
		t.Fatal(err)
	}
	if err := s.begin(context.Background(), "p3"); !errors.Is(err, errServerBusy) {
		t.Fatalf("want errServerBusy, got %v", err)
	}
	// 项目忙被拒时不能泄漏信号量：此时结束 p1 后 p3 应该能进。
	s.end("p1")
	if err := s.begin(context.Background(), "p3"); err != nil {
		t.Fatalf("p3 should start after slot freed: %v", err)
	}
	s.end("p2")
	s.end("p3")
}

func TestProjectBusyDoesNotLeakSlot(t *testing.T) {
	s := newTestServer(1)
	if err := s.begin(context.Background(), "p1"); err != nil {
		t.Fatal(err)
	}
	// 同项目重入：先抢信号量再判重，必须把信号量还回去。
	if err := s.begin(context.Background(), "p1"); !errors.Is(err, errProjectBusy) {
		t.Fatalf("want errProjectBusy, got %v", err)
	}
	s.end("p1")
	if err := s.begin(context.Background(), "p2"); err != nil {
		t.Fatalf("slot leaked, p2 cannot start: %v", err)
	}
	s.end("p2")
}
