-- Organization administration (#53): invited members and unprivatization.
-- Members who joined by invitation with an account of their own: removing
-- them from the organization leaves their account alone.
CREATE TABLE IF NOT EXISTS org_invited_members(
  member_id TEXT PRIMARY KEY
);
-- An admin's request to manage a private member's keys (unprivatization),
-- and the member's answer.
CREATE TABLE IF NOT EXISTS org_unprivatizations(
  member_id TEXT PRIMARY KEY,
  state INTEGER NOT NULL,          -- 1 pending (asked), 2 ready (the member accepted)
  admin_email TEXT NOT NULL,
  invitation_email TEXT NOT NULL,
  invitation_data TEXT,
  invitation_signature TEXT,
  private_keys TEXT,               -- JSON list: the member's user keys locked with the activation token
  activation_token TEXT,           -- that token, encrypted to the organization key
  created INTEGER NOT NULL
);
