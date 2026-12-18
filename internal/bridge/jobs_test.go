package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestJobSubmitCompleteAndDedup(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)
	v, code := jm.Submit(testSpec(jid(1), "default"), allowVerdict())
	if code != "" || v == nil {
		t.Fatalf("submit: code=%q", code)
	}
	term := waitTerminal(t, jm, jid(1), 2*time.Second)
	if term.Job.Status != StatusCompleted || !term.Job.Terminal || term.Job.ExitCode == nil || *term.Job.ExitCode != 0 {
		t.Fatalf("unexpected terminal job: %+v", term.Job)
	}
	if string(term.Page.Stdout) != "ok:"+jid(1) {
		t.Fatalf("stdout=%q", term.Page.Stdout)
	}
	if r.Calls() != 1 {
		t.Fatalf("calls=%d", r.Calls())
	}
	// Same job_id + same normalized request returns the original job.
	v2, code := jm.Submit(testSpec(jid(1), "default"), allowVerdict())
	if code != "" || v2 == nil || v2.Job.Status != StatusCompleted {
		t.Fatalf("duplicate submit: code=%q view=%+v", code, v2)
	}
	if r.Calls() != 1 {
		t.Fatalf("duplicate must not re-run: calls=%d", r.Calls())
	}
	// Same job_id + different request is a conflict.
	if _, code := jm.Submit(testSpec(jid(1), "default", "other"), allowVerdict()); code != ErrCodeJobConflict {
		t.Fatalf("expected conflict, got %q", code)
	}
	// List newest first.
	list := jm.List(10, "p1", false)
	if len(list) != 1 || list[0].ID != jid(1) {
		t.Fatalf("list=%+v", list)
	}
}

