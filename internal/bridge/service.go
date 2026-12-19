package bridge

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Options configures Service construction.
type Options struct {
	ConfigPath  string
	StartHidden bool
	InstallDir  string
	LockConfig  bool
	// verifier is intentionally unexported: production builds cannot disable
	// the Windows PID/image verifier through configuration.
	verifier PeerVerifier
}

// ToolAddRequest describes a new CLI tool registration.
type ToolAddRequest struct {
	ID             string
	Executable     string
	Preset         string
	SingleCommand  bool
	TimeoutSecs    int
	ManualCommands [][]string
	DenyFlags      []string
}

// MCPAddRequest describes a new MCP server registration.
type MCPAddRequest struct {
	ID          string
	Transport   string
	Executable  string
	Args        []string
	URL         string
	EnvRefs     map[string]string
	HeadersRefs map[string]string
}

type cachedIdent struct {
	size    int64
	modTime time.Time
	ident   string
}

// Service is the gateway core shared by the desktop UI, admin pipe and gbctl.
type Service struct {
	opts       Options
	configPath string
	installDir string
	secretDir  string
	secrets    SecretStore
	faultMsg   string

	mu         sync.Mutex
	cfg        *Config
	dataToken  string
	adminToken string
	verifier   PeerVerifier
	hooks      Hooks
	authStats  AuthStats
	audit      []AuditEntry
	started    bool
	stopped    bool
	gbSource   string // test override for install source
	shutdownCh chan struct{}
	shutOnce   sync.Once

	jobs      *JobManager
	mcp       *MCPManager
	helpCache *HelpCache

	identMu    sync.Mutex
	identCache map[string]cachedIdent

	schemaMu    sync.Mutex
	schemaCache map[string]map[string]string // serverID -> tool -> schema hash
	schemaPath  string

	pipeMu     sync.Mutex
	dataPipe   *pipeServer
	adminPipe  *pipeServer
	configLock *configLock
	stopCh     chan struct{}
	stopOnce   sync.Once
}

// Open loads (or initializes/migrates) the config and prepares the core.
// On a fault it returns a non-nil Service with Fault() set plus the error, so
// the desktop UI can display the failure instead of silently recreating state.
func Open(opts Options) (*Service, error) {
	if opts.ConfigPath == "" {
		opts.ConfigPath = DefaultConfigPath()
	}
	if abs, err := filepath.Abs(opts.ConfigPath); err == nil {
		opts.ConfigPath = abs
	}
	configPath := opts.ConfigPath
	configDir := filepath.Dir(configPath)
	s := &Service{
		opts:        opts,
		configPath:  configPath,
		installDir:  opts.InstallDir,
		secretDir:   filepath.Join(configDir, "secrets"),
		shutdownCh:  make(chan struct{}),
		stopCh:      make(chan struct{}),
		identCache:  map[string]cachedIdent{},
		schemaPath:  filepath.Join(configDir, "mcp_cache.json"),
		schemaCache: map[string]map[string]string{},
	}
	if s.installDir == "" {
		s.installDir = DefaultGBInstallDir()
	}
	fail := func(err error) (*Service, error) {
		s.faultMsg = err.Error()
		return s, err
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fail(fmt.Errorf("create config dir: %w", err))
	}
	s.secrets = NewSecretStore(s.secretDir)
	if opts.LockConfig {
		lock, err := AcquireConfigLock(configPath, 10*time.Second)
		if err != nil {
			return fail(err)
		}
		s.configLock = lock
	}
	releaseOnError := func() {
		if s.configLock != nil {
			s.configLock.Release()
			s.configLock = nil
		}
	}
	cfg, _, err := LoadConfigFile(configPath, s.secrets)
	if err != nil {
		releaseOnError()
		return fail(err)
	}
	s.cfg = cfg
	dataTok, _, err := EnsureSecret(s.secrets, cfg.Auth.TokenRef)
	if err != nil {
		releaseOnError()
		return fail(fmt.Errorf("secret store failure for data token: %w", err))
	}
	adminTok, _, err := EnsureSecret(s.secrets, cfg.Auth.AdminTokenRef)
	if err != nil {
		releaseOnError()
		return fail(fmt.Errorf("secret store failure for admin token: %w", err))
	}
	s.dataToken = dataTok
	s.adminToken = adminTok
	if opts.StartHidden && !cfg.StartHidden {
		cp := CloneConfig(cfg)
		cp.StartHidden = true
		if serr := SaveConfig(configPath, cp); serr == nil {
			s.cfg = cp
		}
	}
	s.helpCache = NewHelpCache(filepath.Join(configDir, "help_cache.json"))
	s.schemaCache = loadMCPSchemaCache(s.schemaPath)
	s.jobs = NewJobManager(cfg.Limits, s.runJob, s.revalidateJob)
	s.jobs.SetHooks(func() { s.emitChange() }, func(dto JobDTO) { s.emitReview(dto) }, func(dto JobDTO) { s.emitDone(dto) })
	s.mcp = NewMCPManager()
	s.mcp.SetOnToolsChanged(func(id string) {
		go func() {
			if _, rerr := s.RefreshMCP(id); rerr != nil {
				s.auditAdd("mcp", "list-changed", id, "refresh failed: "+rerr.Error(), "", "")
			}
		}()
	})
	if opts.verifier != nil {
		s.verifier = opts.verifier
	} else {
		s.verifier = newWindowsPeerVerifier(cfg.Auth.Clients)
	}
	return s, nil
}

func (s *Service) faultError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.faultMsg != "" {
		return errors.New(s.faultMsg)
	}
	return errors.New("service is not available")
}

// Fault returns the fatal fault message, if any.
func (s *Service) Fault() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.faultMsg
}

// SetFault records a fatal fault (for example a pipe startup failure) and
// notifies the OnFault hook. The data plane rejects all requests while faulted.
func (s *Service) SetFault(msg string) {
	s.mu.Lock()
	s.faultMsg = msg
	h := s.hooks.OnFault
	s.mu.Unlock()
	if h != nil {
		go h(msg)
	}
	s.emitChange()
}

// ConfigPath returns the resolved config file path.
func (s *Service) ConfigPath() string { return s.configPath }

// InstallDir returns the gb.exe / gb.token deployment directory.
func (s *Service) InstallDir() string { return s.installDir }

// PipeName returns the data-plane pipe name.
func (s *Service) PipeName() string {
	cfg := s.currentConfig()
	if cfg == nil {
		return DefaultPipeName
	}
	return cfg.PipeName
}

// AdminPipeName returns the admin-plane pipe name.
func (s *Service) AdminPipeName() string { return AdminPipeName(s.PipeName()) }

// ShutdownCh is closed when a shutdown was requested via the admin pipe.
func (s *Service) ShutdownCh() <-chan struct{} { return s.shutdownCh }

// RequestShutdown asks the UI to exit and stops the pipes shortly after so the
// admin response can still be delivered.
func (s *Service) RequestShutdown() {
	s.shutOnce.Do(func() { close(s.shutdownCh) })
	go func() {
		time.Sleep(75 * time.Millisecond)
		s.Stop()
	}()
}

func (s *Service) currentConfig() *Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Service) currentDataToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dataToken
}

// SetHooks installs UI callbacks.
func (s *Service) SetHooks(h Hooks) {
	s.mu.Lock()
	s.hooks = h
	s.mu.Unlock()
}

func (s *Service) emitChange() {
	s.mu.Lock()
	h := s.hooks.OnChange
	s.mu.Unlock()
	if h != nil {
		go h()
	}
}

func (s *Service) emitReview(dto JobDTO) {
	s.mu.Lock()
	h := s.hooks.OnReview
	s.mu.Unlock()
	if h != nil {
		h(dto)
	}
	s.emitChange()
}

func (s *Service) emitDone(dto JobDTO) {
	s.mu.Lock()
	h := s.hooks.OnJobDone
	s.mu.Unlock()
	if h != nil {
		h(dto)
	}
	s.emitChange()
}

func (s *Service) onPeerRejected(kind string, err error) {
	msg := err.Error()
	s.recordAuthFailure("PIPE "+kind, "peer")
	s.auditAdd("auth", "peer-rejected", kind, msg, "", "")
	s.mu.Lock()
	h := s.hooks.OnPeerRejected
	s.mu.Unlock()
	if h != nil {
		go h(msg)
	}
}

func (s *Service) recordAuthFailure(label, peer string) {
	s.mu.Lock()
	s.authStats.BlockedCount++
	s.authStats.LastBlockedAt = time.Now().Format("15:04:05")
	s.authStats.LastBlockedPath = label
	s.authStats.LastBlockedPeer = peer
	s.mu.Unlock()
	s.auditAdd("auth", "unauthorized", label, "", "", "")
}

func (s *Service) auditAdd(kind, action, detail, reason, jobID, tool string) {
	e := AuditEntry{
		Time:   time.Now().Format(time.RFC3339),
		Kind:   kind,
		Action: action,
		Detail: detail,
		Reason: reason,
		JobID:  jobID,
		Tool:   tool,
	}
	s.mu.Lock()
	s.audit = append(s.audit, e)
	if len(s.audit) > 200 {
		s.audit = append([]AuditEntry(nil), s.audit[len(s.audit)-200:]...)
	}
	s.mu.Unlock()
}

