package bridge

import "encoding/json"

const (
	ProtocolVersion  = 2
	MaxRequestBytes  = 256 * 1024
	MaxResponseBytes = 1024 * 1024
)

// Hooks lets the desktop UI observe service changes. Callbacks may run on
// arbitrary goroutines and must not block.
type Hooks struct {
	OnChange       func()
	OnReview       func(job JobDTO)
	OnJobDone      func(job JobDTO)
	OnFault        func(msg string)
	OnPeerRejected func(msg string)
}

type AuthStats struct {
	BlockedCount    int    `json:"blocked_count"`
	LastBlockedAt   string `json:"last_blocked_at,omitempty"`
	LastBlockedPath string `json:"last_blocked_path,omitempty"`
	LastBlockedPeer string `json:"last_blocked_peer,omitempty"`
}

type AuditEntry struct {
	Time   string `json:"time"`
	Kind   string `json:"kind"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	Reason string `json:"reason,omitempty"`
	JobID  string `json:"job_id,omitempty"`
	Tool   string `json:"tool,omitempty"`
}

// AuthClientDTO describes one registered gb.exe slot. Legacy single-slot
// fields on AuthDTO mirror Clients[0] for existing callers.
type AuthClientDTO struct {
	Path          string `json:"path"`
	Identity      string `json:"identity,omitempty"`
	Installed     bool   `json:"installed"`
	IdentityState string `json:"identity_state"`
	TokenPath     string `json:"token_path,omitempty"`
	TokenDeployed bool   `json:"token_deployed"`
}

// DoctorSlotDTO is the per-slot result of gbctl doctor.
type DoctorSlotDTO struct {
	Path          string   `json:"path"`
	OK            bool     `json:"ok"`
	Installed     bool     `json:"installed"`
	IdentityState string   `json:"identity_state,omitempty"`
	TokenPath     string   `json:"token_path,omitempty"`
	TokenState    string   `json:"token_state,omitempty"`
	Issues        []string `json:"issues,omitempty"`
}

// DoctorDTO is the result of gbctl doctor across every registered slot.
type DoctorDTO struct {
	OK      bool            `json:"ok"`
	Strict  bool            `json:"strict"`
	Clients []DoctorSlotDTO `json:"clients"`
	Issues  []string        `json:"issues,omitempty"`
}

type AuthDTO struct {
	Strict              bool            `json:"strict"`
	TokenRef            string          `json:"token_ref"`
	TokenMasked         string          `json:"token_masked"`
	TokenDeployed       bool            `json:"token_deployed"`
	TokenPath           string          `json:"token_path,omitempty"`
	ClientPath          string          `json:"client_path"`
	ClientIdentity      string          `json:"client_identity,omitempty"`
	ClientInstalled     bool            `json:"client_installed"`
	ClientIdentityState string          `json:"client_identity_state,omitempty"`
	Clients             []AuthClientDTO `json:"clients,omitempty"`
	Stats               AuthStats       `json:"stats"`
}

type WorkspaceDTO struct {
	Roots   []string `json:"roots"`
	Default string   `json:"default"`
}

type RuleDTO struct {
	Path   []string `json:"path"`
	Policy string   `json:"policy"`
}

// PresetInfo is an immutable catalog entry describing a built-in CLI preset.
// All candidates are default deny; HardDenyPaths and HardDenyFlags can never
// be overridden by configuration.
type PresetInfo struct {
	ID                string     `json:"id"`
	Category          string     `json:"category"`
	Description       string     `json:"description"`
	SingleCommand     bool       `json:"single_command"`
	DefaultCandidates [][]string `json:"default_candidates"`
	HardDenyPaths     [][]string `json:"hard_deny_paths"`
	HardDenyFlags     []string   `json:"hard_deny_flags"`
}

// CommandInfo is one node in a tool's governed command tree.
type CommandInfo struct {
	Path        []string `json:"path"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	IsLeaf      bool     `json:"is_leaf"`
	Policy      string   `json:"policy,omitempty"`
	HardDenied  bool     `json:"hard_denied"`
	HardReason  string   `json:"hard_reason,omitempty"`
	Source      string   `json:"source,omitempty"`
}

