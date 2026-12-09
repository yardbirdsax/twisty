package hostedauth

import (
	"os"
	"testing"
)

// TestChartInvitesFile loads the file named by CHART_INVITES_FILE, which CI
// extracts from the chart's rendered invites ConfigMap. Helm cannot parse
// TOML, so this is the render-time check for invitesToml.
func TestChartInvitesFile(t *testing.T) {
	path := os.Getenv("CHART_INVITES_FILE")
	if path == "" {
		t.Skip("CHART_INVITES_FILE not set")
	}
	if _, err := LoadAllowlist(path, nil); err != nil {
		t.Fatal(err)
	}
}
