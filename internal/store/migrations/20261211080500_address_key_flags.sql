-- Flags the owner set on an address key from Settings > Encryption and keys
-- (PUT /core/v4/keys/{id}/flags): 1 the key is not compromised, 2 it is not
-- obsolete. A key marked obsolete is no longer used to encrypt to the
-- address; a key marked compromised is not trusted for signatures either.
ALTER TABLE address_keys ADD COLUMN flags INTEGER NOT NULL DEFAULT 3;