// ListAudit returns the most recent audit entries newest-first.
func (s *Service) ListAudit(limit int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	n := len(s.audit)
	if n == 0 {
		return []AuditEntry{}
	}
	if n > limit {
		n = limit
	}
	out := make([]AuditEntry, 0, n)
	for i := len(s.audit) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, s.audit[i])
	}
	return out
}

// mutateConfig applies an atomic config change. For tightening actions
// (tighten=true) the in-memory snapshot is updated even if persistence fails so
// the gateway fails closed.
func (s *Service) mutateConfig(fn func(cfg *Config) error, tighten bool) error {
	s.mu.Lock()
	if s.cfg == nil {
		err := errors.New(s.faultMsg)
		if err.Error() == "" {
			err = errors.New("service is not available")
		}
		s.mu.Unlock()
		return err
	}
	next := CloneConfig(s.cfg)
	if err := fn(next); err != nil {
		s.mu.Unlock()
		return err
	}
	next.Version = ConfigVersion
	next.Revision = s.cfg.Revision + 1
	ApplyConfigDefaults(next)
	verr := ValidateConfig(next)
	if !tighten {
		if verr != nil {
			s.mu.Unlock()
			return verr
		}
		if err := SaveConfig(s.configPath, next); err != nil {
			s.mu.Unlock()
			return err
		}
		s.cfg = next
		s.mu.Unlock()
		s.afterConfigChange(next.Limits)
		return nil
	}
	s.cfg = next
	var serr error = verr
	if verr == nil {
		serr = SaveConfig(s.configPath, next)
	}
	s.mu.Unlock()
	if verr == nil {
		s.afterConfigChange(next.Limits)
	}
	return serr
}

func (s *Service) afterConfigChange(l Limits) {
	if s.jobs != nil {
		s.jobs.UpdateLimits(l)
	}
	s.emitChange()
}

func (s *Service) getVerifier() PeerVerifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.verifier
}

func (s *Service) updateVerifierExpected(clients []AuthClient) {
	v := s.getVerifier()
	if wv, ok := v.(*windowsPeerVerifier); ok {
		wv.setExpectedClients(clients)
	}
}

func (s *Service) verifyDataPeer(h uintptr) (PeerIdentity, error) {
	v := s.getVerifier()
	if v == nil {
		return PeerIdentity{}, errors.New("peer verifier unavailable")
	}
	peer, err := v.VerifyData(h)
	if err != nil {
		s.onPeerRejected("data", err)
	}
	return peer, err
}

func (s *Service) verifyAdminPeer(h uintptr) (PeerIdentity, error) {
	v := s.getVerifier()
	if v == nil {
		return PeerIdentity{}, errors.New("peer verifier unavailable")
	}
	peer, err := v.VerifyAdmin(h)
	if err != nil {
		s.onPeerRejected("admin", err)
	}
	return peer, err
}

func (s *Service) verifyDataToken(got string) bool {
	exp := s.currentDataToken()
	if exp == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(exp)) == 1
}

func (s *Service) verifyAdminToken(got string) bool {
	s.mu.Lock()
	exp := s.adminToken
	s.mu.Unlock()
	if exp == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(exp)) == 1
}

// cachedIdentity is used for display-only identity state (hashes are cached
// by size+mtime). Security checks use the uncached FileIdentity.
func (s *Service) cachedIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("not a regular file")
	}
	s.identMu.Lock()
	c, ok := s.identCache[path]
	s.identMu.Unlock()
	if ok && c.size == info.Size() && c.modTime.Equal(info.ModTime()) {
		return c.ident, nil
	}
	id, err := FileIdentity(path)
	if err != nil {
		return "", err
	}
	s.identMu.Lock()
	s.identCache[path] = cachedIdent{size: info.Size(), modTime: info.ModTime(), ident: id}
	s.identMu.Unlock()
	return id, nil
}

// storeIdentity records a freshly computed identity in the stat-keyed cache.
func (s *Service) storeIdentity(path, ident string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	s.identMu.Lock()
	s.identCache[path] = cachedIdent{size: info.Size(), modTime: info.ModTime(), ident: ident}
	s.identMu.Unlock()
}

func (s *Service) identityState(tool ToolConfig) string {
	if tool.ProgramIdentity == "" {
		return "unrecorded"
	}
	id, err := s.cachedIdentity(tool.Executable)
	if err != nil {
		return "missing"
	}
	if id != tool.ProgramIdentity {
		return "changed"
	}
	return "ok"
}

// Start acquires the single-writer config lock and starts both pipe servers.
func (s *Service) Start() error {
	s.mu.Lock()
	if s.faultMsg != "" {
		err := errors.New(s.faultMsg)
		s.mu.Unlock()
		return err
	}
	if s.started {
		s.mu.Unlock()
		return nil
	}
	cfg := s.cfg
	if cfg == nil {
		s.mu.Unlock()
		return errors.New("service is not initialized")
	}
	lock := s.configLock
	s.mu.Unlock()
	if lock == nil {
		l, err := AcquireConfigLock(s.configPath, 10*time.Second)
		if err != nil {
			return fmt.Errorf("acquire config lock (is another instance running?): %w", err)
		}
		s.mu.Lock()
		s.configLock = l
		s.mu.Unlock()
	}
	sid, err := currentUserSID()
	if err != nil {
		s.releaseConfigLock()
		return fmt.Errorf("resolve user SID: %w", err)
	}
	dataDeny := func(msg string) []byte {
		return encodeProtocolResponse(&ProtocolResponse{
			Version: ProtocolVersion, OK: false, Status: StatusUnauthorized, Terminal: true,
			ErrorCode: ErrCodeUnauthorized, Error: "peer verification failed: " + msg,
		})
	}
	adminDeny := func(msg string) []byte {
		return encodeAdminResponse(adminError(ErrCodeUnauthorized, "peer verification failed: "+msg))
	}
	dataPipe := newPipeServer(cfg.PipeName, DataPipeSDDL(sid), s.verifyDataPeer, s.handleDataPipeConn, dataDeny)
	adminPipe := newPipeServer(AdminPipeName(cfg.PipeName), AdminPipeSDDL(sid), s.verifyAdminPeer, s.handleAdminPipeConn, adminDeny)
	if err := dataPipe.Start(); err != nil {
		s.releaseConfigLock()
		return err
	}
	if err := adminPipe.Start(); err != nil {
		dataPipe.Stop()
		s.releaseConfigLock()
		return err
	}
	s.mu.Lock()
	s.dataPipe = dataPipe
	s.adminPipe = adminPipe
	s.started = true
	s.mu.Unlock()
	go s.retentionLoop()
	go s.refreshEnabledMCPOnStart()
	return nil
}

func (s *Service) retentionLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			if s.jobs != nil {
				s.jobs.Prune()
			}
		}
	}
}

func (s *Service) refreshEnabledMCPOnStart() {
	cfg := s.currentConfig()
	if cfg == nil {
		return
	}
	for _, srv := range cfg.MCPServers {
		if !srv.Enabled {
			continue
		}
		select {
		case <-s.stopCh:
			return
		default:
		}
		if _, err := s.RefreshMCP(srv.ID); err != nil {
			s.auditAdd("mcp", "auto-refresh", srv.ID, "failed: "+err.Error(), "", "")
		}
	}
}

func (s *Service) releaseConfigLock() {
	s.mu.Lock()
	lock := s.configLock
	s.configLock = nil
	s.mu.Unlock()
	if lock != nil {
		lock.Release()
	}
}

// Stop closes pipes, cancels running jobs and releases the config lock.
func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		s.mu.Lock()
		dp, ap := s.dataPipe, s.adminPipe
		s.dataPipe, s.adminPipe = nil, nil
		s.started = false
		s.stopped = true
		s.mu.Unlock()
		if dp != nil {
			dp.Stop()
		}
		if ap != nil {
			ap.Stop()
		}
		if s.jobs != nil {
			s.jobs.Close()
		}
		if s.mcp != nil {
			s.mcp.CloseAll()
		}
		s.releaseConfigLock()
	})
}

// Close releases resources (alias of Stop, used for offline management).
func (s *Service) Close() { s.Stop() }

// ---------------------------------------------------------------------------
// Auth / install
// ---------------------------------------------------------------------------

