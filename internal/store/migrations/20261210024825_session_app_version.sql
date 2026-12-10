-- The x-pm-appversion of the app that last received tokens for a session,
-- so the session list can name the app ("Proton Drive for web").
ALTER TABLE session_info ADD COLUMN app_version TEXT NOT NULL DEFAULT '';
