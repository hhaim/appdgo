package model

// DashboardPlacement holds presentation preferences for a managed instance.
// Position comes from its index in the saved layout.
type DashboardPlacement struct {
	ID     string `json:"id"`
	Hidden bool   `json:"hidden"`
}