// AuthStatus returns a redacted auth/install snapshot. Legacy single-slot
// fields mirror Clients[0] so older callers and the desk UI keep working.
func (s *Service) AuthStatus() AuthDTO {
	s.mu.Lock()
	cfg := s.cfg
	tok := s.dataToken
	stats := s.authStats
	s.mu.Unlock()
	if cfg == nil {
		return AuthDTO{Stats: stats, TokenMasked: MaskToken(tok), Clients: []AuthClientDTO{}}
	}
	tokenPath := TokenFilePath(s.installDir)
	dto := AuthDTO{
		Strict:              cfg.Auth.Strict,
		TokenRef:            cfg.Auth.TokenRef,
		TokenMasked:         MaskToken(tok),
		TokenPath:           tokenPath,
		ClientIdentityState: "unconfigured",
		Clients:             []AuthClientDTO{},
		Stats:               stats,
	}
	if len(cfg.Auth.Clients) == 0 {
		dto.TokenDeployed = tokenFileMatches(tokenPath, tok)
		return dto
	}
	allTokens := true
	for i, cl := range cfg.Auth.Clients {
		installed, state := s.clientDisplayState(cl)
		slotTokenPath := TokenFilePath(filepath.Dir(cl.Path))
		deployed := tokenFileMatches(slotTokenPath, tok)
		if !deployed {
			allTokens = false
		}
		dto.Clients = append(dto.Clients, AuthClientDTO{
			Path:          cl.Path,
			Identity:      cl.Identity,
			Installed:     installed,
			IdentityState: state,
			TokenPath:     slotTokenPath,
			TokenDeployed: deployed,
		})
		if i == 0 {
			dto.TokenPath = slotTokenPath
			dto.ClientPath = cl.Path
			dto.ClientIdentity = cl.Identity
			dto.ClientInstalled = installed
			dto.ClientIdentityState = state
		}
	}
	dto.TokenDeployed = allTokens
	return dto
}

// clientDisplayState is display-only (cached identity); security checks use
// real-time FileIdentity.
func (s *Service) clientDisplayState(cl AuthClient) (bool, string) {
	id, err := s.cachedIdentity(cl.Path)
	if err != nil {
		return false, "missing"
	}
	switch {
	case cl.Identity == "":
		return true, "unrecorded"
	case id != cl.Identity:
		return true, "changed"
	default:
		return true, "ok"
	}
}

func tokenFileMatches(path, token string) bool {
	if token == "" {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) == token
}

// slotTokenDirs returns the install directories of every registered slot, or
// the fallback install dir when no slot is registered yet.
func slotTokenDirs(cfg *Config, fallback string) []string {
	dirs := make([]string, 0, len(cfg.Auth.Clients))
	seen := map[string]bool{}
	for _, cl := range cfg.Auth.Clients {
		dir := filepath.Clean(filepath.Dir(cl.Path))
		key := strings.ToLower(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		dirs = append(dirs, dir)
	}
	if len(dirs) == 0 && fallback != "" {
		dirs = append(dirs, filepath.Clean(fallback))
	}
	return dirs
}

// syncSlotTokens deploys or removes gb.token in every registered slot. Any
// per-slot failure is collected and reported; partial success is never
// reported as success.
func (s *Service) syncSlotTokens(cfg *Config, token string, strict bool) error {
	registered := len(cfg.Auth.Clients) > 0
	dirs := slotTokenDirs(cfg, s.installDir)
	var failures []string
	for _, dir := range dirs {
		path := TokenFilePath(dir)
		if strict {
			if err := RemoveTokenFile(path); err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", path, err))
			}
			continue
		}
		if registered {
			if _, err := os.Stat(filepath.Join(dir, GBExeName)); err != nil {
				failures = append(failures, fmt.Sprintf("%s: registered slot client missing (%v)", path, err))
				continue
			}
		}
		if err := WriteTokenFile(path, token); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", path, err))
		}
	}
	if len(failures) > 0 {
		verb := "deploy"
		if strict {
			verb = "remove"
		}
		return fmt.Errorf("failed to %s gb.token in %d of %d registered slot(s): %s", verb, len(failures), len(dirs), strings.Join(failures, "; "))
	}
	return nil
}

// RotateToken generates a new data-plane token and deploys it to every
// registered slot when not strict.
func (s *Service) RotateToken() (string, AuthDTO, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return "", AuthDTO{}, s.faultError()
	}
	tok, err := GenerateToken()
	if err != nil {
		return "", AuthDTO{}, err
	}
	s.mu.Lock()
	old := s.dataToken
	s.mu.Unlock()
	if err := s.secrets.Set(cfg.Auth.TokenRef, tok); err != nil {
		return "", AuthDTO{}, fmt.Errorf("store token: %w", err)
	}
	if !cfg.Auth.Strict {
		if werr := s.syncSlotTokens(cfg, tok, false); werr != nil {
			_ = s.secrets.Set(cfg.Auth.TokenRef, old)
			if old != "" {
				_ = s.syncSlotTokens(cfg, old, false)
			}
			return "", AuthDTO{}, fmt.Errorf("deploy rotated token: %w", werr)
		}
	}
	s.mu.Lock()
	s.dataToken = tok
	s.mu.Unlock()
	s.auditAdd("auth", "rotate", "data token rotated", "", "", "")
	return tok, s.AuthStatus(), nil
}

// SetStrict enables/disables strict mode. Enabling rotates the token and
// removes gb.token from every registered slot; disabling redeploys gb.token in
// every registered slot with the current token. Any slot failure is reported.
func (s *Service) SetStrict(strict bool) (string, AuthDTO, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return "", AuthDTO{}, s.faultError()
	}
	if strict {
		if err := s.mutateConfig(func(c *Config) error { c.Auth.Strict = true; return nil }, true); err != nil {
			return "", s.AuthStatus(), err
		}
		tok, _, rerr := s.RotateToken()
		if rerr != nil {
			return "", s.AuthStatus(), rerr
		}
		if derr := s.syncSlotTokens(s.currentConfig(), "", true); derr != nil {
			return tok, s.AuthStatus(), derr
		}
		s.auditAdd("auth", "set-strict", "strict mode enabled; token rotated; gb.token removed from all registered slots", "", "", "")
		return tok, s.AuthStatus(), nil
	}
	if err := s.mutateConfig(func(c *Config) error { c.Auth.Strict = false; return nil }, false); err != nil {
		return "", s.AuthStatus(), err
	}
	s.mu.Lock()
	tok := s.dataToken
	s.mu.Unlock()
	if err := s.syncSlotTokens(s.currentConfig(), tok, false); err != nil {
		return "", s.AuthStatus(), fmt.Errorf("deploy token: %w", err)
	}
	s.auditAdd("auth", "set-strict", "strict mode disabled; gb.token redeployed to all registered slots", "", "", "")
	return "", s.AuthStatus(), nil
}

// resolveInstallSlotDir validates and normalizes an explicit install slot
// directory. Relative paths, wildcards and volume roots are rejected.
func resolveInstallSlotDir(slotDir, fallback string) (string, error) {
	dir := strings.TrimSpace(slotDir)
	if dir == "" {
		dir = strings.TrimSpace(fallback)
	}
	if dir == "" {
		return "", errors.New("install slot directory is empty")
	}
	if strings.ContainsAny(dir, "*?") {
		return "", fmt.Errorf("install slot directory must not contain wildcards: %q", dir)
	}
	if strings.ContainsAny(dir, "<>\"|\x00") {
		return "", fmt.Errorf("install slot directory contains invalid characters: %q", dir)
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("install slot directory must be absolute: %q", dir)
	}
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == dir {
		return "", fmt.Errorf("install slot directory must not be a volume root: %q", dir)
	}
	return dir, nil
}

func sameAuthClientPath(a, b string) bool {
	na, nb := normalizePeerPath(a), normalizePeerPath(b)
	if na == "" || nb == "" {
		return false
	}
	if strings.EqualFold(na, nb) {
		return true
	}
	ra, ea := RealPath(a)
	rb, eb := RealPath(b)
	return ea == nil && eb == nil && strings.EqualFold(ra, rb)
}

func upsertAuthClient(a *AuthConfig, targetExe, ident string) {
	for i := range a.Clients {
		if sameAuthClientPath(a.Clients[i].Path, targetExe) {
			a.Clients[i].Path = targetExe
			a.Clients[i].Identity = ident
			return
		}
	}
	a.Clients = append(a.Clients, AuthClient{Path: targetExe, Identity: ident})
}

// InstallClient installs gb.exe + gb.token into the service install dir and
// records the exact slot path and real-time identity.
func (s *Service) InstallClient(strict bool) (AuthDTO, error) {
	dto, _, err := s.InstallClientSlot(strict, "")
	return dto, err
}

