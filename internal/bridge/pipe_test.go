//go:build windows

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPipeDataPlaneAndAdminPlane(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
	})
	installDir := filepath.Join(filepath.Dir(configPath), "install")
	fv := &FakeVerifier{}
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, verifier: fv})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	if _, err := svc.AddTool(ToolAddRequest{ID: "testbin", Executable: os.Args[0], SingleCommand: true}); err != nil {
		t.Fatalf("add tool: %v", err)
	}
	if err := svc.SetToolPolicy("testbin", nil, PolicyAllow); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetToolEnabled("testbin", true); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	pipeName := svc.PipeName()
	token := svc.currentDataToken()
	exchange := func(pipe string, req ClientRequest, timeout time.Duration) *ProtocolResponse {
		t.Helper()
		raw, xerr := ExchangePipe(pipe, req, timeout)
		if xerr != nil {
			t.Fatalf("exchange %s: %v", req.Action, xerr)
		}
		resp, derr := DecodeProtocolResponse(raw)
		if derr != nil {
			t.Fatalf("decode %s: %v (%s)", req.Action, derr, string(raw))
		}
		return resp
	}

	h := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "health", APIKey: token}, 20*time.Second)
	if !h.OK || h.Status != StatusOK || h.Health == nil || !h.Health.Armed || h.Health.PipeName != pipeName {
		t.Fatalf("health: %+v", h)
	}
	if u := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "health", APIKey: "wrong"}, 20*time.Second); u.OK || u.Status != StatusUnauthorized || u.ErrorCode != ErrCodeUnauthorized {
		t.Fatalf("unauthorized: %+v", u)
	}
	if svc.AuthStatus().Stats.BlockedCount < 1 {
		t.Fatal("auth failure not recorded in stats")
	}
	// Peer verifier rejection blocks the data plane before auth.
	fv.mu.Lock()
	fv.DataErr = errors.New("unexpected image")
	fv.mu.Unlock()
	pr := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "health", APIKey: token}, 20*time.Second)
	if pr.OK || pr.Status != StatusUnauthorized || !strings.Contains(pr.Error, "peer verification failed") {
		t.Fatalf("peer rejection: %+v", pr)
	}
	fv.mu.Lock()
	fv.DataErr = nil
	fv.mu.Unlock()
	if fv.DataCalls < 3 {
		t.Fatalf("data verifier calls=%d", fv.DataCalls)
	}
	// If the peer verifier fails no request is processed; with it restored, list works.
	l := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "list", APIKey: token}, 20*time.Second)
	if !l.OK || len(l.Tools) != 1 || l.Tools[0].ID != "testbin" {
		t.Fatalf("list: %+v", l)
	}
	// Real CLI execution through the pipe (submit -> job.wait -> terminal).
	argv := []string{"-test.run=^TestCLIHelperProcess$", "--", "echo", "hello-pipe"}
	submit := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "run", APIKey: token, JobID: jid(1), Tool: "testbin", Argv: argv, Cwd: root, Session: "s"}, 60*time.Second)
	if submit.JobID != jid(1) || submit.Terminal && submit.Status != StatusCompleted {
		t.Fatalf("submit: %+v", submit)
	}
	resp := submit
	var out strings.Builder
	out.WriteString(resp.Stdout)
	for i := 0; i < 100 && !resp.Terminal; i++ {
		resp = exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.wait", APIKey: token, JobID: jid(1), Offset: resp.NextOffset, WaitSecs: 5}, 60*time.Second)
		out.WriteString(resp.Stdout)
	}
	if !resp.Terminal || resp.Status != StatusCompleted || resp.ExitCode == nil || *resp.ExitCode != 0 {
		t.Fatalf("run result: %+v", resp)
	}
	if !strings.Contains(out.String(), "hello-pipe") {
		t.Fatalf("run stdout=%q", out.String())
	}
	if len(resp.Next) != 0 {
		t.Fatalf("terminal response must not include next commands: %v", resp.Next)
	}
	// job.status at offset 0 still returns buffered output.
	st := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.status", APIKey: token, JobID: jid(1)}, 5*time.Second)
	if !st.OK || st.Status != StatusCompleted || !strings.Contains(st.Stdout, "hello-pipe") {
		t.Fatalf("job.status: %+v", st)
	}
	jl := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.list", APIKey: token}, 5*time.Second)
	if !jl.OK || len(jl.Jobs) != 1 || jl.Jobs[0].ID != jid(1) {
		t.Fatalf("job.list: %+v", jl)
	}
	jc := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.cancel", APIKey: token, JobID: jid(1)}, 5*time.Second)
	if !jc.OK || jc.Status != StatusCompleted || len(jc.Next) != 0 {
		t.Fatalf("job.cancel completed: %+v", jc)
	}
	nf := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.status", APIKey: token, JobID: jid(99)}, 5*time.Second)
	if nf.OK || nf.Status != StatusExpired || nf.ErrorCode != ErrCodeJobNotFound {
		t.Fatalf("job not found: %+v", nf)
	}

	// Pause: every data-plane request is rejected with paused (exit 22).
	if err := svc.SetArmed(false); err != nil {
		t.Fatal(err)
	}
	paused := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "health", APIKey: token}, 5*time.Second)
	if paused.OK || paused.Status != StatusRejected || paused.ErrorCode != ErrCodePaused {
		t.Fatalf("paused health: %+v", paused)
	}
	if code := ExitCodeForResponse("health", paused.Status, paused.ExitCode, paused.ErrorCode); code != ExitRejected {
		t.Fatalf("paused exit code=%d", code)
	}
	pj := exchange(pipeName, ClientRequest{Version: ProtocolVersion, Action: "job.status", APIKey: token, JobID: jid(1)}, 5*time.Second)
	if pj.Status != StatusRejected || pj.ErrorCode != ErrCodePaused {
		t.Fatalf("paused job.status: %+v", pj)
	}

	// Admin plane.
	adminPipe := svc.AdminPipeName()
	adminTok := svc.adminToken
	adminCall := func(action, tok string) *AdminResponse {
		t.Helper()
		raw, xerr := ExchangePipe(adminPipe, map[string]any{"version": ProtocolVersion, "action": action, "api_key": tok}, 5*time.Second)
		if xerr != nil {
			t.Fatalf("admin exchange %s: %v", action, xerr)
		}
		var resp AdminResponse
		if jerr := json.Unmarshal(raw, &resp); jerr != nil {
			t.Fatalf("admin decode: %v (%s)", jerr, string(raw))
		}
		return &resp
	}
	if bad := adminCall("status", "wrong"); bad.OK || bad.ErrorCode != ErrCodeUnauthorized {
		t.Fatalf("admin wrong token: %+v", bad)
	}
	if cross := adminCall("status", token); cross.OK || cross.ErrorCode != ErrCodeUnauthorized {
		t.Fatalf("data token on admin pipe: %+v", cross)
	}
	fv.mu.Lock()
	fv.AdminErr = errors.New("not an admin peer")
	fv.mu.Unlock()
	if badPeer := adminCall("status", adminTok); badPeer.OK || badPeer.ErrorCode != ErrCodeUnauthorized {
		t.Fatalf("admin peer rejection: %+v", badPeer)
	}
	fv.mu.Lock()
	fv.AdminErr = nil
	fv.mu.Unlock()
	stt := adminCall("status", adminTok)
	if !stt.OK || stt.Status == nil || stt.Status.Armed {
		t.Fatalf("admin status: %+v", stt)
	}
	armed := adminCall("arm", adminTok)
	if !armed.OK || armed.Status == nil || !armed.Status.Armed {
		t.Fatalf("admin arm: %+v", armed)
	}
	// AdminClient (used by gbctl) reads the token from the secret store.
	ac, err := NewAdminClient(configPath)
	if err != nil {
		t.Fatalf("admin client: %v", err)
	}
	if resp, cerr := ac.Call("tool.list", nil, 5*time.Second); cerr != nil || !resp.OK || len(resp.Tools) != 1 {
		t.Fatalf("admin client tool.list: err=%v resp=%+v", cerr, resp)
	}
	// Single-writer config lock blocks offline access while running.
	if _, lerr := AcquireConfigLock(configPath, 150*time.Millisecond); lerr == nil {
		t.Fatal("config lock must be held while service is running")
	}
	// Shutdown via admin pipe closes both pipes.
	sd, err := ac.Call("shutdown", nil, 5*time.Second)
	if err != nil || !sd.OK {
		t.Fatalf("shutdown: err=%v resp=%+v", err, sd)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		conn, derr := DialPipe(adminPipe, 100*time.Millisecond)
		if derr != nil {
			break
		}
		_ = conn.Close()
		time.Sleep(50 * time.Millisecond)
	}
	if conn, derr := DialPipe(adminPipe, 200*time.Millisecond); derr == nil {
		_ = conn.Close()
		t.Fatal("admin pipe still open after shutdown")
	}
	// Offline Open works after the service stops (lock released).
	off, oerr := Open(Options{ConfigPath: configPath, InstallDir: installDir, LockConfig: true, verifier: &FakeVerifier{}})
	if oerr != nil {
		t.Fatalf("offline open after stop: %v", oerr)
	}
	defer off.Close()
	// Offline admin action path (same Service code as the admin pipe).
	res := off.ExecuteAdminAction("workspace.list", nil)
	if !res.OK || res.Workspace == nil || len(res.Workspace.Roots) != 1 {
		t.Fatalf("offline workspace.list: %+v", res)
	}
}

