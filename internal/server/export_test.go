package server

// SetMaxPendingSRP lowers the cap on pending SRP challenges for a test and
// returns a function that restores it.
func SetMaxPendingSRP(n int) (restore func()) {
	old := maxPendingSRP
	maxPendingSRP = n
	return func() { maxPendingSRP = old }
}