// InstallClientSlot installs/refreshes one explicitly selected gb.exe slot
// (slotDir empty means the service install dir), records the exact absolute
// path and real-time FileIdentity, and keeps every other registered slot. Token
// deployment or removal covers ALL registered slots; any slot failure is
// returned as an error instead of reporting success.
func (s *Service) InstallClientSlot(strict bool, slotDir string) (AuthDTO, string, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return s.AuthStatus(), "", s.faultError()
	}
	src := s.gbSource
	if src == "" {
		var err error
		src, err = ResolveGBSource()
		if err != nil {
			return s.AuthStatus(), "", err
		}
	}
	targetDir, err := resolveInstallSlotDir(slotDir, s.installDir)
	if err != nil {
		return s.AuthStatus(), "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return s.AuthStatus(), "", fmt.Errorf("create install dir %s: %w", targetDir, err)
	}
	canonicalDir := targetDir
	if rp, rerr := RealPath(targetDir); rerr == nil {
		canonicalDir = rp
	}
	targetExe := filepath.Join(canonicalDir, GBExeName)
	ident, err := InstallGBCLIFromTo(src, targetExe)
	if err != nil {
		return s.AuthStatus(), "", err
	}
	s.storeIdentity(targetExe, ident)
	if err := s.mutateConfig(func(c *Config) error {
		upsertAuthClient(&c.Auth, targetExe, ident)
		if strict {
			c.Auth.Strict = true
		}
		return nil
	}, strict); err != nil {
		return s.AuthStatus(), "", err
	}
	current := s.currentConfig()
	s.updateVerifierExpected(current.Auth.Clients)
	s.mu.Lock()
	tok := s.dataToken
	s.mu.Unlock()
	if tok == "" {
		t, _, terr := EnsureSecret(s.secrets, cfg.Auth.TokenRef)
		if terr != nil {
			return s.AuthStatus(), "", terr
		}
		tok = t
		s.mu.Lock()
		s.dataToken = tok
		s.mu.Unlock()
	}
	if strict {
		newTok, gerr := GenerateToken()
		if gerr != nil {
			return s.AuthStatus(), "", gerr
		}
		if serr := s.secrets.Set(cfg.Auth.TokenRef, newTok); serr != nil {
			return s.AuthStatus(), "", serr
		}
		s.mu.Lock()
		s.dataToken = newTok
		s.mu.Unlock()
	}
	if current.Auth.Strict {
		// Strict mode never keeps gb.token on disk: make sure stale files are
		// removed in every registered slot (including a freshly re-installed one).
		if serr := s.syncSlotTokens(current, "", true); serr != nil {
			return s.AuthStatus(), targetExe, serr
		}
	} else {
		if serr := s.syncSlotTokens(current, tok, false); serr != nil {
			return s.AuthStatus(), targetExe, serr
		}
	}
	s.auditAdd("install", "install", targetExe, "", "", "")
	return s.AuthStatus(), targetExe, nil
}

// Doctor audits every registered client slot: real-time gb.exe identity and
// gb.token state. Every failure is reported per slot; it never claims all
// slots are healthy when any check fails.
func (s *Service) Doctor() DoctorDTO {
	report := DoctorDTO{Clients: []DoctorSlotDTO{}}
	cfg := s.currentConfig()
	if cfg == nil {
		report.Issues = append(report.Issues, "service is not available: "+s.Fault())
		return report
	}
	report.Strict = cfg.Auth.Strict
	s.mu.Lock()
	tok := s.dataToken
	s.mu.Unlock()
	if len(cfg.Auth.Clients) == 0 {
		report.Issues = append(report.Issues, "no client slot is registered; run gbctl install (or gbctl install --slot DIR)")
		if report.Strict {
			if _, err := os.Stat(TokenFilePath(s.installDir)); err == nil {
				report.Issues = append(report.Issues, "strict mode enabled but gb.token is still present at "+TokenFilePath(s.installDir))
			}
		}
	}
	for _, cl := range cfg.Auth.Clients {
		dir := filepath.Dir(cl.Path)
		slot := DoctorSlotDTO{
			Path:          cl.Path,
			TokenPath:     TokenFilePath(dir),
			IdentityState: "",
			Issues:        []string{},
		}
		if id, err := FileIdentity(cl.Path); err != nil {
			slot.IdentityState = "missing"
			slot.Issues = append(slot.Issues, fmt.Sprintf("gb.exe missing or unreadable: %v", err))
		} else {
			slot.Installed = true
			switch {
			case cl.Identity == "":
				slot.IdentityState = "unrecorded"
				slot.Issues = append(slot.Issues, "program identity is not recorded; run gbctl install --slot \""+dir+"\"")
			case id != cl.Identity:
				slot.IdentityState = "changed"
				slot.Issues = append(slot.Issues, fmt.Sprintf("program identity changed (recorded %s, actual %s); run gbctl install --slot %q to repair", cl.Identity, id, dir))
			default:
				slot.IdentityState = "ok"
			}
		}
		_, statErr := os.Stat(slot.TokenPath)
		tokenExists := statErr == nil
		switch {
		case cfg.Auth.Strict:
			if tokenExists {
				slot.TokenState = "unexpected"
				slot.Issues = append(slot.Issues, "strict mode enabled but gb.token is still present at "+slot.TokenPath)
			} else {
				slot.TokenState = "absent"
			}
		case !tokenExists:
			slot.TokenState = "missing"
			slot.Issues = append(slot.Issues, "gb.token is missing at "+slot.TokenPath+"; run gbctl auth rotate or gbctl install --slot \""+dir+"\"")
		case !tokenFileMatches(slot.TokenPath, tok):
			slot.TokenState = "stale"
			slot.Issues = append(slot.Issues, "gb.token content does not match the current data token at "+slot.TokenPath+"; run gbctl auth rotate")
		default:
			slot.TokenState = "deployed"
		}
		slot.OK = len(slot.Issues) == 0
		report.Clients = append(report.Clients, slot)
	}
	report.OK = len(report.Issues) == 0
	for _, c := range report.Clients {
		if !c.OK {
			report.OK = false
		}
	}
	return report
}

// SetSecret stores a secret reference used by MCP env/header refs.
func (s *Service) SetSecret(ref, value string) error {
	if !ValidSecretRef(ref) {
		return fmt.Errorf("invalid secret ref %q", ref)
	}
	if strings.TrimSpace(value) == "" {
		return errors.New("secret value must not be empty")
	}
	if s.secrets == nil {
		return errors.New("secret store unavailable")
	}
	if err := s.secrets.Set(ref, value); err != nil {
		return err
	}
	s.auditAdd("secret", "set", ref, "", "", "")
	return nil
}

// ---------------------------------------------------------------------------
// Workspace management
// ---------------------------------------------------------------------------

// AddWorkspaceRoot adds an allowed workspace root (canonical real path).
func (s *Service) AddWorkspaceRoot(dir string) error {
	norm, err := NormalizeWorkspaceInput(dir, true)
	if err != nil {
		return err
	}
	info, err := os.Stat(norm)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("workspace root not found or not a directory: %s", dir)
	}
	real, err := RealPath(norm)
	if err != nil {
		return fmt.Errorf("resolve workspace root: %w", err)
	}
	err = s.mutateConfig(func(c *Config) error {
		for _, r := range c.Workspace.Roots {
			if strings.EqualFold(filepath.Clean(r), filepath.Clean(real)) {
				return fmt.Errorf("workspace root already exists: %s", r)
			}
			if rr, e := RealPath(r); e == nil && strings.EqualFold(rr, real) {
				return fmt.Errorf("workspace root already exists: %s", r)
			}
		}
		c.Workspace.Roots = append(c.Workspace.Roots, real)
		return nil
	}, false)
	if err == nil {
		s.auditAdd("workspace", "add-root", real, "", "", "")
	}
	return err
}

// RemoveWorkspaceRoot removes an allowed root and clears an orphaned default.
func (s *Service) RemoveWorkspaceRoot(dir string) error {
	norm, err := NormalizeWorkspaceInput(dir, true)
	if err != nil {
		return err
	}
	real, rerr := RealPath(norm)
	if rerr != nil {
		real = filepath.Clean(norm)
	}
	err = s.mutateConfig(func(c *Config) error {
		removed := false
		kept := make([]string, 0, len(c.Workspace.Roots))
		for _, r := range c.Workspace.Roots {
			match := strings.EqualFold(filepath.Clean(r), filepath.Clean(norm)) || strings.EqualFold(filepath.Clean(r), filepath.Clean(real))
			if !match {
				if rr, e := RealPath(r); e == nil && strings.EqualFold(rr, filepath.Clean(real)) {
					match = true
				}
			}
			if match {
				removed = true
				continue
			}
			kept = append(kept, r)
		}
		if !removed {
			return fmt.Errorf("workspace root not found: %s", dir)
		}
		c.Workspace.Roots = kept
		if c.Workspace.Default != "" {
			inside := false
			dr, e := RealPath(c.Workspace.Default)
			if e == nil {
				for _, r := range c.Workspace.Roots {
					if rr, e2 := RealPath(r); e2 == nil && PathWithin(rr, dr) {
						inside = true
						break
					}
				}
			}
			if !inside {
				c.Workspace.Default = ""
			}
		}
		return nil
	}, true)
	if err == nil {
		s.auditAdd("workspace", "remove-root", real, "", "", "")
	}
	return err
}

// SetDefaultWorkspace sets the default cwd (must be inside an allowed root).
func (s *Service) SetDefaultWorkspace(dir string) error {
	norm, err := NormalizeWorkspaceInput(dir, true)
	if err != nil {
		return err
	}
	info, err := os.Stat(norm)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("default workspace not found or not a directory: %s", dir)
	}
	real, err := RealPath(norm)
	if err != nil {
		return err
	}
	err = s.mutateConfig(func(c *Config) error {
		inside := false
		for _, r := range c.Workspace.Roots {
			if rr, e := RealPath(r); e == nil && PathWithin(rr, real) {
				inside = true
				break
			}
		}
		if !inside {
			return fmt.Errorf("default workspace must be inside an allowed root")
		}
		c.Workspace.Default = real
		return nil
	}, false)
	if err == nil {
		s.auditAdd("workspace", "set-default", real, "", "", "")
	}
	return err
}

