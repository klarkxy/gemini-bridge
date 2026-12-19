package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by JobManager / Service job methods.
var (
	ErrJobNotFound  = errors.New("job not found")
	ErrInvalidState = errors.New("invalid job state")
	ErrUnauthorized = errors.New("unauthorized")
	ErrJobConflict  = errors.New("job id conflict")
)

// JobSpec is the immutable execution request recorded by the job center.
type JobSpec struct {
	ID           string
	Session      string
	Kind         string // "cli" | "mcp"
	Tool         string
	Executable   string
	Argv         []string
	CwdRequested string
	Cwd          string // resolved workspace path used for execution
	Server       string
	MCPTool      string
	Arguments    json.RawMessage
	TimeoutSecs  int
	Principal    string
	Policy       string
	Reason       string
	MatchedPath  []string
	Digest       string
}

// RunResult is returned by a job runner.
type RunResult struct {
	ExitCode   *int
	ErrCode    string
	ErrMsg     string
	Structured json.RawMessage
}

// JobRunner executes a job. Output must be sent through appendOut; the
// context is cancelled on cancel, timeout or service shutdown.
type JobRunner func(ctx context.Context, spec JobSpec, appendOut func(stream byte, p []byte)) RunResult

// RevalidateFunc re-checks policy/workspace/identity/armed before approval or
// execution. Returning deny rejects the job; returning review on a previously
// allowed job means policy tightened.
type RevalidateFunc func(spec JobSpec) Verdict

