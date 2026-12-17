package inventory

// Test-only seam exposure (tester): lets the external inventory_test package
// install the beforeRefresh hook used by refresh_edge2_test.go. Compiled only
// into the inventory test binary; never part of the production package.
func InstallBeforeRefreshForTest(a *Aggregator, f func()) { a.beforeRefresh = f }
