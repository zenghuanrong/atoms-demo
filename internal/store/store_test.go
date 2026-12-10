package store

import (
	"strings"
	"testing"
	"time"
)

func TestDaysLeft(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name       string
		deletedAgo time.Duration
		want       int
	}{
		{"刚删除", 0, 3},
		{"24 小时前删除", 24 * time.Hour, 2},
		{"70 小时前删除，剩 2 小时", 70 * time.Hour, 1},
		{"刚好 72 小时", 72 * time.Hour, 0},
		{"超过 72 小时", 100 * time.Hour, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := daysLeft(now.Add(-c.deletedAgo), now)
			if got != c.want {
				t.Fatalf("daysLeft = %d, want %d", got, c.want)
			}
		})
	}
}

func TestPurgeOrder(t *testing.T) {
	// 固定顺序：tool_calls → checkpoints → records → messages → runs → versions → projects。
	if len(purgeOrder) != 7 {
		t.Fatalf("purgeOrder 条数 = %d, want 7", len(purgeOrder))
	}
	first := purgeOrder[0]
	if !strings.Contains(first, "tool_calls") {
		t.Fatalf("第一条必须是 tool_calls，got %s", first)
	}
	checkpoints := purgeOrder[1]
	if !strings.Contains(checkpoints, "checkpoints") || !strings.Contains(checkpoints, "runs") {
		t.Fatalf("checkpoints 必须按 runs.id 关联，got %s", checkpoints)
	}
	// checkpoints 删除必须在 runs 删除之前。
	runsIdx := -1
	for i, q := range purgeOrder {
		if strings.Contains(q, "DELETE FROM runs") {
			runsIdx = i
		}
	}
	if runsIdx < 0 {
		t.Fatal("缺少 runs 删除语句")
	}
	if 1 >= runsIdx {
		t.Fatal("checkpoints 必须在 runs 删除之前执行")
	}
	last := purgeOrder[len(purgeOrder)-1]
	if !strings.Contains(last, "projects") {
		t.Fatalf("最后一条必须是 projects，got %s", last)
	}
}
