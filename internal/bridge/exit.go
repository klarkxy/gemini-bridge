package bridge

// Gateway reserved exit codes (Hannah Stage A section 4.3).
const (
	ExitOK            = 0
	ExitFailed        = 1
	ExitUsage         = 2
	ExitRunning       = 20
	ExitPendingReview = 21
	ExitRejected      = 22
	ExitUnauthorized  = 23
	ExitTimeout       = 24
	ExitCancelled     = 25
	ExitExpired       = 26
	ExitCommError     = 27
	ExitConflict      = 28
)

// Job / response status values.
const (
	StatusPendingReview = "pending_review"
	StatusQueued        = "queued"
	StatusRunning       = "running"
	StatusCompleted     = "completed"
	StatusFailed        = "failed"
	StatusTimeout       = "timeout"
	StatusRejected      = "rejected"
	StatusCancelled     = "cancelled"
	StatusExpired       = "expired"
	StatusUnauthorized  = "unauthorized"
	StatusOK            = "ok"
	StatusNotFound      = "not_found"
	StatusConflict      = "conflict"
	StatusInvalid       = "invalid"
)

// Stable protocol error codes.
const (
	ErrCodePaused                 = "paused"
	ErrCodeUnauthorized           = "unauthorized"
	ErrCodeInvalidRequest         = "invalid_request"
	ErrCodeUnsupportedVersion     = "unsupported_version"
	ErrCodeUnknownAction          = "unknown_action"
	ErrCodeServerFault            = "server_fault"
	ErrCodeToolNotFound           = "tool_not_found"
	ErrCodeToolDisabled           = "tool_disabled"
	ErrCodeToolChanged            = "tool_changed"
	ErrCodeToolMissing            = "tool_missing"
	ErrCodeMCPServerNotFound      = "mcp_server_not_found"
	ErrCodeMCPServerDisabled      = "mcp_server_disabled"
	ErrCodeMCPServerNotConnected  = "mcp_not_connected"
	ErrCodeMCPToolNotFound        = "mcp_tool_not_found"
	ErrCodeMCPToolDenied          = "mcp_tool_denied"
	ErrCodeMCPSchemaChanged       = "mcp_schema_changed"
	ErrCodeMCPToolError           = "mcp_tool_error"
	ErrCodeMCPProtocolError       = "mcp_protocol_error"
	ErrCodeMCPTransportError      = "mcp_transport_error"
	ErrCodeWorkspaceNotConfigured = "workspace_not_configured"
	ErrCodeWorkspaceInvalid       = "workspace_invalid"
	ErrCodeWorkspaceOutside       = "workspace_outside"
	ErrCodeCwdRequired            = "cwd_required"
	ErrCodePreCommandFlag         = "pre_command_flag"
	ErrCodeUnknownCommand         = "unknown_command"
	ErrCodeCommandNotAllowed      = "command_not_allowed"
	ErrCodePolicyDenied           = "policy_denied"
	ErrCodeHardDenied             = "hard_denied"
	ErrCodeDenyFlag               = "deny_flag"
	ErrCodeInvalidArguments       = "invalid_arguments"
	ErrCodeJobNotFound            = "job_not_found"
	ErrCodeJobConflict            = "job_conflict"
	ErrCodeCapacityExceeded       = "capacity_exceeded"
	ErrCodeInvalidState           = "invalid_state"
	ErrCodeExecFailed             = "exec_failed"
	ErrCodeExecutionTimeout       = "execution_timeout"
	ErrCodeReviewTimeout          = "review_timeout"
	ErrCodeCancelled              = "cancelled"
	ErrCodeRejectedByUser         = "rejected_by_user"
	ErrCodeCommandFailed          = "command_failed"
	ErrCodePolicyChanged          = "policy_changed"
	ErrCodeNotAllowed             = "not_allowed"
	ErrCodeHardDeniedLocked       = "hard_denied_locked"
	ErrCodeSecretNotFound         = "secret_not_found"
	ErrCodeInvalidExecutable      = "invalid_executable"
	ErrCodeInstallFailed          = "install_failed"
)