// ---------------------------------------------------------------------------
// CLI tool management
// ---------------------------------------------------------------------------

func normalizeDenyFlags(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, f := range in {
		f = strings.TrimSpace(f)
		if len(f) < 2 || !strings.HasPrefix(f, "-") || strings.ContainsAny(f, " \t\r\n") {
			return nil, fmt.Errorf("invalid deny flag %q", f)
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out, nil
}

// AddTool registers a CLI tool (disabled by default, all candidates deny).
func (s *Service) AddTool(req ToolAddRequest) (ToolDTO, error) {
	if !ValidID(req.ID) {
		return ToolDTO{}, fmt.Errorf("invalid tool id %q", req.ID)
	}
	if !filepath.IsAbs(req.Executable) {
		return ToolDTO{}, fmt.Errorf("executable must be an absolute path")
	}
	exe := filepath.Clean(req.Executable)
	if IsShellWrapperExt(exe) {
		return ToolDTO{}, fmt.Errorf("shell wrapper executables (.cmd/.bat/.ps1) are not supported; register the underlying native executable")
	}
	info, err := os.Stat(exe)
	if err != nil || info.IsDir() {
		return ToolDTO{}, fmt.Errorf("executable not found or not a regular file: %s", exe)
	}
	identity, err := FileIdentity(exe)
	if err != nil {
		return ToolDTO{}, err
	}
	s.storeIdentity(exe, identity)
	if req.TimeoutSecs < 0 || req.TimeoutSecs > 86400 {
		return ToolDTO{}, fmt.Errorf("timeout_secs out of range")
	}
	preset := strings.ToLower(strings.TrimSpace(req.Preset))
	var presetDef Preset
	hasPreset := false
	if preset != "" {
		p, ok := GetPreset(preset)
		if !ok {
			return ToolDTO{}, fmt.Errorf("unknown preset %q", req.Preset)
		}
		presetDef = p
		hasPreset = true
	}
	// Single-command presets always register in single-command mode; callers
	// can never silently downgrade them into a subcommand matcher.
	singleCommand := req.SingleCommand || (hasPreset && presetDef.SingleCommand)
	denyFlags, err := normalizeDenyFlags(req.DenyFlags)
	if err != nil {
		return ToolDTO{}, err
	}
	tool := ToolConfig{
		ID:              req.ID,
		Enabled:         false,
		Executable:      exe,
		Preset:          preset,
		SingleCommand:   singleCommand,
		TimeoutSecs:     req.TimeoutSecs,
		ProgramIdentity: identity,
		Rules:           []RuleConfig{},
		DenyFlags:       denyFlags,
		ManualCommands:  [][]string{},
	}
	for _, m := range req.ManualCommands {
		if !validCommandPath(m, false) {
			return ToolDTO{}, fmt.Errorf("invalid manual command path %v", m)
		}
		if hasPath(tool.ManualCommands, m) {
			continue
		}
		tool.ManualCommands = append(tool.ManualCommands, append([]string{}, m...))
	}
	if tool.SingleCommand {
		tool.Rules = append(tool.Rules, RuleConfig{Path: []string{}, Policy: PolicyDeny})
	} else if hasPreset {
		for _, c := range presetDef.Commands {
			pth := append([]string{}, c...)
			if _, found := findRule(tool.Rules, pth); !found {
				tool.Rules = append(tool.Rules, RuleConfig{Path: pth, Policy: PolicyDeny})
			}
		}
	}
	for _, m := range tool.ManualCommands {
		if _, found := findRule(tool.Rules, m); !found {
			tool.Rules = append(tool.Rules, RuleConfig{Path: append([]string{}, m...), Policy: PolicyDeny})
		}
	}
	err = s.mutateConfig(func(c *Config) error {
		for _, t := range c.Tools {
			if t.ID == req.ID {
				return fmt.Errorf("tool %q already exists", req.ID)
			}
		}
		c.Tools = append(c.Tools, tool)
		return nil
	}, false)
	if err != nil {
		return ToolDTO{}, err
	}
	if !tool.SingleCommand {
		s.discoverRoot(&tool)
	}
	s.auditAdd("tool", "add", req.ID, "preset="+preset, "", req.ID)
	return s.toolDTO(tool), nil
}

func hasPath(list [][]string, path []string) bool {
	key := joinPathKey(path)
	for _, p := range list {
		if joinPathKey(p) == key {
			return true
		}
	}
	return false
}

// RemoveTool unregisters a tool and clears its help cache.
func (s *Service) RemoveTool(id string) error {
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.Tools {
			if c.Tools[i].ID == id {
				c.Tools = append(c.Tools[:i], c.Tools[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("tool %q not found", id)
	}, true)
	if err != nil {
		return err
	}
	s.helpCache.ClearTool(id)
	s.auditAdd("tool", "remove", id, "", "", id)
	return nil
}

// SetToolEnabled enables/disables a tool. Enabling verifies the identity.
func (s *Service) SetToolEnabled(id string, enabled bool) error {
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.Tools {
			t := &c.Tools[i]
			if t.ID != id {
				continue
			}
			if enabled {
				cur, ierr := s.cachedIdentity(t.Executable)
				if ierr != nil {
					return fmt.Errorf("executable missing: %v", ierr)
				}
				if t.ProgramIdentity != "" && cur != t.ProgramIdentity {
					return fmt.Errorf("%s: run gbctl tool scan to reconfirm before enabling", ErrCodeToolChanged)
				}
				if t.ProgramIdentity == "" {
					t.ProgramIdentity = cur
				}
			}
			t.Enabled = enabled
			return nil
		}
		return fmt.Errorf("tool %q not found", id)
	}, !enabled)
	if err == nil {
		act := "enable"
		if !enabled {
			act = "disable"
		}
		s.auditAdd("tool", act, id, "", "", id)
	}
	return err
}

// SetToolPolicy sets the tri-state policy for one leaf command path.
func (s *Service) SetToolPolicy(id string, path []string, policy string) error {
	if !ValidPolicy(policy) {
		return fmt.Errorf("invalid policy %q (allow|review|deny)", policy)
	}
	pathCopy := append([]string{}, path...)
	for _, p := range pathCopy {
		if !ValidCommandToken(p) {
			return fmt.Errorf("invalid command path token %q", p)
		}
	}
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.Tools {
			t := &c.Tools[i]
			if t.ID != id {
				continue
			}
			if t.SingleCommand {
				if len(pathCopy) != 0 {
					return fmt.Errorf("single-command tool only accepts an empty path")
				}
			} else {
				if len(pathCopy) == 0 {
					return fmt.Errorf("path is required for a multi-command tool")
				}
				if p, ok := GetPreset(t.Preset); ok {
					if reason, hard := p.HardDenyPathReason(pathCopy); hard {
						return fmt.Errorf("%s: %s", ErrCodeHardDeniedLocked, reason)
					}
				}
				u := buildToolUniverse(t, s.helpCache.Snapshot(id))
				key := joinPathKey(pathCopy)
				if u.groups[key] && !u.leaves[key] {
					return fmt.Errorf("cannot set a policy on a command group; select a specific leaf subcommand")
				}
				if !u.leaves[key] {
					return fmt.Errorf("unknown command path %v; run scan or add a manual command first", pathCopy)
				}
			}
			key := joinPathKey(pathCopy)
			for j := range t.Rules {
				if joinPathKey(t.Rules[j].Path) == key {
					t.Rules[j].Policy = policy
					return nil
				}
			}
			t.Rules = append(t.Rules, RuleConfig{Path: pathCopy, Policy: policy})
			return nil
		}
		return fmt.Errorf("tool %q not found", id)
	}, false)
	if err == nil {
		s.auditAdd("tool", "set-policy", id, displayPath(pathCopy)+" -> "+policy, "", id)
	}
	return err
}

// AddManualCommand adds a manually specified leaf subcommand path.
func (s *Service) AddManualCommand(id string, path []string) error {
	if !validCommandPath(path, false) {
		return fmt.Errorf("invalid manual command path %v", path)
	}
	pathCopy := append([]string{}, path...)
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.Tools {
			t := &c.Tools[i]
			if t.ID != id {
				continue
			}
			if t.SingleCommand {
				return fmt.Errorf("single-command tools do not use subcommands")
			}
			if hasPath(t.ManualCommands, pathCopy) {
				return nil
			}
			t.ManualCommands = append(t.ManualCommands, pathCopy)
			if _, found := findRule(t.Rules, pathCopy); !found {
				t.Rules = append(t.Rules, RuleConfig{Path: pathCopy, Policy: PolicyDeny})
			}
			return nil
		}
		return fmt.Errorf("tool %q not found", id)
	}, false)
	if err == nil {
		s.auditAdd("tool", "manual-add", id, displayPath(pathCopy), "", id)
	}
	return err
}

