# Dev edge PKI (DEVELOPMENT ONLY)

`make sim-certs` writes `ca.crt`, `server.{crt,key}` and one `<site>.{crt,key}` per simulated
receiver here. The keys are derived from fixed seeds in `packages/edgekit/devpki`, so the files and
their SHA-256 fingerprints are identical on every machine and match `receiver.cert_fingerprint` in
`db/seed/dev.sql`. Because anyone can regenerate the private keys, production ingest must trust only
the production edge CA. These files are git-ignored.
