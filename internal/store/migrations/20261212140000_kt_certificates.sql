-- Key transparency epoch certificates (kt_certs.go, docs/key-transparency.md).
--
-- kt_acme_challenges: the HTTP-01 answers the server gives the certificate
-- authority while it gets an epoch certificate. They live in the database
-- so that any replica behind the KT domain can answer. A row is removed
-- once the certificate is issued, or ignored once it expires (Unix seconds).
CREATE TABLE IF NOT EXISTS kt_acme_challenges(
  token TEXT PRIMARY KEY,
  key_authorization TEXT NOT NULL,
  expires INTEGER NOT NULL
);

-- kt_lease: one row while a replica makes an epoch with a certificate, so
-- that replicas sharing the database do not each get a certificate for the
-- same epoch (the certificate authority allows only so many a week).
-- expires is in Unix seconds; an expired lease can be taken over.
CREATE TABLE IF NOT EXISTS kt_lease(
  id INTEGER PRIMARY KEY,
  holder TEXT NOT NULL,
  expires INTEGER NOT NULL
);

-- kt_issued: every epoch certificate got, kept even when its epoch was not
-- written in the end (another replica overtook it), so that a retry of the
-- same epoch and tree uses it again instead of asking for another, and so
-- that the server can stop short of the authority's weekly limit.
-- claimed_time is in milliseconds, cert_time and issued_at in seconds.
CREATE TABLE IF NOT EXISTS kt_issued(
  epoch_id INTEGER NOT NULL,
  chain_hash TEXT NOT NULL,
  certificate TEXT NOT NULL,
  certificate_issuer INTEGER NOT NULL,
  certificate_time INTEGER NOT NULL,
  not_before INTEGER NOT NULL,
  not_after INTEGER NOT NULL,
  domain TEXT NOT NULL,
  issued_at INTEGER NOT NULL,
  PRIMARY KEY(epoch_id, chain_hash)
);
CREATE INDEX IF NOT EXISTS kt_issued_at ON kt_issued(issued_at);
