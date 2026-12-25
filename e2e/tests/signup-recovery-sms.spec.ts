import { defineSignupRecovery } from './signup-recovery';

// The server runs with text-message reset on (e2e/scripts/ci-run.sh).
defineSignupRecovery(true);