// JobDTO is the immutable public snapshot of a job.
type JobDTO struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	Session        string          `json:"session"`
	Tool           string          `json:"tool,omitempty"`
	Argv           []string        `json:"argv,omitempty"`
	Cwd            string          `json:"cwd,omitempty"`
	CwdRequested   string          `json:"cwd_requested,omitempty"`
	Server         string          `json:"server,omitempty"`
	MCPTool        string          `json:"mcp_tool,omitempty"`
	Arguments      json.RawMessage `json:"arguments,omitempty"`
	Status         string          `json:"status"`
	Terminal       bool            `json:"terminal"`
	ExitCode       *int            `json:"exit_code"`
	ErrorCode      string          `json:"error_code,omitempty"`
	Error          string          `json:"error,omitempty"`
	Policy         string          `json:"policy,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	MatchedPath    []string        `json:"matched_path,omitempty"`
	Structured     json.RawMessage `json:"structured,omitempty"`
	CreatedAt      string          `json:"created_at"`
	StartedAt      string          `json:"started_at,omitempty"`
	FinishedAt     string          `json:"finished_at,omitempty"`
	DurationMs     int64           `json:"duration_ms"`
	OutputStart    int64           `json:"output_start"`
	OutputEnd      int64           `json:"output_end"`
	Truncated      bool            `json:"truncated"`
	Approveable    bool            `json:"approveable"`
	Cancellable    bool            `json:"cancellable"`
	ReviewDeadline string          `json:"review_deadline,omitempty"`
}

// JobView is a job snapshot paired with an incremental output page.
type JobView struct {
	Job  JobDTO
	Page outputPage
}

type job struct {
	spec            JobSpec
	status          string
	exitCode        *int
	errorCode       string
	errorMsg        string
	structured      json.RawMessage
	createdAt       time.Time
	startedAt       time.Time
	finishedAt      time.Time
	reviewDeadline  time.Time
	out             *outputBuffer
	changed         chan struct{}
	done            chan struct{}
	doneClosed      bool
	cancelFn        context.CancelFunc
	cancelRequested bool
	reviewTimer     *time.Timer
}

func (j *job) notifyLocked() {
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *job) closeDoneLocked() {
	if !j.doneClosed {
		close(j.done)
		j.doneClosed = true
	}
}

// JobManager is the single task center shared by gb, the pipe server and the UI.
type JobManager struct {
	mu          sync.Mutex
	limits      Limits
	jobs        map[string]*job
	order       []string
	ready       []*job
	sessionBusy map[string]bool
	running     int
	waiting     int
	totalOut    int
	runner      JobRunner
	revalidate  RevalidateFunc
	now         func() time.Time
	onChange    func()
	onReview    func(JobDTO)
	onDone      func(JobDTO)
	closed      bool
	wg          sync.WaitGroup
}

func normalizeLimits(l Limits) Limits {
	d := DefaultLimits()
	if l.ExecutionTimeoutSecs <= 0 {
		l.ExecutionTimeoutSecs = d.ExecutionTimeoutSecs
	}
	if l.ReviewTimeoutSecs <= 0 {
		l.ReviewTimeoutSecs = d.ReviewTimeoutSecs
	}
	if l.MaxRunning <= 0 {
		l.MaxRunning = d.MaxRunning
	}
	if l.MaxWaiting <= 0 {
		l.MaxWaiting = d.MaxWaiting
	}
	if l.HistoryCount <= 0 {
		l.HistoryCount = d.HistoryCount
	}
	if l.HistoryTTLSecs <= 0 {
		l.HistoryTTLSecs = d.HistoryTTLSecs
	}
	if l.OutputBytesPerJob <= 0 {
		l.OutputBytesPerJob = d.OutputBytesPerJob
	}
	if l.OutputBytesTotal <= 0 {
		l.OutputBytesTotal = d.OutputBytesTotal
	}
	return l
}

// NewJobManager creates a job center with the given limits and runner.
func NewJobManager(limits Limits, runner JobRunner, revalidate RevalidateFunc) *JobManager {
	return &JobManager{
		limits:      normalizeLimits(limits),
		jobs:        map[string]*job{},
		order:       []string{},
		sessionBusy: map[string]bool{},
		runner:      runner,
		revalidate:  revalidate,
		now:         time.Now,
	}
}

// SetHooks installs UI callbacks. Callbacks run asynchronously.
func (m *JobManager) SetHooks(onChange func(), onReview, onDone func(JobDTO)) {
	m.mu.Lock()
	m.onChange = onChange
	m.onReview = onReview
	m.onDone = onDone
	m.mu.Unlock()
}

// UpdateLimits replaces runtime limits (existing buffers keep their size).
func (m *JobManager) UpdateLimits(l Limits) {
	m.mu.Lock()
	m.limits = normalizeLimits(l)
	m.mu.Unlock()
}

func (m *JobManager) emitChange() {
	m.mu.Lock()
	fn := m.onChange
	m.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

func (m *JobManager) fireReview(j *job) {
	m.mu.Lock()
	cb := m.onReview
	ch := m.onChange
	var dto JobDTO
	if cb != nil {
		dto = m.jobDTOLocked(j, m.now())
	}
	m.mu.Unlock()
	if cb != nil {
		go cb(dto)
	}
	if ch != nil {
		go ch()
	}
}

func (m *JobManager) fireDone(j *job) {
	m.mu.Lock()
	cb := m.onDone
	ch := m.onChange
	var dto JobDTO
	if cb != nil {
		dto = m.jobDTOLocked(j, m.now())
	}
	m.mu.Unlock()
	if cb != nil {
		go cb(dto)
	}
	if ch != nil {
		go ch()
	}
}

func (m *JobManager) newJobLocked(spec JobSpec, verdict Verdict) *job {
	now := m.now()
	j := &job{
		spec:      spec,
		status:    StatusQueued,
		createdAt: now,
		out:       newOutputBuffer(m.limits.OutputBytesPerJob),
		changed:   make(chan struct{}),
		done:      make(chan struct{}),
	}
	j.spec.Policy = verdict.Decision
	if j.spec.Policy == "" {
		j.spec.Policy = verdict.Policy
	}
	j.spec.Reason = verdict.Reason
	j.spec.MatchedPath = append([]string(nil), verdict.MatchedPath...)
	m.jobs[spec.ID] = j
	m.order = append(m.order, spec.ID)
	return j
}

func (m *JobManager) finishRejectedLocked(j *job, code, msg string) {
	j.status = StatusRejected
	j.errorCode = code
	j.errorMsg = msg
	j.finishedAt = m.now()
	j.notifyLocked()
	j.closeDoneLocked()
}

// ComputeJobDigest builds the canonical request digest used for job id
// deduplication and conflict detection.
func ComputeJobDigest(spec JobSpec) string {
	h := sha256.New()
	write := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	write(spec.Kind)
	write(spec.Tool)
	write(spec.Session)
	// Principal is part of the request identity so two callers can never share
	// or overwrite each other's job ledger entry.
	write(spec.Principal)
	// Hash the normalized original requested cwd, not the policy-resolved
	// Cwd, so retries stay idempotent even when the default workspace or
	// policy evaluation changes between attempts.
	write(strings.TrimSpace(spec.CwdRequested))
	for _, a := range spec.Argv {
		write(a)
	}
	write(spec.Server)
	write(spec.MCPTool)
	write(canonicalJSON(spec.Arguments))
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return string(trimmed)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(trimmed)
	}
	return string(b)
}

// Submit registers a job. The same job_id with the same principal and same
// digest returns the original job; another principal or a different digest
// returns ErrCodeJobConflict without leaking any existing job content.
func (m *JobManager) Submit(spec JobSpec, verdict Verdict) (*JobView, string) {
	m.mu.Lock()
	m.pruneLocked()
	if existing, ok := m.jobs[spec.ID]; ok {
		// Principal isolation must be checked before the digest so a different
		// caller never learns whether a job id exists or what it contains.
		if existing.spec.Principal != spec.Principal {
			m.mu.Unlock()
			return nil, ErrCodeJobConflict
		}
		if existing.spec.Digest == spec.Digest {
			v := m.viewLocked(existing, 0, 0)
			m.mu.Unlock()
			return &v, ""
		}
		m.mu.Unlock()
		return nil, ErrCodeJobConflict
	}
	if verdict.Decision != PolicyDeny && m.waiting >= m.limits.MaxWaiting {
		m.mu.Unlock()
		return nil, ErrCodeCapacityExceeded
	}
	j := m.newJobLocked(spec, verdict)
	switch verdict.Decision {
	case PolicyReview:
		j.status = StatusPendingReview
		m.waiting++
		d := time.Duration(m.limits.ReviewTimeoutSecs) * time.Second
		j.reviewDeadline = m.now().Add(d)
		id := spec.ID
		j.reviewTimer = time.AfterFunc(d, func() { m.expireReview(id) })
	case PolicyDeny:
		j.status = StatusRejected
		j.errorCode = verdict.ErrorCode
		if j.errorCode == "" {
			j.errorCode = ErrCodePolicyDenied
		}
		j.errorMsg = verdict.Reason
		j.finishedAt = m.now()
		j.notifyLocked()
		j.closeDoneLocked()
		m.pruneLocked()
	default:
		j.status = StatusQueued
		m.waiting++
		m.ready = append(m.ready, j)
	}
	review := verdict.Decision == PolicyReview
	m.dispatchLocked()
	v := m.viewLocked(j, 0, 0)
	m.mu.Unlock()
	if review {
		m.fireReview(j)
	} else if verdict.Decision == PolicyDeny {
		m.fireDone(j)
	} else {
		m.emitChange()
	}
	return &v, ""
}

// dispatchLocked starts eligible queued jobs respecting per-session FIFO and
// the global concurrency cap. Revalidation happens before each execution;
// queued->rejected is a valid transition.
func (m *JobManager) dispatchLocked() {
	if m.closed {
		return
	}
	for m.running < m.limits.MaxRunning {
		idx := -1
		for i, j := range m.ready {
			if j.status != StatusQueued || m.sessionBusy[j.spec.Session] {
				continue
			}
			idx = i
			break
		}
		if idx < 0 {
			break
		}
		j := m.ready[idx]
		m.ready = append(m.ready[:idx], m.ready[idx+1:]...)
		if m.revalidate != nil {
			v := m.revalidate(j.spec)
			if v.Decision == PolicyDeny || (v.Decision == PolicyReview && j.spec.Policy != PolicyReview) {
				code := v.ErrorCode
				if code == "" {
					code = ErrCodePolicyChanged
				}
				msg := v.Reason
				if msg == "" {
					msg = "policy changed before execution; job rejected"
				}
				m.waiting--
				m.finishRejectedLocked(j, code, msg)
				go m.fireDone(j)
				continue
			}
		}
		m.sessionBusy[j.spec.Session] = true
		m.running++
		m.waiting--
		j.status = StatusRunning
		j.startedAt = m.now()
		j.notifyLocked()
		timeout := time.Duration(j.spec.TimeoutSecs) * time.Second
		if timeout <= 0 {
			timeout = time.Duration(m.limits.ExecutionTimeoutSecs) * time.Second
		}
		baseCtx, cancelBase := context.WithCancel(context.Background())
		execCtx, cancelTimeout := context.WithTimeout(baseCtx, timeout)
		j.cancelFn = func() {
			cancelTimeout()
			cancelBase()
		}
		m.wg.Add(1)
		go m.execute(j, execCtx)
	}
}

func (m *JobManager) execute(j *job, ctx context.Context) {
	defer m.wg.Done()
	appendOut := func(stream byte, p []byte) {
		m.appendOutput(j, stream, p)
	}
	var res RunResult
	if m.runner != nil {
		res = m.runner(ctx, j.spec, appendOut)
	} else {
		z := 0
		res = RunResult{ExitCode: &z}
	}
	m.mu.Lock()
	if j.cancelFn != nil {
		j.cancelFn()
		j.cancelFn = nil
	}
	delete(m.sessionBusy, j.spec.Session)
	m.running--
	var exitCode *int
	status := StatusCompleted
	code := ""
	msg := ""
	switch {
	case j.cancelRequested:
		status = StatusCancelled
		code = ErrCodeCancelled
		msg = "job cancelled"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = StatusTimeout
		code = ErrCodeExecutionTimeout
		msg = "execution timed out"
	case res.ErrCode != "":
		status = StatusFailed
		code = res.ErrCode
		msg = res.ErrMsg
		exitCode = res.ExitCode
		if code == ErrCodeExecutionTimeout {
			status = StatusTimeout
		} else if code == ErrCodeCancelled {
			status = StatusCancelled
		}
	case res.ExitCode != nil && *res.ExitCode != 0:
		status = StatusFailed
		code = ErrCodeCommandFailed
		exitCode = res.ExitCode
		if msg == "" {
			msg = fmt.Sprintf("command exited with code %d", *res.ExitCode)
		}
	default:
		status = StatusCompleted
		exitCode = res.ExitCode
		if exitCode == nil {
			z := 0
			exitCode = &z
		}
	}
	j.status = status
	j.errorCode = code
	j.errorMsg = msg
	j.exitCode = exitCode
	if len(res.Structured) > 0 {
		j.structured = append(json.RawMessage(nil), res.Structured...)
	}
	j.finishedAt = m.now()
	j.notifyLocked()
	j.closeDoneLocked()
	m.pruneLocked()
	m.dispatchLocked()
	m.mu.Unlock()
	m.fireDone(j)
}

func (m *JobManager) appendOutput(j *job, stream byte, p []byte) {
	if len(p) == 0 {
		return
	}
	m.mu.Lock()
	if j.out == nil {
		m.mu.Unlock()
		return
	}
	dropped := j.out.append(stream, p)
	m.totalOut += len(p) - dropped
	if m.totalOut < 0 {
		m.totalOut = 0
	}
	m.evictOutputsLocked()
	m.mu.Unlock()
}

func (m *JobManager) evictOutputsLocked() {
	for m.totalOut > m.limits.OutputBytesTotal {
		evicted := false
		for _, id := range m.order {
			j := m.jobs[id]
			if j == nil || !IsTerminalStatus(j.status) || j.out == nil || j.out.buffered() == 0 {
				continue
			}
			d := j.out.dropAll()
			m.totalOut -= d
			if m.totalOut < 0 {
				m.totalOut = 0
			}
			evicted = true
			break
		}
		if !evicted {
			break
		}
	}
}

func (m *JobManager) removeJobLocked(j *job) {
	delete(m.jobs, j.spec.ID)
	if j.out != nil {
		m.totalOut -= len(j.out.data)
		if m.totalOut < 0 {
			m.totalOut = 0
		}
	}
}

// pruneLocked applies TTL, history count and global output cap invariants.
// Active (non-terminal) jobs are never removed.
func (m *JobManager) pruneLocked() {
	now := m.now()
	ttl := time.Duration(m.limits.HistoryTTLSecs) * time.Second
	out := m.order[:0]
	for _, id := range m.order {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		if IsTerminalStatus(j.status) && !j.finishedAt.IsZero() && now.Sub(j.finishedAt) > ttl {
			m.removeJobLocked(j)
			continue
		}
		out = append(out, id)
	}
	m.order = out
	terminal := 0
	for _, id := range m.order {
		if j := m.jobs[id]; j != nil && IsTerminalStatus(j.status) {
			terminal++
		}
	}
	if terminal > m.limits.HistoryCount {
		out = m.order[:0]
		for _, id := range m.order {
			j := m.jobs[id]
			if j != nil && IsTerminalStatus(j.status) && terminal > m.limits.HistoryCount {
				m.removeJobLocked(j)
				terminal--
				continue
			}
			out = append(out, id)
		}
		m.order = out
	}
	m.evictOutputsLocked()
}

func (m *JobManager) expireReview(id string) {
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil || j.status != StatusPendingReview {
		m.mu.Unlock()
		return
	}
	j.reviewTimer = nil
	m.waiting--
	j.status = StatusExpired
	j.errorCode = ErrCodeReviewTimeout
	j.errorMsg = "review timed out"
	j.finishedAt = m.now()
	j.notifyLocked()
	j.closeDoneLocked()
	m.pruneLocked()
	m.mu.Unlock()
	m.fireDone(j)
}

func (m *JobManager) jobDTOLocked(j *job, now time.Time) JobDTO {
	dto := JobDTO{
		ID:             j.spec.ID,
		Kind:           j.spec.Kind,
		Session:        j.spec.Session,
		Tool:           j.spec.Tool,
		Argv:           append([]string(nil), j.spec.Argv...),
		Cwd:            j.spec.Cwd,
		CwdRequested:   j.spec.CwdRequested,
		Server:         j.spec.Server,
		MCPTool:        j.spec.MCPTool,
		Arguments:      append(json.RawMessage(nil), j.spec.Arguments...),
		Status:         j.status,
		Terminal:       IsTerminalStatus(j.status),
		ExitCode:       copyIntPtr(j.exitCode),
		ErrorCode:      j.errorCode,
		Error:          j.errorMsg,
		Policy:         j.spec.Policy,
		Reason:         j.spec.Reason,
		MatchedPath:    append([]string(nil), j.spec.MatchedPath...),
		Structured:     append(json.RawMessage(nil), j.structured...),
		CreatedAt:      j.createdAt.Format(time.RFC3339Nano),
		Approveable:    j.status == StatusPendingReview,
		Cancellable:    j.status == StatusPendingReview || j.status == StatusQueued || j.status == StatusRunning,
		ReviewDeadline: formatTimePtr(j.reviewDeadline),
	}
	if !j.startedAt.IsZero() {
		dto.StartedAt = j.startedAt.Format(time.RFC3339Nano)
	}
	if !j.finishedAt.IsZero() {
		dto.FinishedAt = j.finishedAt.Format(time.RFC3339Nano)
	}
	if !j.startedAt.IsZero() {
		end := now
		if !j.finishedAt.IsZero() {
			end = j.finishedAt
		}
		dto.DurationMs = end.Sub(j.startedAt).Milliseconds()
	}
	if j.out != nil {
		dto.OutputStart = j.out.startOffset()
		dto.OutputEnd = j.out.endOffset
		dto.Truncated = j.out.truncated()
	}
	return dto
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func formatTimePtr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func (m *JobManager) viewLocked(j *job, offset int64, max int) JobView {
	now := m.now()
	return JobView{
		Job:  m.jobDTOLocked(j, now),
		Page: j.out.read(offset, max),
	}
}

// Prune applies retention invariants immediately.
func (m *JobManager) Prune() {
	m.mu.Lock()
	m.pruneLocked()
	m.mu.Unlock()
}

// Approve atomically transitions a pending_review job to queued after
// revalidation. Any other state returns ErrInvalidState.
func (m *JobManager) Approve(id string) (JobDTO, error) {
	m.mu.Lock()
	m.pruneLocked()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return JobDTO{}, ErrJobNotFound
	}
	if j.status != StatusPendingReview {
		m.mu.Unlock()
		return JobDTO{}, ErrInvalidState
	}
	if j.reviewTimer != nil {
		j.reviewTimer.Stop()
		j.reviewTimer = nil
	}
	if m.revalidate != nil {
		v := m.revalidate(j.spec)
		if v.Decision == PolicyDeny {
			code := v.ErrorCode
			if code == "" {
				code = ErrCodePolicyChanged
			}
			msg := v.Reason
			if msg == "" {
				msg = "policy changed; approval refused"
			}
			m.waiting--
			m.finishRejectedLocked(j, code, msg)
			m.pruneLocked()
			dto := m.jobDTOLocked(j, m.now())
			m.mu.Unlock()
			m.fireDone(j)
			return dto, nil
		}
		j.spec.Reason = v.Reason
	}
	j.spec.Policy = PolicyReview
	j.status = StatusQueued
	j.notifyLocked()
	m.ready = append(m.ready, j)
	m.dispatchLocked()
	dto := m.jobDTOLocked(j, m.now())
	m.mu.Unlock()
	m.emitChange()
	return dto, nil
}

// Reject transitions a pending_review job to rejected.
func (m *JobManager) Reject(id string) (JobDTO, error) {
	m.mu.Lock()
	m.pruneLocked()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return JobDTO{}, ErrJobNotFound
	}
	if j.status != StatusPendingReview {
		m.mu.Unlock()
		return JobDTO{}, ErrInvalidState
	}
	if j.reviewTimer != nil {
		j.reviewTimer.Stop()
		j.reviewTimer = nil
	}
	m.waiting--
	m.finishRejectedLocked(j, ErrCodeRejectedByUser, "rejected by user")
	m.pruneLocked()
	dto := m.jobDTOLocked(j, m.now())
	m.mu.Unlock()
	m.fireDone(j)
	return dto, nil
}

func (m *JobManager) removeReadyLocked(target *job) {
	for i, cand := range m.ready {
		if cand == target {
			m.ready = append(m.ready[:i], m.ready[i+1:]...)
			return
		}
	}
}

// Cancel cancels a job. Waiting jobs become cancelled immediately; running
// jobs have their process tree terminated and the job becomes cancelled after
// the runner returns (Cancel waits up to 5 seconds for that reclamation).
func (m *JobManager) Cancel(id, principal string, admin bool) (JobDTO, error) {
	m.mu.Lock()
	m.pruneLocked()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return JobDTO{}, ErrJobNotFound
	}
	if !admin && j.spec.Principal != principal {
		m.mu.Unlock()
		return JobDTO{}, ErrUnauthorized
	}
	if IsTerminalStatus(j.status) {
		dto := m.jobDTOLocked(j, m.now())
		m.mu.Unlock()
		return dto, nil
	}
	if j.status == StatusRunning {
		j.cancelRequested = true
		cancel := j.cancelFn
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		select {
		case <-j.done:
		case <-time.After(5 * time.Second):
		}
		m.mu.Lock()
		dto := m.jobDTOLocked(j, m.now())
		m.mu.Unlock()
		return dto, nil
	}
	if j.reviewTimer != nil {
		j.reviewTimer.Stop()
		j.reviewTimer = nil
	}
	if j.status == StatusQueued {
		m.removeReadyLocked(j)
	}
	m.waiting--
	if m.waiting < 0 {
		m.waiting = 0
	}
	j.status = StatusCancelled
	j.errorCode = ErrCodeCancelled
	j.errorMsg = "cancelled"
	j.finishedAt = m.now()
	j.notifyLocked()
	j.closeDoneLocked()
	m.pruneLocked()
	dto := m.jobDTOLocked(j, m.now())
	m.mu.Unlock()
	m.fireDone(j)
	return dto, nil
}

func (m *JobManager) lookupLocked(id, principal string, admin bool) (*job, error) {
	j := m.jobs[id]
	if j == nil {
		return nil, ErrJobNotFound
	}
	if !admin && j.spec.Principal != principal {
		return nil, ErrUnauthorized
	}
	return j, nil
}

// GetAt returns a job snapshot plus an output page at offset.
func (m *JobManager) GetAt(id string, offset int64, max int, principal string, admin bool) (JobView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	j, err := m.lookupLocked(id, principal, admin)
	if err != nil {
		return JobView{}, err
	}
	return m.viewLocked(j, offset, max), nil
}

// Wait long-polls until the job is terminal, waitSecs elapses, or ctx ends
// (for example when the pipe client disconnects). It never cancels the job.
func (m *JobManager) Wait(ctx context.Context, id string, offset int64, waitSecs int, principal string, admin bool) (JobView, error) {
	return m.waitView(ctx, id, waitSecs, principal, admin, func(j *job) JobView {
		return m.viewLocked(j, offset, 0)
	})
}

// WaitTail is Wait with the returned page computed as the latest tail window.
func (m *JobManager) WaitTail(ctx context.Context, id string, tailBytes int, waitSecs int, principal string, admin bool) (JobView, error) {
	return m.waitView(ctx, id, waitSecs, principal, admin, func(j *job) JobView {
		return m.tailViewLocked(j, tailBytes)
	})
}

func (m *JobManager) waitView(ctx context.Context, id string, waitSecs int, principal string, admin bool, render func(*job) JobView) (JobView, error) {
	if waitSecs < 0 {
		waitSecs = 0
	}
	if waitSecs > 45 {
		waitSecs = 45
	}
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return JobView{}, ErrJobNotFound
	}
	if !admin && j.spec.Principal != principal {
		m.mu.Unlock()
		return JobView{}, ErrUnauthorized
	}
	if IsTerminalStatus(j.status) || waitSecs == 0 {
		v := render(j)
		m.mu.Unlock()
		return v, nil
	}
	deadline := time.Now().Add(time.Duration(waitSecs) * time.Second)
	for {
		ch := j.changed
		m.mu.Unlock()
		rem := time.Until(deadline)
		if rem <= 0 {
			m.mu.Lock()
			v := render(j)
			m.mu.Unlock()
			return v, nil
		}
		timer := time.NewTimer(rem)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			m.mu.Lock()
			v := render(j)
			m.mu.Unlock()
			return v, nil
		}
		m.mu.Lock()
		if IsTerminalStatus(j.status) {
			v := render(j)
			m.mu.Unlock()
			return v, nil
		}
	}
}

// GetTail returns a job snapshot plus a tail page computed against the latest
// end offset (UTF-8 rune aligned) at the time of the call.
func (m *JobManager) GetTail(id string, tailBytes int, principal string, admin bool) (JobView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	j, err := m.lookupLocked(id, principal, admin)
	if err != nil {
		return JobView{}, err
	}
	return m.tailViewLocked(j, tailBytes), nil
}

func (m *JobManager) tailViewLocked(j *job, tailBytes int) JobView {
	now := m.now()
	return JobView{
		Job:  m.jobDTOLocked(j, now),
		Page: j.out.tailPage(tailBytes),
	}
}

// JobListFilter combines optional filters for job.list. Principal isolation is
// always applied first, then these filters, then Limit.
type JobListFilter struct {
	Limit  int
	Cwd    string
	Tool   string
	Status string
	Since  time.Time
}

// ListFiltered returns recent jobs newest-first after principal isolation and
// combined filtering, then applies the limit.
func (m *JobManager) ListFiltered(filter JobListFilter, principal string, admin bool) []JobDTO {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	wantCwd := strings.TrimSpace(filter.Cwd)
	wantCwdCanon := ""
	if wantCwd != "" {
		wantCwdCanon = canonicalLower(wantCwd)
	}
	wantTool := strings.TrimSpace(filter.Tool)
	wantStatus := strings.TrimSpace(filter.Status)
	out := make([]JobDTO, 0, limit)
	now := m.now()
	for i := len(m.order) - 1; i >= 0 && len(out) < limit; i-- {
		j := m.jobs[m.order[i]]
		if j == nil {
			continue
		}
		// Principal isolation always comes first.
		if !admin && j.spec.Principal != principal {
			continue
		}
		if wantCwdCanon != "" && !jobMatchesCwd(j, wantCwdCanon) {
			continue
		}
		if wantTool != "" && !jobMatchesTool(j, wantTool) {
			continue
		}
		if wantStatus != "" && j.status != wantStatus {
			continue
		}
		if !filter.Since.IsZero() && j.createdAt.Before(filter.Since) {
			continue
		}
		out = append(out, m.jobDTOLocked(j, now))
	}
	return out
}

func jobMatchesCwd(j *job, wantCanonical string) bool {
	if j.spec.Cwd != "" && canonicalLower(j.spec.Cwd) == wantCanonical {
		return true
	}
	if req := strings.TrimSpace(j.spec.CwdRequested); req != "" && canonicalLower(req) == wantCanonical {
		return true
	}
	return false
}

func jobMatchesTool(j *job, want string) bool {
	if j.spec.Tool == want {
		return true
	}
	return j.spec.Server != "" && j.spec.Server == want
}

// List returns recent jobs newest-first. Non-admin callers only see their own
// principal's jobs.
func (m *JobManager) List(limit int, principal string, admin bool) []JobDTO {
	return m.ListFiltered(JobListFilter{Limit: limit}, principal, admin)
}

// ValidJobStatus reports whether status is a job lifecycle status accepted by
// job.list filtering.
func ValidJobStatus(status string) bool {
	switch status {
	case StatusPendingReview, StatusQueued, StatusRunning, StatusCompleted, StatusFailed, StatusTimeout, StatusRejected, StatusCancelled, StatusExpired:
		return true
	}
	return false
}

// ParseJobSince parses a --since filter value: an RFC3339 timestamp, a
// YYYY-MM-DD date, a Unix timestamp in seconds, or a relative duration such as
// "30m", "2h" or "1d" measured backwards from now.
func ParseJobSince(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < 0 {
			return time.Time{}, fmt.Errorf("invalid since value %q: timestamp must not be negative", raw)
		}
		return time.Unix(n, 0), nil
	}
	if strings.HasSuffix(s, "d") && len(s) > 1 {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil {
			if n < 0 {
				return time.Time{}, fmt.Errorf("invalid since value %q: duration must not be negative", raw)
			}
			return now.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return time.Time{}, fmt.Errorf("invalid since value %q: duration must not be negative", raw)
		}
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("invalid since value %q: use an RFC3339 timestamp or a duration like 30m/2h/1d", raw)
}

// JobIDFromIdempotencyKey deterministically maps a caller-supplied idempotency
// key to the existing 32-char lowercase hex job_id space, so retries reuse the
// same job ledger entry instead of a second table. Empty keys are rejected.
func JobIDFromIdempotencyKey(key string) (string, error) {
	k := strings.TrimSpace(key)
	if k == "" {
		return "", errors.New("idempotency key must not be empty")
	}
	if len(k) > 256 {
		return "", errors.New("idempotency key is too long (max 256 bytes)")
	}
	sum := sha256.Sum256([]byte("gemini-bridge-idempotency-key:" + k))
	return hex.EncodeToString(sum[:16]), nil
}

// Counts returns pending_review, queued, running and total job counts.
func (m *JobManager) Counts() (pendingReview, queued, running, total int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		switch j.status {
		case StatusPendingReview:
			pendingReview++
		case StatusQueued:
			queued++
		case StatusRunning:
			running++
		}
	}
	return pendingReview, queued, running, len(m.jobs)
}

// PausePending rejects all pending_review and queued jobs (used when the
// gateway is paused). Running jobs are left untouched.
func (m *JobManager) PausePending() []JobDTO {
	m.mu.Lock()
	now := m.now()
	var finished []*job
	for _, id := range m.order {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		if j.status == StatusPendingReview || j.status == StatusQueued {
			if j.reviewTimer != nil {
				j.reviewTimer.Stop()
				j.reviewTimer = nil
			}
			m.waiting--
			j.status = StatusRejected
			j.errorCode = ErrCodePaused
			j.errorMsg = "gateway paused"
			j.finishedAt = now
			j.notifyLocked()
			j.closeDoneLocked()
			finished = append(finished, j)
		}
	}
	if m.waiting < 0 {
		m.waiting = 0
	}
	kept := m.ready[:0]
	for _, j := range m.ready {
		if j.status == StatusQueued {
			kept = append(kept, j)
		}
	}
	m.ready = kept
	m.pruneLocked()
	out := make([]JobDTO, 0, len(finished))
	for _, j := range finished {
		out = append(out, m.jobDTOLocked(j, now))
	}
	m.mu.Unlock()
	for _, j := range finished {
		m.fireDone(j)
	}
	return out
}

// Close cancels running jobs and releases all waiting jobs. It waits up to 5s
// for runner goroutines to finish.
func (m *JobManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	now := m.now()
	var cancels []context.CancelFunc
	for _, j := range m.jobs {
		if j.reviewTimer != nil {
			j.reviewTimer.Stop()
			j.reviewTimer = nil
		}
		if IsTerminalStatus(j.status) {
			continue
		}
		if j.status == StatusRunning {
			j.cancelRequested = true
			if j.cancelFn != nil {
				cancels = append(cancels, j.cancelFn)
			}
			continue
		}
		m.waiting--
		j.status = StatusCancelled
		j.errorCode = ErrCodeCancelled
		j.errorMsg = "service stopped"
		j.finishedAt = now
		j.notifyLocked()
		j.closeDoneLocked()
	}
	m.waiting = 0
	m.ready = nil
	m.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}