func TestDataProtocolValidation(t *testing.T) {
	e := newPolicyEnv(t)
	token := e.svc.currentDataToken()
	call := func(raw string) *ProtocolResponse {
		return e.svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(raw))
	}
	cases := []struct {
		name string
		raw  string
		code string
	}{
		{"empty", ``, ErrCodeInvalidRequest},
		{"not object", `[]`, ErrCodeInvalidRequest},
		{"unknown field", fmt.Sprintf(`{"version":2,"action":"health","api_key":%q,"extra":1}`, token), ErrCodeInvalidRequest},
		{"duplicate field", fmt.Sprintf(`{"version":2,"action":"health","action":"list","api_key":%q}`, token), ErrCodeInvalidRequest},
		{"version 1", fmt.Sprintf(`{"version":1,"action":"health","api_key":%q}`, token), ErrCodeUnsupportedVersion},
		{"missing version", fmt.Sprintf(`{"action":"health","api_key":%q}`, token), ErrCodeUnsupportedVersion},
		{"legacy exec", fmt.Sprintf(`{"version":2,"action":"exec","api_key":%q}`, token), ErrCodeUnknownAction},
		{"unknown action", fmt.Sprintf(`{"version":2,"action":"frobnicate","api_key":%q}`, token), ErrCodeUnknownAction},
		{"bad job id", fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":"xyz","tool":"gh","cwd":%q}`, token, e.root), ErrCodeInvalidRequest},
		{"uppercase job id", fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":%q,"tool":"gh","cwd":%q}`, token, strings.ToUpper("abcdef0123456789abcdef0123456789"), e.root), ErrCodeInvalidRequest},
		{"bad tool id", fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":%q,"tool":"bad tool","cwd":%q}`, token, jid(1), e.root), ErrCodeInvalidRequest},
		{"argv wrong type", fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":%q,"tool":"gh","argv":"x","cwd":%q}`, token, jid(1), e.root), ErrCodeInvalidRequest},
		{"args not object", fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"srv","tool":"t","arguments":[1],"cwd":%q}`, token, jid(1), e.root), ErrCodeInvalidRequest},
		{"dup args field", fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"srv","tool":"t","arguments":{"a":1,"a":2},"cwd":%q}`, token, jid(1), e.root), ErrCodeInvalidRequest},
		{"wait too large", fmt.Sprintf(`{"version":2,"action":"job.wait","api_key":%q,"job_id":%q,"wait_secs":46}`, token, jid(1)), ErrCodeInvalidRequest},
		{"negative offset", fmt.Sprintf(`{"version":2,"action":"job.status","api_key":%q,"job_id":%q,"offset":-1}`, token, jid(1)), ErrCodeInvalidRequest},
		{"missing api key", `{"version":2,"action":"health"}`, ErrCodeUnauthorized},
		{"unknown job field", fmt.Sprintf(`{"version":2,"action":"job.cancel","api_key":%q,"job_id":%q,"wait_secs":1}`, token, jid(1)), ErrCodeInvalidRequest},
	}
	for _, tc := range cases {
		resp := call(tc.raw)
		if resp.OK || resp.ErrorCode != tc.code {
			t.Fatalf("%s: got status=%s code=%q err=%q, want code=%s", tc.name, resp.Status, resp.ErrorCode, resp.Error, tc.code)
		}
		if !resp.Terminal {
			t.Fatalf("%s: must be terminal", tc.name)
		}
	}
	if resp := call(fmt.Sprintf(`{"version":2,"action":"health","api_key":%q}`, token)); !resp.OK {
		t.Fatalf("valid health failed: %+v", resp)
	}
	// Exit code mapping table.
	if got := ExitCodeForResponse("health", StatusInvalid, nil, ErrCodeInvalidRequest); got != ExitUsage {
		t.Fatalf("usage exit=%d", got)
	}
	if got := ExitCodeForResponse("health", StatusUnauthorized, nil, ErrCodeUnauthorized); got != ExitUnauthorized {
		t.Fatalf("unauthorized exit=%d", got)
	}
	if got := ExitCodeForResponse("health", StatusRejected, nil, ErrCodePaused); got != ExitRejected {
		t.Fatalf("paused exit=%d", got)
	}
	if got := ExitCodeForResponse("run", StatusPendingReview, nil, ""); got != ExitPendingReview {
		t.Fatalf("pending exit=%d", got)
	}
	if got := ExitCodeForResponse("run", StatusRunning, nil, ""); got != ExitRunning {
		t.Fatalf("running exit=%d", got)
	}
	if got := ExitCodeForResponse("run", StatusTimeout, nil, ErrCodeExecutionTimeout); got != ExitTimeout {
		t.Fatalf("timeout exit=%d", got)
	}
	if got := ExitCodeForResponse("run", StatusCancelled, nil, ErrCodeCancelled); got != ExitCancelled {
		t.Fatalf("cancelled exit=%d", got)
	}
	if got := ExitCodeForResponse("job.status", StatusExpired, nil, ErrCodeJobNotFound); got != ExitExpired {
		t.Fatalf("expired exit=%d", got)
	}
	if got := ExitCodeForResponse("run", StatusConflict, nil, ErrCodeCapacityExceeded); got != ExitConflict {
		t.Fatalf("capacity exit=%d", got)
	}
	// Native tool exit codes in the reserved range map to 1 while JSON keeps the real value.
	reserved := 21
	if got := ExitCodeForResponse("run", StatusFailed, &reserved, ""); got != ExitFailed {
		t.Fatalf("reserved native exit should map to 1, got %d", got)
	}
	normal := 3
	if got := ExitCodeForResponse("run", StatusFailed, &normal, ""); got != 3 {
		t.Fatalf("native exit 3 should be preserved, got %d", got)
	}
}

func mustIdent(t *testing.T, p string) string {
	t.Helper()
	id, err := FileIdentity(p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPeerVerifierBranches(t *testing.T) {
	exe := writeFakeExe(t, "gb.exe", "gb-binary-1")
	ident := mustIdent(t, exe)
	exe2 := writeFakeExe(t, "gb2.exe", "gb-binary-2")
	ident2 := mustIdent(t, exe2)
	other := writeFakeExe(t, "other.exe", "other-binary")
	userSID := "S-1-5-21-1000"
	newVerifier := func(clients []AuthClient, sid string) *windowsPeerVerifier {
		v := &windowsPeerVerifier{
			expectedClients: map[string]string{},
			expectedUserSID: sid,
			identityFn:      FileIdentity,
		}
		for _, cl := range clients {
			if p := normalizePeerPath(cl.Path); p != "" {
				v.expectedClients[strings.ToLower(p)] = cl.Identity
			}
		}
		return v
	}
	queryFor := func(v *windowsPeerVerifier, pid uint32, img, sid string, isAC bool, qerr error) {
		v.query = func(handle uintptr) (uint32, string, string, bool, error) {
			return pid, img, sid, isAC, qerr
		}
	}
	v := newVerifier([]AuthClient{{Path: exe, Identity: ident}, {Path: exe2, Identity: ident2}}, userSID)
	// Both explicitly registered slots are accepted.
	for _, img := range []string{exe, exe2} {
		queryFor(v, 1234, img, userSID, true, nil)
		if peer, err := v.VerifyData(1); err != nil || peer.PID != 1234 {
			t.Fatalf("data success %s: peer=%+v err=%v", img, peer, err)
		}
	}
	// Unregistered image path is rejected.
	queryFor(v, 1234, other, userSID, true, nil)
	if _, err := v.VerifyData(1); !errors.Is(err, ErrPeerRejected) || !strings.Contains(err.Error(), "registered") {
		t.Fatalf("unregistered image: %v", err)
	}
	// Wrong or empty peer user SID is rejected (token UserSID is authoritative).
	queryFor(v, 1234, exe, "S-1-5-21-9999", true, nil)
	if _, err := v.VerifyData(1); !errors.Is(err, ErrPeerRejected) || !strings.Contains(err.Error(), "user mismatch") {
		t.Fatalf("wrong user SID: %v", err)
	}
	queryFor(v, 1234, exe, "", true, nil)
	if _, err := v.VerifyData(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("empty actual SID: %v", err)
	}
	// Missing expected user SID fails closed.
	vNoSID := newVerifier([]AuthClient{{Path: exe, Identity: ident}}, "")
	queryFor(vNoSID, 1234, exe, userSID, true, nil)
	if _, err := vNoSID.VerifyData(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("empty expected SID: %v", err)
	}
	// Missing recorded identity fails closed instead of skipping hash checks.
	vNoIdent := newVerifier([]AuthClient{{Path: exe, Identity: ""}}, userSID)
	queryFor(vNoIdent, 1234, exe, userSID, true, nil)
	if _, err := vNoIdent.VerifyData(1); !errors.Is(err, ErrPeerRejected) || !strings.Contains(err.Error(), "identity is not recorded") {
		t.Fatalf("empty recorded identity: %v", err)
	}
	// No registered slot at all fails closed.
	vNone := newVerifier(nil, userSID)
	queryFor(vNone, 1234, exe, userSID, true, nil)
	if _, err := vNone.VerifyData(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("no registered slot: %v", err)
	}
	// Query error and empty image are rejected.
	queryFor(v, 1234, exe, userSID, true, errors.New("process gone"))
	if _, err := v.VerifyData(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("query error: %v", err)
	}
	queryFor(v, 1234, "", userSID, true, nil)
	if _, err := v.VerifyData(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("empty image: %v", err)
	}
	// Changed image identity is rejected.
	v2 := newVerifier([]AuthClient{{Path: exe, Identity: mustIdent(t, other)}}, userSID)
	queryFor(v2, 7, exe, userSID, false, nil)
	if _, err := v2.VerifyData(1); !errors.Is(err, ErrPeerRejected) || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("identity changed: %v", err)
	}
	// Admin verification.
	queryFor(v, 99, exe, userSID, false, nil)
	if peer, err := v.VerifyAdmin(1); err != nil || peer.PID != 99 {
		t.Fatalf("admin success: peer=%+v err=%v", peer, err)
	}
	queryFor(v, 99, exe, userSID, true, nil)
	if _, err := v.VerifyAdmin(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("admin appcontainer: %v", err)
	}
	queryFor(v, 99, exe, "S-1-5-21-9999", false, nil)
	if _, err := v.VerifyAdmin(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("admin wrong user: %v", err)
	}
	queryFor(v, 99, exe, userSID, false, errors.New("gone"))
	if _, err := v.VerifyAdmin(1); !errors.Is(err, ErrPeerRejected) {
		t.Fatalf("admin query error: %v", err)
	}
	// SDDL policy invariants.
	dataSDDL := DataPipeSDDL(userSID)
	if !strings.Contains(dataSDDL, "GRGW;;;"+AppContainerPackagesSID) || strings.Contains(dataSDDL, "GA;;;"+AppContainerPackagesSID) {
		t.Fatalf("data pipe SDDL: %s", dataSDDL)
	}
	if !strings.Contains(dataSDDL, userSID) {
		t.Fatalf("data pipe SDDL missing user: %s", dataSDDL)
	}
	adminSDDL := AdminPipeSDDL(userSID)
	if strings.Contains(adminSDDL, AppContainerPackagesSID) || !strings.Contains(adminSDDL, userSID) {
		t.Fatalf("admin pipe SDDL: %s", adminSDDL)
	}
	if !strings.Contains(TokenFileSDDL(userSID), "GR;;;"+AppContainerPackagesSID) {
		t.Fatalf("token SDDL: %s", TokenFileSDDL(userSID))
	}
	if !strings.Contains(ClientExeSDDL(userSID), "GRGX;;;"+AppContainerPackagesSID) {
		t.Fatalf("exe SDDL: %s", ClientExeSDDL(userSID))
	}
	// The real current user SID resolves on Windows.
	if sid, err := currentUserSID(); err != nil || !strings.HasPrefix(sid, "S-1-") {
		t.Fatalf("currentUserSID: sid=%q err=%v", sid, err)
	}
}

func TestAdminOfflineFallbackMutations(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	root := t.TempDir()
	installDir := filepath.Join(dir, "install")
	// No service running: gbctl-style offline fallback uses the same Service code.
	off, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, LockConfig: true, verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("offline open: %v", err)
	}
	if res := off.ExecuteAdminAction("workspace.add", &AdminParams{Dir: root}); !res.OK {
		t.Fatalf("offline workspace.add: %+v", res)
	}
	if res := off.ExecuteAdminAction("workspace.set-default", &AdminParams{Dir: root}); !res.OK {
		t.Fatalf("offline set-default: %+v", res)
	}
	exe := writeFakeExe(t, "cli.exe", "offline-cli")
	if res := off.ExecuteAdminAction("tool.add", &AdminParams{ID: "cli", Executable: exe, Preset: ""}); !res.OK {
		t.Fatalf("offline tool.add: %+v", res)
	}
	if res := off.ExecuteAdminAction("tool.set-policy", &AdminParams{ID: "cli", Path: []string{"sub"}, Policy: PolicyReview}); res.OK {
		// "sub" is unknown for a tool without preset/manual commands -> must fail
		t.Fatalf("unknown path should be rejected: %+v", res)
	}
	if res := off.ExecuteAdminAction("tool.manual-add", &AdminParams{ID: "cli", Path: []string{"sub"}}); !res.OK {
		t.Fatalf("offline manual-add: %+v", res)
	}
	if res := off.ExecuteAdminAction("tool.set-policy", &AdminParams{ID: "cli", Path: []string{"sub"}, Policy: PolicyReview}); !res.OK {
		t.Fatalf("offline set-policy: %+v", res)
	}
	if res := off.ExecuteAdminAction("tool.enable", &AdminParams{ID: "cli"}); !res.OK {
		t.Fatalf("offline tool.enable: %+v", res)
	}
	if res := off.ExecuteAdminAction("arm", nil); !res.OK || res.Status == nil || !res.Status.Armed {
		t.Fatalf("offline arm: %+v", res)
	}
	off.Close()
	// Reload with a fresh offline session and verify persistence.
	off2, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, LockConfig: true, verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("second offline open: %v", err)
	}
	defer off2.Close()
	snap := off2.Snapshot()
	if !snap.Armed || len(snap.Tools) != 1 || !snap.Tools[0].Enabled || len(snap.Workspace.Roots) != 1 || snap.Workspace.Default == "" {
		t.Fatalf("persisted snapshot: %+v", snap)
	}
}