// ScanTool recomputes the program identity (reconfirming the program), clears
// stale help cache and probes level-1 help.
func (s *Service) ScanTool(id string) (ToolDTO, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return ToolDTO{}, s.faultError()
	}
	var tool *ToolConfig
	for i := range cfg.Tools {
		if cfg.Tools[i].ID == id {
			copyTool := cfg.Tools[i]
			tool = &copyTool
			break
		}
	}
	if tool == nil {
		return ToolDTO{}, fmt.Errorf("tool %q not found", id)
	}
	identity, err := FileIdentity(tool.Executable)
	if err != nil {
		return ToolDTO{}, fmt.Errorf("executable missing or unreadable: %w", err)
	}
	s.storeIdentity(tool.Executable, identity)
	changed := tool.ProgramIdentity != identity
	if changed {
		if err := s.mutateConfig(func(c *Config) error {
			for i := range c.Tools {
				if c.Tools[i].ID == id {
					c.Tools[i].ProgramIdentity = identity
					return nil
				}
			}
			return fmt.Errorf("tool %q not found", id)
		}, false); err != nil {
			return ToolDTO{}, err
		}
		tool.ProgramIdentity = identity
	}
	if changed {
		s.helpCache.ClearTool(id)
	}
	if !tool.SingleCommand {
		s.discoverRoot(tool)
	}
	s.auditAdd("tool", "scan", id, "", "", id)
	return s.toolDTOFromID(id)
}

// ExpandToolGroup lazily probes level-2 help for a command group.
func (s *Service) ExpandToolGroup(id string, groupPath []string) ([]CommandInfo, error) {
	for _, p := range groupPath {
		if !ValidCommandToken(p) {
			return nil, fmt.Errorf("invalid group path token %q", p)
		}
	}
	cfg := s.currentConfig()
	if cfg == nil {
		return nil, s.faultError()
	}
	var tool *ToolConfig
	for i := range cfg.Tools {
		if cfg.Tools[i].ID == id {
			copyTool := cfg.Tools[i]
			tool = &copyTool
			break
		}
	}
	if tool == nil {
		return nil, fmt.Errorf("tool %q not found", id)
	}
	if tool.SingleCommand {
		return nil, fmt.Errorf("single-command tool has no subcommand groups")
	}
	if len(groupPath) == 0 {
		if _, err := s.ScanTool(id); err != nil {
			return nil, err
		}
		return s.commandInfosFor(id, nil), nil
	}
	identity, err := s.cachedIdentity(tool.Executable)
	if err != nil {
		return nil, fmt.Errorf("executable missing or unreadable: %w", err)
	}
	if tool.ProgramIdentity == "" || identity != tool.ProgramIdentity {
		return nil, fmt.Errorf("%s: run gbctl tool scan first", ErrCodeToolChanged)
	}
	cache := s.helpCache.Snapshot(id)
	if cache != nil && cache.Identity == identity {
		if entries, ok := cache.Groups[joinPathKey(groupPath)]; ok && len(entries) > 0 {
			return filterGroupChildren(buildCommandInfos(tool, cache), groupPath), nil
		}
	}
	out, perr := ProbeHelp(tool.Executable, groupPath, 5*time.Second, 256*1024)
	entries := ParseHelpCommands(out)
	if perr != nil && len(entries) == 0 {
		if cache == nil || cache.Identity != identity {
			cache = nil
		}
		if kids := filterGroupChildren(buildCommandInfos(tool, cache), groupPath); len(kids) > 0 {
			return kids, nil
		}
		return nil, fmt.Errorf("expand group %s: %w", displayPath(groupPath), perr)
	}
	errMsg := ""
	if perr != nil && len(entries) == 0 {
		errMsg = perr.Error()
	}
	s.helpCache.SetGroup(id, identity, groupPath, entries, errMsg)
	cache = s.helpCache.Snapshot(id)
	kids := filterGroupChildren(buildCommandInfos(tool, cache), groupPath)
	if len(kids) == 0 {
		return []CommandInfo{}, nil
	}
	return kids, nil
}

func filterGroupChildren(nodes []CommandInfo, groupPath []string) []CommandInfo {
	out := make([]CommandInfo, 0, 8)
	for _, n := range nodes {
		if len(n.Path) != len(groupPath)+1 {
			continue
		}
		match := true
		for i := range groupPath {
			if n.Path[i] != groupPath[i] {
				match = false
				break
			}
		}
		if match {
			out = append(out, n)
		}
	}
	return out
}

func (s *Service) discoverRoot(tool *ToolConfig) {
	out, perr := ProbeHelp(tool.Executable, nil, 5*time.Second, 256*1024)
	entries := ParseHelpCommands(out)
	errMsg := ""
	if perr != nil && len(entries) == 0 {
		errMsg = perr.Error()
	}
	s.helpCache.SetRoot(tool.ID, tool.ProgramIdentity, entries, errMsg)
}

func (s *Service) toolDTOFromID(id string) (ToolDTO, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return ToolDTO{}, s.faultError()
	}
	for i := range cfg.Tools {
		if cfg.Tools[i].ID == id {
			return s.toolDTO(cfg.Tools[i]), nil
		}
	}
	return ToolDTO{}, fmt.Errorf("tool %q not found", id)
}

func copyPathSlice(in [][]string) [][]string {
	if len(in) == 0 {
		return nil
	}
	out := make([][]string, 0, len(in))
	for _, p := range in {
		out = append(out, append([]string{}, p...))
	}
	return out
}

func (s *Service) toolDTO(tool ToolConfig) ToolDTO {
	cache := s.helpCache.Snapshot(tool.ID)
	if cache != nil && cache.Identity != tool.ProgramIdentity {
		cache = nil
	}
	dto := ToolDTO{
		ID:              tool.ID,
		Enabled:         tool.Enabled,
		Executable:      tool.Executable,
		Preset:          tool.Preset,
		SingleCommand:   tool.SingleCommand,
		TimeoutSecs:     tool.TimeoutSecs,
		ProgramIdentity: tool.ProgramIdentity,
		IdentityState:   s.identityState(tool),
		Rules:           make([]RuleDTO, 0, len(tool.Rules)),
		DenyFlags:       append([]string{}, tool.DenyFlags...),
		ManualCommands:  copyPathSlice(tool.ManualCommands),
	}
	for _, r := range tool.Rules {
		dto.Rules = append(dto.Rules, RuleDTO{Path: append([]string{}, r.Path...), Policy: r.Policy})
	}
	if p, ok := GetPreset(tool.Preset); ok {
		dto.HardDenyPaths = copyPathSlice(p.HardDenyPaths)
		dto.HardDenyFlags = append([]string{}, p.HardDenyFlags...)
	}
	dto.Commands = buildCommandInfos(&tool, cache)
	if dto.Commands == nil {
		dto.Commands = []CommandInfo{}
	}
	if cache != nil {
		dto.HelpError = cache.LastError
		dto.HelpScannedAt = cache.ProbedAt
	}
	return dto
}

func (s *Service) commandInfosFor(id string, _ *ToolHelpCache) []CommandInfo {
	dto, err := s.toolDTOFromID(id)
	if err != nil {
		return []CommandInfo{}
	}
	return dto.Commands
}

// ListTools returns immutable tool DTOs.
func (s *Service) ListTools() []ToolDTO {
	cfg := s.currentConfig()
	if cfg == nil {
		return []ToolDTO{}
	}
	out := make([]ToolDTO, 0, len(cfg.Tools))
	for i := range cfg.Tools {
		out = append(out, s.toolDTO(cfg.Tools[i]))
	}
	return out
}

// InspectTool returns one tool DTO.
func (s *Service) InspectTool(id string) (ToolDTO, error) { return s.toolDTOFromID(id) }

// ---------------------------------------------------------------------------
// MCP management
// ---------------------------------------------------------------------------

