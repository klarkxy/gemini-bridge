package bridge

import "fmt"

// AppContainerPackagesSID is the ALL APPLICATION PACKAGES SID used by the
// Gemini sandbox. Data-plane pipes grant it only minimal read/write rights.
const AppContainerPackagesSID = "S-1-15-2-1"

// DataPipeSDDL builds the data-plane pipe ACL for a given user SID. The
// AppContainer package SID only receives GRGW (read/write), never GA.
func DataPipeSDDL(userSID string) string {
	return fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;%s)(A;;GRGW;;;%s)", userSID, AppContainerPackagesSID)
}

// AdminPipeSDDL builds the admin-plane pipe ACL: current user and SYSTEM only.
// AppContainer packages are excluded entirely.
func AdminPipeSDDL(userSID string) string {
	return fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;%s)", userSID)
}

// TokenFileSDDL grants the AppContainer read access to the deployed gb.token.
func TokenFileSDDL(userSID string) string {
	return fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;%s)(A;;GR;;;%s)", userSID, AppContainerPackagesSID)
}

// ClientExeSDDL grants the AppContainer read/execute access to installed gb.exe.
func ClientExeSDDL(userSID string) string {
	return fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;%s)(A;;GRGX;;;%s)", userSID, AppContainerPackagesSID)
}