type ToolDTO struct {
	ID              string        `json:"id"`
	Enabled         bool          `json:"enabled"`
	Executable      string        `json:"executable"`
	Preset          string        `json:"preset,omitempty"`
	SingleCommand   bool          `json:"single_command"`
	TimeoutSecs     int           `json:"timeout_secs"`
	ProgramIdentity string        `json:"program_identity,omitempty"`
	IdentityState   string        `json:"identity_state"`
	Rules           []RuleDTO     `json:"rules"`
	DenyFlags       []string      `json:"deny_flags"`
	ManualCommands  [][]string    `json:"manual_commands,omitempty"`
	HardDenyPaths   [][]string    `json:"hard_deny_paths,omitempty"`
	HardDenyFlags   []string      `json:"hard_deny_flags,omitempty"`
	Commands        []CommandInfo `json:"commands"`
	HelpError       string        `json:"help_error,omitempty"`
	HelpScannedAt   string        `json:"help_scanned_at,omitempty"`
}

type MCPToolDTO struct {
	Name          string          `json:"name"`
	Title         string          `json:"title,omitempty"`
	Description   string          `json:"description,omitempty"`
	Policy        string          `json:"policy"`
	Schema        json.RawMessage `json:"schema,omitempty"`
	SchemaHash    string          `json:"schema_hash,omitempty"`
	SchemaChanged bool            `json:"schema_changed"`
}

type MCPServerDTO struct {
	ID            string            `json:"id"`
	Enabled       bool              `json:"enabled"`
	Transport     string            `json:"transport"`
	Executable    string            `json:"executable,omitempty"`
	Args          []string          `json:"args,omitempty"`
	URL           string            `json:"url,omitempty"`
	EnvRefs       map[string]string `json:"env_refs,omitempty"`
	HeadersRefs   map[string]string `json:"headers_refs,omitempty"`
	Connected     bool              `json:"connected"`
	Error         string            `json:"error,omitempty"`
	Tools         []MCPToolDTO      `json:"tools"`
	LastRefreshAt string            `json:"last_refresh_at,omitempty"`
}

// ClientRequest is the data-plane request envelope sent by gb/gbctl clients.
type ClientRequest struct {
	Version   int             `json:"version"`
	Action    string          `json:"action"`
	APIKey    string          `json:"api_key,omitempty"`
	JobID     string          `json:"job_id,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Argv      []string        `json:"argv,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	Session   string          `json:"session,omitempty"`
	Server    string          `json:"server,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	WaitSecs  int             `json:"wait_secs,omitempty"`
	Offset    int64           `json:"offset,omitempty"`
	Path      []string        `json:"path,omitempty"`
	Limit     int             `json:"limit,omitempty"`
}

// ProtocolResponse is the unified v2 data-plane response (Hannah Stage A 3.2).
type ProtocolResponse struct {
	Version       int             `json:"version"`
	OK            bool            `json:"ok"`
	JobID         string          `json:"job_id,omitempty"`
	Status        string          `json:"status"`
	Terminal      bool            `json:"terminal"`
	ExitCode      *int            `json:"exit_code"`
	Stdout        string          `json:"stdout"`
	Stderr        string          `json:"stderr"`
	Offset        int64           `json:"offset"`
	NextOffset    int64           `json:"next_offset"`
	AvailableFrom int64           `json:"available_from"`
	Truncated     bool            `json:"truncated"`
	HasMore       bool            `json:"has_more"`
	Encoding      string          `json:"encoding,omitempty"`
	Structured    json.RawMessage `json:"structured,omitempty"`
	ErrorCode     string          `json:"error_code"`
	Error         string          `json:"error"`
	Next          []string        `json:"next,omitempty"`
	Health        *HealthInfo     `json:"health,omitempty"`
	Tools         []ListedTool    `json:"tools,omitempty"`
	Servers       []ListedServer  `json:"servers,omitempty"`
	Help          *HelpInfo       `json:"help,omitempty"`
	Jobs          []JobDTO        `json:"jobs,omitempty"`
}

type HealthInfo struct {
	Status        string `json:"status"`
	Armed         bool   `json:"armed"`
	PipeName      string `json:"pipe_name"`
	PendingReview int    `json:"pending_review"`
	Queued        int    `json:"queued"`
	Running       int    `json:"running"`
	Tools         int    `json:"tools"`
	MCPServers    int    `json:"mcp_servers"`
	Version       int    `json:"protocol_version"`
}

type ListedPath struct {
	Path   []string `json:"path"`
	Policy string   `json:"policy"`
}

type ListedTool struct {
	ID            string       `json:"id"`
	Kind          string       `json:"kind"` // "cli" | "mcp"
	Preset        string       `json:"preset,omitempty"`
	SingleCommand bool         `json:"single_command,omitempty"`
	Paths         []ListedPath `json:"paths,omitempty"`
}

type ListedMCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Policy      string `json:"policy"`
}

type ListedServer struct {
	ID        string          `json:"id"`
	Connected bool            `json:"connected"`
	Error     string          `json:"error,omitempty"`
	Tools     []ListedMCPTool `json:"tools,omitempty"`
}

type HelpCommand struct {
	Path        []string `json:"path"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Leaf        bool     `json:"leaf"`
	Policy      string   `json:"policy,omitempty"`
	HardDenied  bool     `json:"hard_denied,omitempty"`
	HardReason  string   `json:"hard_reason,omitempty"`
}