// AddMCPServer registers an MCP server (disabled; tools default deny).
func (s *Service) AddMCPServer(req MCPAddRequest) (MCPServerDTO, error) {
	if !ValidID(req.ID) {
		return MCPServerDTO{}, fmt.Errorf("invalid MCP server id %q (no dots, letters/digits/_/- only)", req.ID)
	}
	transport := strings.ToLower(strings.TrimSpace(req.Transport))
	if transport == "" {
		if req.URL != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	srv := MCPServerConfig{
		ID:          req.ID,
		Enabled:     false,
		Transport:   transport,
		Executable:  strings.TrimSpace(req.Executable),
		Args:        append([]string{}, req.Args...),
		URL:         strings.TrimSpace(req.URL),
		EnvRefs:     map[string]string{},
		HeadersRefs: map[string]string{},
		Tools:       []MCPToolConfig{},
	}
	for k, v := range req.EnvRefs {
		srv.EnvRefs[k] = v
	}
	for k, v := range req.HeadersRefs {
		srv.HeadersRefs[k] = v
	}
	switch transport {
	case "stdio":
		if !filepath.IsAbs(srv.Executable) {
			return MCPServerDTO{}, fmt.Errorf("stdio MCP server requires an absolute executable path")
		}
		srv.Executable = filepath.Clean(srv.Executable)
		if IsShellWrapperExt(srv.Executable) {
			return MCPServerDTO{}, fmt.Errorf("shell wrapper executables are not supported for stdio MCP servers")
		}
		info, err := os.Stat(srv.Executable)
		if err != nil || info.IsDir() {
			return MCPServerDTO{}, fmt.Errorf("MCP executable not found: %s", srv.Executable)
		}
		if srv.URL != "" {
			return MCPServerDTO{}, fmt.Errorf("url must not be set for stdio transport")
		}
	case "http":
		if !ValidHTTPServerURL(srv.URL) {
			return MCPServerDTO{}, fmt.Errorf("invalid MCP HTTP url (https required; http allowed only for loopback)")
		}
		if srv.Executable != "" || len(srv.Args) > 0 {
			return MCPServerDTO{}, fmt.Errorf("executable/args must not be set for http transport")
		}
	default:
		return MCPServerDTO{}, fmt.Errorf("unsupported MCP transport %q", req.Transport)
	}
	for name, ref := range srv.EnvRefs {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return MCPServerDTO{}, fmt.Errorf("invalid env name %q", name)
		}
		if !ValidSecretRef(ref) {
			return MCPServerDTO{}, fmt.Errorf("invalid secret ref %q", ref)
		}
		if s.secrets == nil || !s.secrets.Exists(ref) {
			return MCPServerDTO{}, fmt.Errorf("%s: secret ref %q not found; store it with gbctl secret set %s", ErrCodeSecretNotFound, ref, ref)
		}
	}
	for name, ref := range srv.HeadersRefs {
		if name == "" || strings.ContainsAny(name, ":\r\n") {
			return MCPServerDTO{}, fmt.Errorf("invalid header name %q", name)
		}
		if !ValidSecretRef(ref) {
			return MCPServerDTO{}, fmt.Errorf("invalid secret ref %q", ref)
		}
		if s.secrets == nil || !s.secrets.Exists(ref) {
			return MCPServerDTO{}, fmt.Errorf("%s: secret ref %q not found; store it with gbctl secret set %s", ErrCodeSecretNotFound, ref, ref)
		}
	}
	if err := s.mutateConfig(func(c *Config) error {
		for _, existing := range c.MCPServers {
			if existing.ID == req.ID {
				return fmt.Errorf("MCP server %q already exists", req.ID)
			}
		}
		c.MCPServers = append(c.MCPServers, srv)
		return nil
	}, false); err != nil {
		return MCPServerDTO{}, err
	}
	s.auditAdd("mcp", "add", req.ID, "transport="+transport, "", req.ID)
	return s.mcpServerDTO(srv), nil
}

// RemoveMCPServer removes an MCP server and closes its session.
func (s *Service) RemoveMCPServer(id string) error {
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.MCPServers {
			if c.MCPServers[i].ID == id {
				c.MCPServers = append(c.MCPServers[:i], c.MCPServers[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("MCP server %q not found", id)
	}, true)
	if err != nil {
		return err
	}
	s.mcp.Close(id)
	s.removeSchemaCache(id)
	s.auditAdd("mcp", "remove", id, "", "", id)
	return nil
}

// SetMCPEnabled enables/disables an MCP server; enabling triggers a refresh.
func (s *Service) SetMCPEnabled(id string, enabled bool) (MCPServerDTO, error) {
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.MCPServers {
			if c.MCPServers[i].ID == id {
				c.MCPServers[i].Enabled = enabled
				return nil
			}
		}
		return fmt.Errorf("MCP server %q not found", id)
	}, !enabled)
	if err != nil {
		return MCPServerDTO{}, err
	}
	act := "enable"
	if !enabled {
		act = "disable"
	}
	s.auditAdd("mcp", act, id, "", "", id)
	if !enabled {
		s.mcp.Close(id)
		return s.mcpServerDTOByID(id), nil
	}
	return s.RefreshMCP(id)
}

// RefreshMCP connects to the server, discovers tools and revokes authorization
// for new or schema-changed tools (default deny).
func (s *Service) RefreshMCP(id string) (MCPServerDTO, error) {
	cfg := s.currentConfig()
	if cfg == nil {
		return MCPServerDTO{}, s.faultError()
	}
	var sc *MCPServerConfig
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].ID == id {
			c := cfg.MCPServers[i]
			sc = &c
			break
		}
	}
	if sc == nil {
		return MCPServerDTO{}, fmt.Errorf("MCP server %q not found", id)
	}
	target, err := ResolveMCPServerTarget(*sc, s.secrets)
	if err != nil {
		s.auditAdd("mcp", "refresh", id, "resolve failed: "+err.Error(), "", id)
		return s.mcpServerDTOByID(id), err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, rerr := s.mcp.Refresh(ctx, target)
	if rerr != nil {
		s.auditAdd("mcp", "refresh", id, "failed: "+rerr.Error(), "", id)
		return s.mcpServerDTOByID(id), rerr
	}
	prev := s.schemaCacheFor(id)
	added := map[string]bool{}
	changed := map[string]bool{}
	for _, t := range res.Tools {
		if h, ok := prev[t.Name]; !ok {
			added[t.Name] = true
		} else if h != t.SchemaHash {
			changed[t.Name] = true
		}
	}
	for _, n := range res.Added {
		if _, ok := prev[n]; !ok {
			added[n] = true
		}
	}
	for _, n := range res.SchemaChanged {
		changed[n] = true
	}
	if err := s.mutateConfig(func(c *Config) error {
		for i := range c.MCPServers {
			if c.MCPServers[i].ID != id {
				continue
			}
			srv := &c.MCPServers[i]
			oldRules := map[string]string{}
			for _, r := range srv.Tools {
				oldRules[r.Name] = r.Policy
			}
			newTools := make([]MCPToolConfig, 0, len(res.Tools))
			for _, t := range res.Tools {
				pol := oldRules[t.Name]
				if pol == "" {
					pol = PolicyDeny
				}
				if added[t.Name] || changed[t.Name] {
					pol = PolicyDeny
				}
				newTools = append(newTools, MCPToolConfig{Name: t.Name, Policy: pol})
			}
			srv.Tools = newTools
			return nil
		}
		return fmt.Errorf("MCP server %q not found", id)
	}, false); err != nil {
		return s.mcpServerDTOByID(id), err
	}
	s.updateSchemaCache(id, res.Tools)
	s.auditAdd("mcp", "refresh", id, fmt.Sprintf("%d tools", len(res.Tools)), "", id)
	return s.mcpServerDTOByID(id), nil
}

func (s *Service) schemaCacheFor(id string) map[string]string {
	s.schemaMu.Lock()
	defer s.schemaMu.Unlock()
	src := s.schemaCache[id]
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (s *Service) updateSchemaCache(id string, tools []MCPToolInfo) {
	s.schemaMu.Lock()
	m := make(map[string]string, len(tools))
	for _, t := range tools {
		m[t.Name] = t.SchemaHash
	}
	s.schemaCache[id] = m
	data, _ := json.MarshalIndent(s.schemaCache, "", "  ")
	s.schemaMu.Unlock()
	_ = writeProtectedFile(s.schemaPath, data)
}

func (s *Service) removeSchemaCache(id string) {
	s.schemaMu.Lock()
	delete(s.schemaCache, id)
	data, _ := json.MarshalIndent(s.schemaCache, "", "  ")
	s.schemaMu.Unlock()
	_ = writeProtectedFile(s.schemaPath, data)
}

func loadMCPSchemaCache(path string) map[string]map[string]string {
	out := map[string]map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var raw map[string]map[string]string
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return out
	}
	return raw
}

func toolExistsInList(tools []MCPToolInfo, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// SetMCPToolPolicy sets the tri-state policy for an MCP tool.
func (s *Service) SetMCPToolPolicy(serverID, tool, policy string) error {
	if !ValidPolicy(policy) {
		return fmt.Errorf("invalid policy %q (allow|review|deny)", policy)
	}
	tools, _, _ := s.mcp.Snapshot(serverID)
	found := false
	for _, t := range tools {
		if t.Name == tool {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("MCP tool %q not found on server %q; refresh the server first", tool, serverID)
	}
	err := s.mutateConfig(func(c *Config) error {
		for i := range c.MCPServers {
			if c.MCPServers[i].ID != serverID {
				continue
			}
			for j := range c.MCPServers[i].Tools {
				if c.MCPServers[i].Tools[j].Name == tool {
					c.MCPServers[i].Tools[j].Policy = policy
					return nil
				}
			}
			c.MCPServers[i].Tools = append(c.MCPServers[i].Tools, MCPToolConfig{Name: tool, Policy: policy})
			return nil
		}
		return fmt.Errorf("MCP server %q not found", serverID)
	}, false)
	if err == nil {
		s.auditAdd("mcp", "set-policy", serverID+"."+tool, policy, "", serverID)
	}
	return err
}

// ListMCPServers returns immutable MCP server DTOs.
func (s *Service) ListMCPServers() []MCPServerDTO {
	cfg := s.currentConfig()
	if cfg == nil {
		return []MCPServerDTO{}
	}
	out := make([]MCPServerDTO, 0, len(cfg.MCPServers))
	for i := range cfg.MCPServers {
		out = append(out, s.mcpServerDTO(cfg.MCPServers[i]))
	}
	return out
}

func (s *Service) mcpServerDTOByID(id string) MCPServerDTO {
	cfg := s.currentConfig()
	if cfg == nil {
		return MCPServerDTO{ID: id, Tools: []MCPToolDTO{}}
	}
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].ID == id {
			return s.mcpServerDTO(cfg.MCPServers[i])
		}
	}
	return MCPServerDTO{ID: id, Tools: []MCPToolDTO{}}
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Service) mcpServerDTO(cfg MCPServerConfig) MCPServerDTO {
	tools, connected, lastErr := s.mcp.Snapshot(cfg.ID)
	policies := map[string]string{}
	for _, r := range cfg.Tools {
		policies[r.Name] = r.Policy
	}
	dto := MCPServerDTO{
		ID:          cfg.ID,
		Enabled:     cfg.Enabled,
		Transport:   cfg.Transport,
		Executable:  cfg.Executable,
		Args:        append([]string{}, cfg.Args...),
		URL:         cfg.URL,
		EnvRefs:     copyStringMap(cfg.EnvRefs),
		HeadersRefs: copyStringMap(cfg.HeadersRefs),
		Connected:   connected,
		Error:       lastErr,
		Tools:       []MCPToolDTO{},
	}
	for _, t := range tools {
		pol := policies[t.Name]
		if pol == "" {
			pol = PolicyDeny
		}
		dto.Tools = append(dto.Tools, MCPToolDTO{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
			Policy:      pol,
			Schema:      append(json.RawMessage(nil), t.SchemaRaw...),
			SchemaHash:  t.SchemaHash,
		})
	}
	return dto
}

