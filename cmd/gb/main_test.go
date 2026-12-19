package main

import (
	"testing"

	"gemini-bridge/internal/bridge"
)

func TestParseJobListRequestFilters(t *testing.T) {
	o := globalOpts{}
	req, err := parseJobListRequest([]string{
		"--cwd", `C:\work\a`,
		"--tool", "gh",
		"--status", bridge.StatusCompleted,
		"--since", "30m",
		"--limit", "5",
		"--json",
	}, &o)
	if err != nil {
		t.Fatalf("parse list: %v", err)
	}
	if req.Action != "job.list" || req.Limit != 5 || req.Cwd != `C:\work\a` || req.Tool != "gh" ||
		req.Status != bridge.StatusCompleted || req.Since != "30m" || !o.jsonOut {
		t.Fatalf("unexpected request: %+v json=%v", req, o.jsonOut)
	}
	// Defaults: limit 50, no filters.
	o2 := globalOpts{}
	req, err = parseJobListRequest(nil, &o2)
	if err != nil || req.Limit != 50 || req.Cwd != "" || req.Tool != "" || req.Status != "" || req.Since != "" {
		t.Fatalf("default list request: err=%v req=%+v", err, req)
	}
	// Rejections.
	for name, args := range map[string][]string{
		"bad status":  {"--status", "bogus"},
		"bad since":   {"--since", "notatime"},
		"limit low":   {"--limit", "0"},
		"limit high":  {"--limit", "201"},
		"positional":  {"extra"},
		"unknown arg": {"--nope", "1"},
	} {
		if _, err := parseJobListRequest(args, &globalOpts{}); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestParseJobStatusAndWaitRequestTailOffset(t *testing.T) {
	o := globalOpts{}
	req, err := parseJobStatusRequest("job.status", []string{"--tail", "128", "0123456789abcdef0123456789abcdef"}, &o)
	if err != nil {
		t.Fatalf("status tail: %v", err)
	}
	if req.Action != "job.status" || req.Tail != 128 || req.Offset != 0 || req.JobID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("status tail request: %+v", req)
	}
	// --tail= value form and wait action.
	req, err = parseJobStatusRequest("job.wait", []string{"--tail=64", "--wait", "5", "id-under-test"}, &globalOpts{})
	if err != nil {
		t.Fatalf("wait tail: %v", err)
	}
	if req.Action != "job.wait" || req.Tail != 64 || req.WaitSecs != 5 || req.Offset != 0 {
		t.Fatalf("wait tail request: %+v", req)
	}
	// Explicit offset still works without tail.
	req, err = parseJobStatusRequest("job.status", []string{"--offset", "10", "jid"}, &globalOpts{})
	if err != nil || req.Tail != 0 || req.Offset != 10 {
		t.Fatalf("offset request: err=%v req=%+v", err, req)
	}
	// Offset 0 explicitly is fine without tail.
	req, err = parseJobStatusRequest("job.status", []string{"--offset", "0", "jid"}, &globalOpts{})
	if err != nil || req.Tail != 0 || req.Offset != 0 {
		t.Fatalf("offset zero request: err=%v req=%+v", err, req)
	}
	// Rejections: mutual exclusion and bounds.
	bad := [][]string{
		{"--tail", "10", "--offset", "0", "jid"},
		{"--offset", "0", "--tail", "10", "jid"},
		{"--tail", "0", "jid"},
		{"--tail", "-1", "jid"},
		{"--tail", "32769", "jid"},
		{"--offset", "-1", "jid"},
		{"--wait", "46", "jid"},
		{"--wait", "-1", "jid"},
		{}, // missing job id
	}
	for _, args := range bad {
		if _, err := parseJobStatusRequest("job.wait", args, &globalOpts{}); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
	if _, err := parseJobStatusRequest("job.status", []string{"--wait", "5", "jid"}, &globalOpts{}); err == nil {
		t.Fatal("--wait must be rejected for job.status")
	}
}

func TestResolveJobIDIdempotencyKey(t *testing.T) {
	want, err := bridge.JobIDFromIdempotencyKey("order-42")
	if err != nil {
		t.Fatalf("map key: %v", err)
	}
	id, err := resolveJobID(&globalOpts{idempotency: "order-42"}, []string{"-idempotency-key", "order-42", "--", "tool"})
	if err != nil || id != want {
		t.Fatalf("idempotency key id=%q err=%v want %q", id, err, want)
	}
	id2, err := resolveJobID(&globalOpts{idempotency: "order-42"}, []string{"--idempotency-key=order-42", "tool"})
	if err != nil || id2 != want {
		t.Fatalf("idempotency= form id=%q err=%v", id2, err)
	}
	// No key: random valid 32-hex id, different every call.
	r1, err := resolveJobID(&globalOpts{}, []string{"tool", "--", "-idempotency-key"})
	if err != nil || len(r1) != 32 {
		t.Fatalf("random id=%q err=%v", r1, err)
	}
	r2, err := resolveJobID(&globalOpts{}, []string{"tool"})
	if err != nil || r2 == r1 {
		t.Fatalf("random id not unique: %q %q err=%v", r1, r2, err)
	}
	// Empty key is rejected when the flag is present.
	if _, err := resolveJobID(&globalOpts{idempotency: "  "}, []string{"-idempotency-key", ""}); err == nil {
		t.Fatal("empty idempotency key must be rejected")
	}
}

func TestRunUsageErrorsForNewFlags(t *testing.T) {
	cases := [][]string{
		{"job", "list", "--status", "bogus"},
		{"job", "list", "--since", "bogus"},
		{"job", "list", "--tail", "10"},
		{"job", "status", "abc", "--tail", "10", "--offset", "5"},
		{"job", "status", "abc", "--tail", "0"},
		{"job", "status", "abc", "--tail", "32769"},
		{"job", "wait", "abc", "--wait", "46"},
		{"run", "-idempotency-key=", "x", "--", "arg"},
		{"call", "-idempotency-key=", "srv.tool"},
	}
	for _, args := range cases {
		if code := run(args); code != bridge.ExitUsage {
			t.Fatalf("args %v: exit=%d want %d", args, code, bridge.ExitUsage)
		}
	}
}
