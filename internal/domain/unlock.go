package domain

// UnlockServerIntent pins the PVE configuration lock and records the administrator's reason.
type UnlockServerIntent struct {
	BindingGeneration uint64 `json:"binding_generation"`
	ExpectedRevision  string `json:"expected_revision"`
	ExpectedLock      string `json:"expected_lock"`
	Reason            string `json:"reason"`
}