func TestJobPendingApproveRejectCancelAndPrincipal(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)
	jm.revalidate = func(spec JobSpec) Verdict { return allowVerdict() }
	if _, code := jm.Submit(testSpec(jid(1), "default"), reviewVerdict()); code != "" {
		t.Fatalf("submit review: %s", code)
	}
	if r.Calls() != 0 {
		t.Fatal("review job must not execute before approval")
	}
	v, err := jm.GetAt(jid(1), 0, 0, "p1", false)
	if err != nil || v.Job.Status != StatusPendingReview || !v.Job.Approveable || !v.Job.Cancellable {
		t.Fatalf("pending view: err=%v job=%+v", err, v.Job)
	}
	if _, err := jm.Approve(jid(1)); err != nil {
		t.Fatalf("approve: %v", err)
	}
	term := waitTerminal(t, jm, jid(1), 2*time.Second)
	if term.Job.Status != StatusCompleted {
		t.Fatalf("status after approve: %s", term.Job.Status)
	}
	if r.Calls() != 1 {
		t.Fatalf("calls=%d", r.Calls())
	}
	if _, err := jm.Approve(jid(1)); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("second approve must be invalid state: %v", err)
	}
	if _, err := jm.Reject(jid(1)); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("reject completed must be invalid state: %v", err)
	}

	// Reject path.
	if _, code := jm.Submit(testSpec(jid(2), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	dto, err := jm.Reject(jid(2))
	if err != nil || dto.Status != StatusRejected || dto.ErrorCode != ErrCodeRejectedByUser {
		t.Fatalf("reject: err=%v dto=%+v", err, dto)
	}
	if _, err := jm.Approve(jid(2)); !errors.Is(err, ErrInvalidState) {
		t.Fatal("approve after reject must fail")
	}

	// Cancel pending path.
	if _, code := jm.Submit(testSpec(jid(3), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	dto, err = jm.Cancel(jid(3), "p1", false)
	if err != nil || dto.Status != StatusCancelled || !dto.Terminal {
		t.Fatalf("cancel pending: err=%v dto=%+v", err, dto)
	}

	// Principal binding.
	if _, code := jm.Submit(testSpec(jid(4), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	if _, err := jm.GetAt(jid(4), 0, 0, "other", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected unauthorized read, got %v", err)
	}
	if _, err := jm.Cancel(jid(4), "other", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected unauthorized cancel, got %v", err)
	}
	if r.Calls() != 1 {
		t.Fatalf("calls=%d", r.Calls())
	}
}

func TestJobApproveRevalidationAndPolicyTightened(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)
	jm.revalidate = func(spec JobSpec) Verdict { return denyVerdict(ErrCodePaused, "gateway is paused") }
	if _, code := jm.Submit(testSpec(jid(1), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	dto, err := jm.Approve(jid(1))
	if err != nil || dto.Status != StatusRejected || dto.ErrorCode != ErrCodePaused {
		t.Fatalf("approve revalidation deny: err=%v dto=%+v", err, dto)
	}
	if r.Calls() != 0 {
		t.Fatalf("rejected approval must not run: calls=%d", r.Calls())
	}

	r2 := newControlRunner()
	jm2 := newTestJM(t, testLimits(), r2.run)
	jm2.revalidate = func(spec JobSpec) Verdict { return reviewVerdict() }
	if _, code := jm2.Submit(testSpec(jid(10), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	term := waitTerminal(t, jm2, jid(10), 2*time.Second)
	if term.Job.Status != StatusRejected || term.Job.ErrorCode != ErrCodePolicyChanged {
		t.Fatalf("policy tightened should reject queued job: %+v", term.Job)
	}
	if r2.Calls() != 0 {
		t.Fatalf("policy-changed job must not run: calls=%d", r2.Calls())
	}
}

func TestJobSessionFIFO(t *testing.T) {
	r := newControlRunner()
	r.block = true
	lim := testLimits()
	lim.MaxRunning = 4
	jm := newTestJM(t, lim, r.run)
	for i := 1; i <= 3; i++ {
		if _, code := jm.Submit(testSpec(jid(i), "sess-a"), allowVerdict()); code != "" {
			t.Fatal(code)
		}
	}
	expectStarted := func(want string) {
		t.Helper()
		select {
		case got := <-r.started:
			if got != want {
				t.Fatalf("started %s, want %s", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timeout waiting for job %s to start", want)
		}
	}
	expectStarted(jid(1))
	select {
	case got := <-r.started:
		t.Fatalf("job %s started before the previous same-session job finished (FIFO violated)", got)
	case <-time.After(80 * time.Millisecond):
	}
	r.release <- struct{}{}
	expectStarted(jid(2))
	select {
	case got := <-r.started:
		t.Fatalf("job %s started before the previous same-session job finished (FIFO violated)", got)
	case <-time.After(80 * time.Millisecond):
	}
	r.release <- struct{}{}
	expectStarted(jid(3))
	r.release <- struct{}{}
	for i := 1; i <= 3; i++ {
		term := waitTerminal(t, jm, jid(i), 3*time.Second)
		if term.Job.Status != StatusCompleted {
			t.Fatalf("job %d status=%s", i, term.Job.Status)
		}
	}
}

func TestJobCrossSessionConcurrencyCap(t *testing.T) {
	r := newControlRunner()
	r.block = true
	lim := testLimits()
	lim.MaxRunning = 2
	jm := newTestJM(t, lim, r.run)
	for i := 1; i <= 4; i++ {
		if _, code := jm.Submit(testSpec(jid(i), fmt.Sprintf("sess-%d", i)), allowVerdict()); code != "" {
			t.Fatal(code)
		}
	}
	started := map[string]bool{}
	for len(started) < 2 {
		select {
		case id := <-r.started:
			started[id] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("expected 2 running jobs, got %d", len(started))
		}
	}
	select {
	case id := <-r.started:
		t.Fatalf("job %s started beyond max_running=2", id)
	case <-time.After(80 * time.Millisecond):
	}
	r.release <- struct{}{}
	select {
	case id := <-r.started:
		started[id] = true
	case <-time.After(2 * time.Second):
		t.Fatal("third job did not start after a slot was freed")
	}
	r.release <- struct{}{}
	select {
	case id := <-r.started:
		started[id] = true
	case <-time.After(2 * time.Second):
		t.Fatal("fourth job did not start after a slot was freed")
	}
	r.release <- struct{}{}
	r.release <- struct{}{}
	for i := 1; i <= 4; i++ {
		term := waitTerminal(t, jm, jid(i), 3*time.Second)
		if term.Job.Status != StatusCompleted {
			t.Fatalf("job %d status=%s", i, term.Job.Status)
		}
	}
	if len(started) != 4 {
		t.Fatalf("expected all 4 jobs to start, got %d", len(started))
	}
}

func TestJobWaitersDisconnectAndCancelRunning(t *testing.T) {
	r := newControlRunner()
	r.block = true
	jm := newTestJM(t, testLimits(), r.run)
	if _, code := jm.Submit(testSpec(jid(1), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	select {
	case <-r.started:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not start")
	}
	// A dropped waiter (client disconnect) must not cancel the job.
	ctx, cancel := context.WithCancel(context.Background())
	wdone := make(chan JobView, 1)
	go func() {
		v, err := jm.Wait(ctx, jid(1), 0, 5, "p1", false)
		if err != nil {
			t.Errorf("disconnect waiter error: %v", err)
		}
		wdone <- v
	}()
	time.Sleep(60 * time.Millisecond)
	cancel()
	v := <-wdone
	if v.Job.Status != StatusRunning || v.Job.Terminal {
		t.Fatalf("disconnected waiter view: %+v", v.Job)
	}
	// Multiple waiters all wake on terminal.
	w1 := make(chan JobView, 1)
	w2 := make(chan JobView, 1)
	go func() {
		x, err := jm.Wait(context.Background(), jid(1), 0, 5, "p1", false)
		if err == nil {
			w1 <- x
		}
	}()
	go func() {
		x, err := jm.Wait(context.Background(), jid(1), 0, 5, "p1", false)
		if err == nil {
			w2 <- x
		}
	}()
	go func() {
		time.Sleep(50 * time.Millisecond)
		r.release <- struct{}{}
	}()
	for i, ch := range []chan JobView{w1, w2} {
		select {
		case x := <-ch:
			if x.Job.Status != StatusCompleted || !x.Job.Terminal {
				t.Fatalf("waiter %d: %+v", i, x.Job)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("waiter %d did not wake", i)
		}
	}
	if r.Calls() != 1 {
		t.Fatalf("calls=%d", r.Calls())
	}

	// Cancel a running job: tree/ctx cancelled, final state is cancelled.
	r2 := newControlRunner()
	r2.block = true
	jm2 := newTestJM(t, testLimits(), r2.run)
	if _, code := jm2.Submit(testSpec(jid(2), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	select {
	case <-r2.started:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not start")
	}
	dto, err := jm2.Cancel(jid(2), "p1", false)
	if err != nil || dto.Status != StatusCancelled || !dto.Terminal {
		t.Fatalf("cancel running: err=%v dto=%+v", err, dto)
	}
	if r2.Calls() != 1 {
		t.Fatalf("cancel must not re-run: calls=%d", r2.Calls())
	}
	// Terminal states cannot be revived.
	dto, err = jm2.Cancel(jid(2), "p1", false)
	if err != nil || dto.Status != StatusCancelled {
		t.Fatalf("idempotent cancel: err=%v dto=%+v", err, dto)
	}
	if _, err := jm2.Approve(jid(2)); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("approve cancelled must fail: %v", err)
	}
}

func TestJobCancelVsCompleteRace(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)
	if _, code := jm.Submit(testSpec(jid(1), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	term := waitTerminal(t, jm, jid(1), 2*time.Second)
	if term.Job.Status != StatusCompleted {
		t.Fatalf("job did not complete: %+v", term.Job)
	}
	dto, err := jm.Cancel(jid(1), "p1", false)
	if err != nil || dto.Status != StatusCompleted || !dto.Terminal {
		t.Fatalf("cancel after completion must keep completed: err=%v dto=%+v", err, dto)
	}
	if r.Calls() != 1 {
		t.Fatalf("calls=%d", r.Calls())
	}
}

func TestJobReviewTimeout(t *testing.T) {
	lim := testLimits()
	lim.ReviewTimeoutSecs = 1
	r := newControlRunner()
	jm := newTestJM(t, lim, r.run)
	if _, code := jm.Submit(testSpec(jid(1), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	deadline := time.Now().Add(3 * time.Second)
	var v JobView
	var err error
	for time.Now().Before(deadline) {
		v, err = jm.GetAt(jid(1), 0, 0, "p1", false)
		if err == nil && v.Job.Terminal {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || v.Job.Status != StatusExpired || v.Job.ErrorCode != ErrCodeReviewTimeout {
		t.Fatalf("review timeout: err=%v job=%+v", err, v.Job)
	}
	if r.Calls() != 0 {
		t.Fatal("expired job must not run")
	}
	if _, err := jm.Approve(jid(1)); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("approve after expiry must fail: %v", err)
	}
}

func TestJobCapacityAndPausePending(t *testing.T) {
	lim := testLimits()
	lim.MaxWaiting = 1
	lim.MaxRunning = 1
	r := newControlRunner()
	jm := newTestJM(t, lim, r.run)
	if _, code := jm.Submit(testSpec(jid(1), "default"), reviewVerdict()); code != "" {
		t.Fatal(code)
	}
	if _, code := jm.Submit(testSpec(jid(2), "default"), reviewVerdict()); code != ErrCodeCapacityExceeded {
		t.Fatalf("expected capacity failure, got %q", code)
	}
	finished := jm.PausePending()
	if len(finished) != 1 || finished[0].Status != StatusRejected || finished[0].ErrorCode != ErrCodePaused {
		t.Fatalf("pause pending: %+v", finished)
	}
	v, _ := jm.GetAt(jid(1), 0, 0, "p1", false)
	if v.Job.Status != StatusRejected || v.Job.ErrorCode != ErrCodePaused {
		t.Fatalf("paused job: %+v", v.Job)
	}

	r2 := newControlRunner()
	r2.block = true
	jm2 := newTestJM(t, lim, r2.run)
	if _, code := jm2.Submit(testSpec(jid(10), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	select {
	case <-r2.started:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not start")
	}
	if _, code := jm2.Submit(testSpec(jid(11), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	jm2.PausePending()
	vq, _ := jm2.GetAt(jid(11), 0, 0, "p1", false)
	if vq.Job.Status != StatusRejected || vq.Job.ErrorCode != ErrCodePaused {
		t.Fatalf("queued job must be rejected on pause: %+v", vq.Job)
	}
	vr, _ := jm2.GetAt(jid(10), 0, 0, "p1", false)
	if vr.Job.Status != StatusRunning {
		t.Fatalf("running job must survive pause: %+v", vr.Job)
	}
	r2.release <- struct{}{}
	term := waitTerminal(t, jm2, jid(10), 2*time.Second)
	if term.Job.Status != StatusCompleted {
		t.Fatalf("running job after release: %s", term.Job.Status)
	}
}

func TestJobOutputRetentionGlobalCapAndTTL(t *testing.T) {
	lim := testLimits()
	lim.MaxRunning = 1
	lim.HistoryCount = 2
	lim.HistoryTTLSecs = 60
	lim.OutputBytesPerJob = 100
	lim.OutputBytesTotal = 150
	payload := strings.Repeat("x", 80)
	r := &controlRunner{fn: func(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
		out('o', []byte(payload))
		z := 0
		return RunResult{ExitCode: &z}
	}}
	jm := newTestJM(t, lim, r.run)
	for i := 1; i <= 2; i++ {
		id := jid(i)
		if _, code := jm.Submit(testSpec(id, "default"), allowVerdict()); code != "" {
			t.Fatal(code)
		}
		term := waitTerminal(t, jm, id, 2*time.Second)
		if term.Job.Status != StatusCompleted {
			t.Fatalf("job %d status=%s", i, term.Job.Status)
		}
	}
	// Total output 160 > 150: oldest terminal job (job1) output evicted, metadata kept.
	v1, err := jm.GetAt(jid(1), 0, 0, "p1", false)
	if err != nil {
		t.Fatalf("job1 should still exist: %v", err)
	}
	if !v1.Job.Truncated || v1.Job.OutputStart != 80 || v1.Job.OutputEnd != 80 {
		t.Fatalf("job1 output not evicted: %+v", v1.Job)
	}
	if !v1.Page.Gap || v1.Page.AvailableFrom != 80 {
		t.Fatalf("job1 page should report gap: %+v", v1.Page)
	}
	v2, _ := jm.GetAt(jid(2), 0, 0, "p1", false)
	if v2.Job.Truncated || len(v2.Page.Stdout) != 80 {
		t.Fatalf("job2 output should be intact: truncated=%v len=%d", v2.Job.Truncated, len(v2.Page.Stdout))
	}
	// Third job exceeds history_count=2: oldest terminal (job1) removed entirely.
	if _, code := jm.Submit(testSpec(jid(3), "default"), allowVerdict()); code != "" {
		t.Fatal(code)
	}
	waitTerminal(t, jm, jid(3), 2*time.Second)
	if _, err := jm.GetAt(jid(1), 0, 0, "p1", false); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("job1 should be pruned by history_count: %v", err)
	}
	// Global cap evicts the oldest remaining terminal output (job2).
	v2, err = jm.GetAt(jid(2), 0, 0, "p1", false)
	if err != nil || !v2.Job.Truncated {
		t.Fatalf("job2 output should be evicted by global cap: err=%v truncated=%v", err, v2.Job.Truncated)
	}
	v3, _ := jm.GetAt(jid(3), 0, 0, "p1", false)
	if v3.Job.Truncated || len(v3.Page.Stdout) != 80 {
		t.Fatalf("job3 output should be intact")
	}
	// TTL expiry: advance clock past 60s.
	realNow := jm.now
	jm.now = func() time.Time { return realNow().Add(61 * time.Second) }
	jm.Prune()
	if _, err := jm.GetAt(jid(2), 0, 0, "p1", false); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("job2 should expire by TTL: %v", err)
	}
	if _, err := jm.GetAt(jid(3), 0, 0, "p1", false); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("job3 should expire by TTL: %v", err)
	}
}