type HelpInfo struct {
	Kind        string          `json:"kind"` // overview | cli | mcp
	Tool        string          `json:"tool,omitempty"`
	Path        []string        `json:"path,omitempty"`
	Usage       string          `json:"usage,omitempty"`
	Description string          `json:"description,omitempty"`
	Policy      string          `json:"policy,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	HardDenied  bool            `json:"hard_denied,omitempty"`
	Commands    []CommandInfo   `json:"commands,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Server      string          `json:"server,omitempty"`
	MCPTool     string          `json:"mcp_tool,omitempty"`
	Tools       []ListedTool    `json:"tools,omitempty"`
}

// JobOutputDTO is the immutable output page returned to the desktop UI.
type JobOutputDTO struct {
	JobID         string `json:"job_id"`
	Status        string `json:"status"`
	Terminal      bool   `json:"terminal"`
	ExitCode      *int   `json:"exit_code"`
	ErrorCode     string `json:"error_code,omitempty"`
	Error         string `json:"error,omitempty"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
	Encoding      string `json:"encoding,omitempty"`
	Offset        int64  `json:"offset"`
	NextOffset    int64  `json:"next_offset"`
	AvailableFrom int64  `json:"available_from"`
	Truncated     bool   `json:"truncated"`
	HasMore       bool   `json:"has_more"`
}

// Snapshot is the immutable, redacted view consumed by the desktop UI.
type Snapshot struct {
	Version        int            `json:"version"`
	Revision       int64          `json:"revision"`
	Armed          bool           `json:"armed"`
	Paused         bool           `json:"paused"`
	PipeName       string         `json:"pipe_name"`
	AdminPipeName  string         `json:"admin_pipe_name"`
	StartHidden    bool           `json:"start_hidden"`
	Fault          string         `json:"fault,omitempty"`
	Auth           AuthDTO        `json:"auth"`
	Workspace      WorkspaceDTO   `json:"workspace"`
	Limits         Limits         `json:"limits"`
	Tools          []ToolDTO      `json:"tools"`
	MCPServers     []MCPServerDTO `json:"mcp_servers"`
	Jobs           []JobDTO       `json:"jobs"`
	PendingReview  int            `json:"pending_review"`
	Queued         int            `json:"queued"`
	Running        int            `json:"running"`
	TotalJobs      int            `json:"total_jobs"`
	Audit          []AuditEntry   `json:"audit"`
	ServiceRunning bool           `json:"service_running"`
	UpdatedAt      string         `json:"updated_at"`
}