// IsTerminalStatus reports whether a job status is terminal (never revivable).
func IsTerminalStatus(status string) bool {
	switch status {
	case StatusCompleted, StatusFailed, StatusTimeout, StatusRejected, StatusCancelled, StatusExpired:
		return true
	}
	return false
}

// IsReservedExitCode reports whether an exit code collides with the gateway's
// own protocol exit codes. Native tool exit codes in that range are mapped to
// 1 on the process level while the JSON field keeps the real code.
func IsReservedExitCode(code int) bool {
	if code == ExitUsage {
		return true
	}
	return code >= ExitRunning && code <= ExitConflict
}

// MapNativeExitCode keeps a tool's own exit status unless it collides with a
// reserved gateway code.
func MapNativeExitCode(code int) int {
	if code < 0 || IsReservedExitCode(code) {
		return ExitFailed
	}
	return code
}

// ExitCodeForResponse maps a protocol response to the documented gb exit code.
func ExitCodeForResponse(action, status string, exitCode *int, errorCode string) int {
	switch status {
	case StatusOK:
		return ExitOK
	case StatusCompleted:
		if exitCode != nil {
			return MapNativeExitCode(*exitCode)
		}
		return ExitOK
	case StatusFailed, StatusInvalid:
		if status == StatusInvalid {
			return ExitUsage
		}
		if exitCode != nil {
			return MapNativeExitCode(*exitCode)
		}
		return ExitFailed
	case StatusQueued, StatusRunning:
		return ExitRunning
	case StatusPendingReview:
		return ExitPendingReview
	case StatusRejected:
		switch errorCode {
		case ErrCodePaused, ErrCodePolicyDenied, ErrCodeHardDenied, ErrCodeDenyFlag, ErrCodePreCommandFlag, ErrCodeUnknownCommand, ErrCodeCommandNotAllowed, ErrCodeNotAllowed, ErrCodeRejectedByUser:
			return ExitRejected
		case ErrCodeUnauthorized:
			return ExitUnauthorized
		case ErrCodeInvalidRequest, ErrCodeUnsupportedVersion, ErrCodeUnknownAction, ErrCodeToolNotFound:
			return ExitUsage
		case ErrCodeJobConflict, ErrCodeCapacityExceeded:
			return ExitConflict
		case ErrCodeServerFault, ErrCodeExecFailed:
			return ExitFailed
		}
		return ExitRejected
	case StatusUnauthorized:
		return ExitUnauthorized
	case StatusTimeout:
		return ExitTimeout
	case StatusCancelled:
		return ExitCancelled
	case StatusExpired:
		return ExitExpired
	case StatusNotFound:
		return ExitExpired
	case StatusConflict:
		return ExitConflict
	}
	switch errorCode {
	case ErrCodeJobNotFound, ErrCodeToolNotFound, ErrCodeMCPServerNotFound, ErrCodeMCPToolNotFound:
		return ExitExpired
	case ErrCodeJobConflict, ErrCodeCapacityExceeded:
		return ExitConflict
	case ErrCodeUnauthorized:
		return ExitUnauthorized
	case ErrCodeInvalidRequest, ErrCodeUnsupportedVersion, ErrCodeUnknownAction:
		return ExitUsage
	case ErrCodePaused:
		return ExitRejected
	}
	return ExitFailed
}

// ErrorCodeForResponseStatus maps terminal job status to a stable error code.
func ErrorCodeForStatus(status string) string {
	switch status {
	case StatusTimeout:
		return ErrCodeExecutionTimeout
	case StatusCancelled:
		return ErrCodeCancelled
	case StatusExpired:
		return ErrCodeReviewTimeout
	case StatusRejected:
		return ErrCodePolicyDenied
	}
	return ""
}
