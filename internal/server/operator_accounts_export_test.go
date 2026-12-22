package server

// The tests hash operator passwords with far fewer PBKDF2 rounds, so the
// many sign-ins stay quick. Stored hashes carry their count, so the code
// that checks them is the same.
func init() { operatorPasswordIterations = 1000 }
