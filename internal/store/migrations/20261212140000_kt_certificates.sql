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