// ---------------------------------------------------------------------------
// Job execution / policy integration
// ---------------------------------------------------------------------------

func (s *Service) revalidateJob(spec JobSpec) Verdict {
	cfg := s.currentConfig()
	if cfg == nil {
		return denyVerdict(ErrCodeServerFault, "service faulted")
	}
	if !cfg.Armed {
		return denyVerdict(ErrCodePaused, "gateway is paused")
	}
	if spec.Kind == "mcp" {
		return s.evaluateMCP(cfg, spec.Server, spec.MCPTool, spec.Arguments, spec.CwdRequested)
	}
	v, _ := s.evaluateCLIByID(cfg, spec.Tool, spec.Argv, spec.CwdRequested)
	return v
}

func (s *Service) runJob(ctx context.Context, spec JobSpec, appendOut func(stream byte, p []byte)) RunResult {
	switch spec.Kind {
	case "mcp":
		return s.runMCPJob(ctx, spec, appendOut)
	default:
		if spec.Executable == "" {
			return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: "tool executable is not registered"}
		}
		return runCLIProcess(ctx, spec.Executable, spec.Argv, spec.Cwd, appendOut)
	}
}

func (s *Service) runMCPJob(ctx context.Context, spec JobSpec, appendOut func(byte, []byte)) RunResult {
	out := s.mcp.Call(ctx, spec.Server, spec.MCPTool, spec.Arguments)
	if out.IsError {
		if out.Text != "" {
			appendOut('e', []byte(out.Text))
		}
		msg := out.Error
		if out.Text != "" {
			msg += ": " + out.Text
		}
		return RunResult{ErrCode: ErrCodeMCPToolError, ErrMsg: msg}
	}
	if out.ErrorCode != "" {
		if out.Text != "" {
			appendOut('e', []byte(out.Text))
		}
		return RunResult{ErrCode: out.ErrorCode, ErrMsg: out.Error}
	}
	if out.Text != "" {
		appendOut('o', []byte(out.Text))
	}
	return RunResult{Structured: out.Structured}
}

// GetJob returns the admin view of one job.
func (s *Service) GetJob(id string) (JobDTO, error) {
	if s.jobs == nil {
		return JobDTO{}, s.faultError()
	}
	v, err := s.jobs.GetAt(id, 0, 0, "", true)
	if err != nil {
		return JobDTO{}, err
	}
	return v.Job, nil
}

// GetJobOutput reads one output page for the desktop UI.
func (s *Service) GetJobOutput(id string, offset int64, maxBytes int) (JobOutputDTO, error) {
	if s.jobs == nil {
		return JobOutputDTO{}, s.faultError()
	}
	v, err := s.jobs.GetAt(id, offset, maxBytes, "", true)
	if err != nil {
		return JobOutputDTO{}, err
	}
	return jobViewToOutputDTO(v), nil
}

// ListJobs returns recent jobs newest-first (admin view).
func (s *Service) ListJobs(limit int) []JobDTO {
	if s.jobs == nil {
		return []JobDTO{}
	}
	return s.jobs.List(limit, "", true)
}

// ApproveJob approves a pending_review job once (UI/admin only).
func (s *Service) ApproveJob(id string) (JobDTO, error) {
	if s.jobs == nil {
		return JobDTO{}, s.faultError()
	}
	dto, err := s.jobs.Approve(id)
	if err == nil {
		s.auditAdd("job", "approve", id, "status="+dto.Status, dto.ErrorCode, dto.Tool)
	}
	return dto, err
}

// RejectJob rejects a pending_review job (UI/admin only).
func (s *Service) RejectJob(id string) (JobDTO, error) {
	if s.jobs == nil {
		return JobDTO{}, s.faultError()
	}
	dto, err := s.jobs.Reject(id)
	if err == nil {
		s.auditAdd("job", "reject", id, "status="+dto.Status, dto.ErrorCode, dto.Tool)
	}
	return dto, err
}

// CancelJob cancels any non-terminal job (UI/admin, bypasses principal).
func (s *Service) CancelJob(id string) (JobDTO, error) {
	if s.jobs == nil {
		return JobDTO{}, s.faultError()
	}
	dto, err := s.jobs.Cancel(id, "", true)
	if err == nil {
		s.auditAdd("job", "cancel", id, "status="+dto.Status, "", dto.Tool)
	}
	return dto, err
}

// SetArmed toggles Armed/Paused. Pausing rejects pending/queued jobs at once
// and tightens immediately even when persistence fails.
func (s *Service) SetArmed(armed bool) error {
	if s.currentConfig() == nil {
		return s.faultError()
	}
	if !armed {
		serr := s.mutateConfig(func(c *Config) error { c.Armed = false; return nil }, true)
		if s.jobs != nil {
			s.jobs.PausePending()
		}
		s.auditAdd("config", "pause", "gateway paused", "", "", "")
		return serr
	}
	if err := s.mutateConfig(func(c *Config) error { c.Armed = true; return nil }, false); err != nil {
		return err
	}
	s.auditAdd("config", "arm", "gateway armed", "", "", "")
	return nil
}

// Snapshot builds the immutable, redacted desktop view.
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	cfg := s.cfg
	fault := s.faultMsg
	runningFlag := s.started
	stats := s.authStats
	s.mu.Unlock()
	snap := Snapshot{
		Version:        ConfigVersion,
		Fault:          fault,
		ServiceRunning: runningFlag,
		Tools:          []ToolDTO{},
		MCPServers:     []MCPServerDTO{},
		Jobs:           []JobDTO{},
		Audit:          []AuditEntry{},
		UpdatedAt:      time.Now().Format(time.RFC3339),
	}
	if cfg == nil {
		snap.Auth = AuthDTO{Stats: stats}
		snap.Armed = false
		snap.Paused = true
		return snap
	}
	snap.Revision = cfg.Revision
	snap.Armed = cfg.Armed
	snap.Paused = !cfg.Armed
	snap.PipeName = cfg.PipeName
	snap.AdminPipeName = AdminPipeName(cfg.PipeName)
	snap.StartHidden = cfg.StartHidden
	snap.Workspace = WorkspaceDTO{Roots: append([]string{}, cfg.Workspace.Roots...), Default: cfg.Workspace.Default}
	snap.Limits = cfg.Limits
	for i := range cfg.Tools {
		snap.Tools = append(snap.Tools, s.toolDTO(cfg.Tools[i]))
	}
	for i := range cfg.MCPServers {
		snap.MCPServers = append(snap.MCPServers, s.mcpServerDTO(cfg.MCPServers[i]))
	}
	snap.Auth = s.AuthStatus()
	snap.Audit = s.ListAudit(100)
	if s.jobs != nil {
		snap.Jobs = s.jobs.List(200, "", true)
		pr, q, r, total := s.jobs.Counts()
		snap.PendingReview, snap.Queued, snap.Running, snap.TotalJobs = pr, q, r, total
	}
	return snap
}

// jobViewToOutputDTO converts an internal view to the UI output DTO.
func jobViewToOutputDTO(v JobView) JobOutputDTO {
	sout, serr, enc := encodeOutput(v.Page.Stdout, v.Page.Stderr)
	return JobOutputDTO{
		JobID:         v.Job.ID,
		Status:        v.Job.Status,
		Terminal:      v.Job.Terminal,
		ExitCode:      copyIntPtr(v.Job.ExitCode),
		ErrorCode:     v.Job.ErrorCode,
		Error:         v.Job.Error,
		Stdout:        sout,
		Stderr:        serr,
		Encoding:      enc,
		Offset:        v.Page.Offset,
		NextOffset:    v.Page.NextOffset,
		AvailableFrom: v.Page.AvailableFrom,
		Truncated:     v.Page.Truncated,
		HasMore:       v.Page.HasMore,
	}
}
