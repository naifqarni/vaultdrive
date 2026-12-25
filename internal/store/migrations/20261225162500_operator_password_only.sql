-- Whether an operator session, or an API token made from one, was signed in
-- with the authenticator code (1) or with the password alone (0), which only
-- a server started with -admin-password-only allows (operator_signin.go).
-- Once that setting is off again, password-only sessions and tokens stop
-- working. Rows from before this column were all signed in with a code.
ALTER TABLE operator_sessions ADD COLUMN second_factor INTEGER NOT NULL DEFAULT 1;
ALTER TABLE operator_tokens ADD COLUMN second_factor INTEGER NOT NULL DEFAULT 1;
